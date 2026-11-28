#!/bin/sh
# Entrypoint of the two PostgreSQL services of the HA overlay
# (compose.ha.yaml, docs/operations/high-availability.md). Runs as root in
# the postgres image.
#
#   ha-entrypoint.sh postgres -c ...   start the server (the compose command)
#   ha-entrypoint.sh clone             only clone this node from
#                                      $HA_CLONE_FROM, then exit
#                                      (scripts/ha-rebuild-standby.sh)
#
# A data directory that already holds a cluster is started unchanged: as a
# primary, or as a standby when it has standby.signal. An empty one is set
# up according to HA_BOOTSTRAP:
#
#   initdb  the first primary of a new deployment. Refused while the peer
#           ($HA_PEER) answers: an empty node next to a running one is a lost
#           volume, and a fresh empty primary would take writes.
#   clone   a standby: a base backup of the peer, which must be a primary,
#           streamed with pg_basebackup.
#
# Passwords only travel in the environment (PGPASSWORD), never on a command
# line. The replication password is kept in a password file outside the data
# directory ($PASSFILE, mode 600), which primary_conninfo names: it is never
# copied into base backups, the WAL archive or moved-aside data directories.
set -eu

: "${PGDATA:?}"
install -d -o postgres -g postgres -m 700 /archive /archive/wal /archive/base

log() { echo "ha-entrypoint: $*" >&2; }

# On the data volume, beside the data directory.
PASSFILE=$(dirname "$(dirname "$PGDATA")")/.pgpass-replication

# in_recovery HOST prints t or f, or fails when HOST does not answer.
in_recovery() {
  PGPASSWORD=$POSTGRES_PASSWORD psql -X -At -w -h "$1" -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
    -c 'SELECT pg_is_in_recovery()' 2>/dev/null
}

clone() {
  src=${HA_CLONE_FROM:?HA_CLONE_FROM names the primary to clone}
  : "${POSTGRES_REPLICATION_USER:?}" "${POSTGRES_REPLICATION_PASSWORD:?}"
  # The user name goes into primary_conninfo: a plain identifier only.
  printf '%s' "$POSTGRES_REPLICATION_USER" | grep -Eq '^[a-z_][a-z0-9_]{0,62}$' || {
    log "POSTGRES_REPLICATION_USER must be a lowercase identifier"
    exit 1
  }
  # Wait for the source (a new deployment starts both nodes together).
  i=0
  until pg_isready -q -h "$src" -t 3; do
    i=$((i + 1))
    [ "$i" -lt 100 ] || { log "$src does not answer"; exit 1; }
    sleep 3
  done
  state=$(in_recovery "$src") || { log "cannot query $src"; exit 1; }
  if [ "$state" != f ]; then
    log "$src is a standby, not a primary; clone from the primary (scripts/ha-rebuild-standby.sh)"
    exit 1
  fi
  # The replication role, created or its password reset. The statement holds
  # the password, so this session never logs statements, even failing ones.
  PGPASSWORD=$POSTGRES_PASSWORD psql -X -q -w -v ON_ERROR_STOP=1 -h "$src" -U "$POSTGRES_USER" -d "$POSTGRES_DB" <<'SQL'
SET log_statement = 'none';
SET log_min_error_statement = 'panic';
SET log_min_duration_statement = -1;
\getenv repl_user POSTGRES_REPLICATION_USER
\getenv repl_password POSTGRES_REPLICATION_PASSWORD
SELECT format('CREATE ROLE %I', :'repl_user')
 WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'repl_user') \gexec
SELECT format('ALTER ROLE %I WITH LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD %L',
              :'repl_user', :'repl_password') \gexec
SQL
  # The password file (libpq format: \ and : escaped).
  esc=$(printf '%s' "$POSTGRES_REPLICATION_PASSWORD" | sed 's/[\\:]/\\&/g')
  (umask 077 && printf '*:*:*:%s:%s\n' "$POSTGRES_REPLICATION_USER" "$esc" > "$PASSFILE")
  chown postgres:postgres "$PASSFILE"
  # Clone next to the data directory and rename it into place, so that a
  # failed clone never leaves a half-written cluster behind.
  tmp="$PGDATA.clone"
  rm -rf "$tmp"
  install -d -o postgres -g postgres -m 700 "$tmp"
  log "cloning from $src"
  PGPASSFILE=$PASSFILE gosu postgres pg_basebackup -w -h "$src" \
    -U "$POSTGRES_REPLICATION_USER" -D "$tmp" -X stream --checkpoint=fast
  # Streaming from the source, with the password from the file. A standby
  # falls back to the shared WAL archive when streaming is not enough (it
  # was down longer than wal_keep_size covers).
  printf "primary_conninfo = 'host=%s port=5432 user=%s passfile=%s application_name=%s'\nrestore_command = '/etc/routevpn/postgres/restore-wal.sh %%f %%p'\n" \
    "$src" "$POSTGRES_REPLICATION_USER" "$PASSFILE" "$(hostname)" |
    gosu postgres tee -a "$tmp/postgresql.auto.conf" >/dev/null
  gosu postgres touch "$tmp/standby.signal"
  rm -f "$tmp/backup_manifest"
  if [ -e "$PGDATA" ]; then
    rmdir "$PGDATA" 2>/dev/null || { log "$PGDATA is not empty"; rm -rf "$tmp"; exit 1; }
  fi
  mv "$tmp" "$PGDATA"
  log "cloned from $src; starting as its standby"
}

empty() { [ ! -s "$PGDATA/PG_VERSION" ]; }

if [ "${1:-}" = clone ]; then
  empty || { log "$PGDATA already holds a cluster"; exit 1; }
  clone
  exit 0
fi

if empty; then
  case ${HA_BOOTSTRAP:-initdb} in
    clone)
      HA_CLONE_FROM=${HA_CLONE_FROM:-${HA_PEER:?}}
      clone
      ;;
    initdb)
      if [ -n "${HA_PEER:-}" ] && pg_isready -q -h "$HA_PEER" -t 3; then
        log "the data directory is empty but $HA_PEER is running: refusing to create a new, empty primary."
        log "Rebuild this node as a standby: scripts/ha-rebuild-standby.sh <this service>"
        exit 1
      fi
      ;;
    *)
      log "HA_BOOTSTRAP must be initdb or clone"
      exit 1
      ;;
  esac
fi

exec docker-entrypoint.sh "$@"
