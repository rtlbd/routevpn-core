#!/usr/bin/env bash
# Physical base backup for point-in-time recovery
# (docs/operations/backup-restore.md#point-in-time-recovery).
#
#   scripts/pitr-backup.sh full|incremental
#
# Writes a plain-format pg_basebackup into the archive volume
# (/archive/base/<id>) of the compose PostgreSQL:
#   full         a complete copy of the cluster;
#   incremental  only the blocks changed since the newest backup (PostgreSQL
#                WAL summaries, summarize_wal=on). Restoring combines the
#                chain with pg_combinebackup. When the archive holds no
#                backup yet, a full one is taken instead: the first scheduled
#                run on a new host starts the chain by itself.
# Each backup carries the WAL it needs (-X stream), is checked with
# pg_verifybackup, and only then appears under its final name: a directory
# without the ".partial" suffix is complete. Restores to any later point in
# time replay the archived WAL (scripts/pitr-restore.sh).
#
# Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES, POSTGRES_SERVICE (default:
# the current primary; see scripts/lib/postgres.sh).
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
kind=${1:?usage: scripts/pitr-backup.sh full|incremental}
case $kind in full | incremental) ;; *) echo "pitr-backup: kind must be full or incremental" >&2; exit 2 ;; esac
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# The node to back up: the primary (compose.ha.yaml runs two).
pgsvc=$(pg_target)
# Runs a shell snippet in the postgres container as the postgres user;
# arguments after the snippet are its $1, $2, ...
pg() { local script=$1; shift; dc exec -T -u postgres "$pgsvc" sh -c "$script" -- "$@"; }

start=$(date +%s)
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)

parent=
if [ "$kind" = incremental ]; then
  # The newest complete backup is the parent; a chain starts with a full one.
  parent=$(pg 'for j in /archive/base/*.json; do b=${j%.json}; [ -d "$b" ] && basename "$b"; done | grep -E "^[0-9]{8}T[0-9]{6}Z-(full|incremental)$" | sort | tail -n 1')
  if [ -z "$parent" ]; then
    echo "pitr-backup: no previous backup to build on; taking a full backup instead"
    kind=full
  fi
fi
id="$(date -u +%Y%m%dT%H%M%SZ)-$kind"

echo "pitr-backup: $id${parent:+ (parent $parent)}"
# Prints "<bytes> <start LSN> <finished_at>" on success.
info=$(pg '
  set -eu
  umask 077
  id=$1; parent=$2; kind=$3; started_at=$4
  dir=/archive/base/$id.partial
  final=/archive/base/$id
  # mkdir reserves the name: two runs started in the same second cannot
  # share a directory, and a run only ever removes what it created.
  if [ -e "$final" ] || ! mkdir -m 700 "$dir" 2>/dev/null; then
    echo "pitr-backup: $id already exists or is in progress; try again in a second" >&2
    exit 1
  fi
  trap "rm -rf \"$dir\" \"$final.json\" \"$final.json.tmp\"" EXIT
  set -- -h /var/run/postgresql -U "$POSTGRES_USER" -D "$dir" --checkpoint=fast --label="$id" -X stream --no-password
  [ -n "$parent" ] && set -- "$@" --incremental="/archive/base/$parent/backup_manifest"
  pg_basebackup "$@" >&2
  if [ -z "$parent" ]; then
    pg_verifybackup -q "$dir" >&2
  else
    # pg_verifybackup checks the files of an incremental backup against its
    # manifest; the WAL is checked when the chain is combined at restore.
    pg_verifybackup -q -n "$dir" >&2
  fi
  bytes=$(du -sb "$dir" | cut -f1)
  lsn=$(sed -n "s/^START WAL LOCATION: \([0-9A-F/]*\).*/\1/p" "$dir/backup_label")
  finished_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  # The metadata lives next to the backup (pg_combinebackup warns about
  # files a manifest does not list). A backup is complete when both its
  # directory and its .json exist; the .json is written first.
  printf "{\"id\": \"%s\", \"kind\": \"%s\", \"parent\": \"%s\", \"started_at\": \"%s\", \"finished_at\": \"%s\", \"start_lsn\": \"%s\", \"bytes\": %s}\n" \
    "$id" "$kind" "$parent" "$started_at" "$finished_at" "$lsn" "$bytes" > "$final.json.tmp"
  mv "$final.json.tmp" "$final.json"
  # -T: rename, never move into an existing (non-empty) directory.
  mv -T "$dir" "$final"
  trap - EXIT
  sync /archive/base
  echo "$bytes $lsn $finished_at"
' "$id" "$parent" "$kind" "$started_at")
read -r bytes start_lsn finished_at <<<"$info"

# Recorded in the database (migration 00022), so the worker can export the
# last successful backup time and alert when backups stop. On the primary,
# also when the backup was taken from a standby (POSTGRES_SERVICE). The
# backup is complete either way, so a failure here only warns.
catalog=$(POSTGRES_SERVICE='' pg_primary 2>/dev/null) || catalog=$pgsvc
if dc exec -T "$catalog" sh -c 'psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
  -v kind="$1" -v label="$2" -v started="$3" -v finished="$4" -v bytes="$5" -v lsn="$6"' -- \
  "$kind" "$id" "$started_at" "$finished_at" "$bytes" "$start_lsn" <<'SQL'
SELECT to_regclass('public.backup_runs') IS NOT NULL AS has_catalog \gset
\if :has_catalog
INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, start_lsn)
VALUES (:'kind', :'label', :'started'::timestamptz, :'finished'::timestamptz, :'bytes'::bigint, :'lsn'::pg_lsn);
\endif
SQL
then :; else
  echo "pitr-backup: WARNING: the backup is complete but could not be recorded in backup_runs (RouteVPNBackupStale may fire)" >&2
fi
echo "pitr-backup: wrote /archive/base/$id ($bytes bytes, start $start_lsn, $(( $(date +%s) - start ))s)"
