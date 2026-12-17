#!/usr/bin/env bash
# Restores a backup made by scripts/backup.sh into the compose stack
# (docs/operations/backup-restore.md, docs/operations/disaster-recovery.md).
#
#   scripts/restore.sh <backup.dump|backup.dump.age> [--yes]
#
# Steps:
#   1. verify the file against its .json metadata (SHA-256);
#   2. stop the services that use the database (api, worker, nodegw, nginx);
#   3. restore into a scratch database, routevpn_restore, and compare its row
#      counts with the metadata;
#   4. swap, in one transaction with connections to the database blocked:
#      the current database is renamed routevpn_pre_restore_<ts> (kept for
#      inspection, with connections disabled; drop it by hand),
#      routevpn_restore becomes the database;
#   5. run migrate (re-provisions the application role, applies newer
#      migrations), start the stack and verify the audit chain.
#
# Afterwards: reconcile every node, and re-apply revocations made after the
# backup (see the procedure). Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES,
# AGE_IDENTITY_FILE (to decrypt a .dump.age), POSTGRES_SERVICE (default: the
# current primary, scripts/lib/postgres.sh), RESTORE_KEEP_EDGE=1 (keep nginx
# running).
#
# If a step before the swap fails, the current database is untouched and the
# stopped services are started again. The SHA-256 check detects corruption,
# not tampering: whoever can replace the backup can replace its metadata, and
# restoring runs the archive's SQL as the database owner. Keep backups where
# only operators can write (docs/operations/backup-restore.md).
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
file=${1:?usage: scripts/restore.sh <backup.dump|backup.dump.age> [--yes]}
yes=${2:-}
meta="${file%.age}"
meta="${meta%.dump}.json"
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# The node to restore into: the primary (compose.ha.yaml runs two); its
# standby follows the restore through replication.
pgsvc=$(pg_target)
psql_owner() { dc exec -T "$pgsvc" sh -c 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -At "$@"' -- "$@"; }
psql_db() { local db=$1; shift; dc exec -T "$pgsvc" sh -c 'db=$1; shift; psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db" -At "$@"' -- "$db" "$@"; }
dbname=$(dc exec -T "$pgsvc" sh -c 'printf %s "$POSTGRES_DB"')
start=$(date +%s)

[ -f "$meta" ] || { echo "restore: metadata $meta not found" >&2; exit 1; }
want=$(sed -n 's/.*"sha256": "\([0-9a-f]*\)".*/\1/p' "$meta")
got=$(sha256sum "$file" | cut -d' ' -f1)
[ "$want" = "$got" ] || { echo "restore: checksum mismatch for $file" >&2; exit 1; }
echo "restore: checksum ok"

if [ "$yes" != "--yes" ]; then
  read -r -p "Stop the services and replace database '$dbname'? Type the database name to continue: " answer
  [ "$answer" = "$dbname" ] || { echo "restore: aborted"; exit 1; }
fi

reader() {
  case "$file" in
    *.age) age -d -i "${AGE_IDENTITY_FILE:?set AGE_IDENTITY_FILE to decrypt}" "$file" ;;
    *) cat "$file" ;;
  esac
}

swapped=
on_exit() {
  status=$?
  [ "$status" -eq 0 ] && return
  if [ -z "$swapped" ]; then
    echo "restore: failed before the swap; database '$dbname' is unchanged. Starting the services again." >&2
    dc up -d >/dev/null 2>&1 || echo "restore: could not start the services; run: docker compose up -d" >&2
  else
    echo "restore: failed after the swap. The previous database is routevpn_pre_restore_$ts." >&2
    echo "  To go back: ALTER DATABASE \"$dbname\" RENAME TO routevpn_failed_restore;" >&2
    echo "              ALTER DATABASE routevpn_pre_restore_$ts RENAME TO \"$dbname\";" >&2
    echo "              ALTER DATABASE \"$dbname\" ALLOW_CONNECTIONS true;  then: docker compose up -d" >&2
  fi
}
trap on_exit EXIT

# With RESTORE_KEEP_EDGE=1 (the backup runner, ADR-0042) nginx keeps
# running: the dashboard stays reachable and the API answers 503 until the
# stack is back. The API, worker and node gateway, which use the database,
# always stop.
stopped=(api worker nodegw)
[ "${RESTORE_KEEP_EDGE:-}" = 1 ] || stopped+=(nginx)
echo "restore: stopping ${stopped[*]}"
dc stop "${stopped[@]}"
running=$(dc ps --status running --services)
for svc in "${stopped[@]}"; do
  if grep -qx "$svc" <<<"$running"; then
    echo "restore: $svc is still running" >&2
    exit 1
  fi
done
dc up -d --wait "$pgsvc" >/dev/null

# The application group role is cluster-wide: a fresh cluster lacks it, and
# the dump's GRANTs refer to it.
psql_owner -c "DO \$\$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'routevpn_app') THEN CREATE ROLE routevpn_app NOLOGIN; END IF; END \$\$;"
psql_owner -c "DROP DATABASE IF EXISTS routevpn_restore" -c "CREATE DATABASE routevpn_restore"
echo "restore: restoring into routevpn_restore"
reader | dc exec -T "$pgsvc" sh -c 'pg_restore -U "$POSTGRES_USER" -d routevpn_restore --no-owner --exit-on-error'

# Row counts must match what was backed up.
for t in users subscriptions devices vpn_peers audit_logs transactions usage_ledger jobs; do
  expect=$(sed -n "s/.*\"$t\" *: *\([0-9]*\).*/\1/p" "$meta")
  actual=$(psql_db routevpn_restore -c "SELECT count(*) FROM $t")
  [ "$expect" = "$actual" ] || { echo "restore: $t has $actual rows, the backup had $expect" >&2; exit 1; }
done
echo "restore: row counts match the backup"

ts=$(date -u +%Y%m%dt%H%M%Sz) # lower case: unquoted names are folded
# No new connections, then end the remaining ones, then both renames in one
# transaction: either both happen or neither does.
psql_owner -c "ALTER DATABASE \"$dbname\" ALLOW_CONNECTIONS false" >/dev/null
psql_owner -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '$dbname' AND pid <> pg_backend_pid()" >/dev/null
if ! psql_owner -1 -c "ALTER DATABASE \"$dbname\" RENAME TO routevpn_pre_restore_$ts" \
  -c "ALTER DATABASE routevpn_restore RENAME TO \"$dbname\""; then
  psql_owner -c "ALTER DATABASE \"$dbname\" ALLOW_CONNECTIONS true" >/dev/null || true
  exit 1
fi
swapped=1
# Database-level privileges are not part of a pg_dump archive (00020).
psql_owner -c "REVOKE CONNECT, TEMPORARY ON DATABASE \"$dbname\" FROM PUBLIC" \
  -c "GRANT CONNECT ON DATABASE \"$dbname\" TO routevpn_app"
echo "restore: swapped; the previous database is routevpn_pre_restore_$ts"

dc run --rm migrate >/dev/null
dc up -d --wait
dc run --rm -T admin audit-verify
echo "restore: done in $(( $(date +%s) - start ))s. Next: reconcile every node (POST /api/v1/admin/nodes/{id}/reconcile) and re-apply revocations made after the backup."
