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
#   4. swap: the current database is renamed routevpn_pre_restore_<ts> (kept
#      for inspection; drop it by hand), routevpn_restore becomes the database;
#   5. run migrate (re-provisions the application role, applies newer
#      migrations), start the stack and verify the audit chain.
#
# Afterwards: reconcile every node, and re-apply revocations made after the
# backup (see the procedure). Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES,
# AGE_IDENTITY_FILE (to decrypt a .dump.age).
set -euo pipefail

cd "$(dirname "$0")/.."
file=${1:?usage: scripts/restore.sh <backup.dump|backup.dump.age> [--yes]}
yes=${2:-}
meta="${file%.age}"
meta="${meta%.dump}.json"
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
psql_owner() { dc exec -T postgres sh -c 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -At "$@"' -- "$@"; }
psql_db() { local db=$1; shift; dc exec -T postgres sh -c 'db=$1; shift; psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$db" -At "$@"' -- "$db" "$@"; }
dbname=$(dc exec -T postgres sh -c 'printf %s "$POSTGRES_DB"')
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

echo "restore: stopping api, worker, nodegw, nginx"
dc stop api worker nodegw nginx >/dev/null 2>&1 || true
dc up -d --wait postgres >/dev/null

# The application group role is cluster-wide: a fresh cluster lacks it, and
# the dump's GRANTs refer to it.
psql_owner -c "DO \$\$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'routevpn_app') THEN CREATE ROLE routevpn_app NOLOGIN; END IF; END \$\$;"
psql_owner -c "DROP DATABASE IF EXISTS routevpn_restore" -c "CREATE DATABASE routevpn_restore"
echo "restore: restoring into routevpn_restore"
reader | dc exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d routevpn_restore --no-owner --exit-on-error'

# Row counts must match what was backed up.
for t in users subscriptions devices vpn_peers audit_logs transactions usage_ledger jobs; do
  expect=$(sed -n "s/.*\"$t\" *: *\([0-9]*\).*/\1/p" "$meta")
  actual=$(psql_db routevpn_restore -c "SELECT count(*) FROM $t")
  [ "$expect" = "$actual" ] || { echo "restore: $t has $actual rows, the backup had $expect" >&2; exit 1; }
done
echo "restore: row counts match the backup"

ts=$(date -u +%Y%m%dt%H%M%Sz) # lower case: unquoted names are folded
psql_owner -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '$dbname' AND pid <> pg_backend_pid()" >/dev/null
psql_owner -c "ALTER DATABASE \"$dbname\" RENAME TO routevpn_pre_restore_$ts" \
  -c "ALTER DATABASE routevpn_restore RENAME TO \"$dbname\""
# Database-level privileges are not part of a pg_dump archive (00020).
psql_owner -c "REVOKE CONNECT, TEMPORARY ON DATABASE \"$dbname\" FROM PUBLIC" \
  -c "GRANT CONNECT, TEMPORARY ON DATABASE \"$dbname\" TO routevpn_app"
echo "restore: swapped; the previous database is routevpn_pre_restore_$ts"

dc run --rm migrate >/dev/null
dc up -d --wait
dc run --rm -T admin audit-verify
echo "restore: done in $(( $(date +%s) - start ))s. Next: reconcile every node (POST /api/v1/admin/nodes/{id}/reconcile) and re-apply revocations made after the backup."
