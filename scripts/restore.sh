#!/usr/bin/env bash
# Restores a backup made by scripts/backup.sh into the compose stack
# (docs/operations/backup-restore.md, docs/operations/disaster-recovery.md).
#
#   scripts/restore.sh <backup.dump|backup.dump.age> [--yes]
#   scripts/restore.sh <backup.dump|backup.dump.age> --verify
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
# --verify is a test restore (migration 00046): steps 1 and 3 into a scratch
# database, routevpn_verify, beside the database, then migrate and verify
# the audit chain of that copy, and drop it. The database and the services
# are not touched and nothing is asked. It needs free space for a copy of
# the database; RESTORE_RESULT_FILE receives the outcome as JSON (the
# backup runner shows it in the dashboard).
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
usage="usage: scripts/restore.sh <backup.dump|backup.dump.age> [--yes|--verify]"
file=${1:?$usage}
yes=${2:-}
case $yes in '' | --yes | --verify) ;; *) echo "$usage" >&2; exit 2 ;; esac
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

reader() {
  case "$file" in
    *.age) age -d -i "${AGE_IDENTITY_FILE:?set AGE_IDENTITY_FILE to decrypt}" "$file" ;;
    *) cat "$file" ;;
  esac
}

# The application group role is cluster-wide: a fresh cluster lacks it, and
# the dump's GRANTs refer to it.
ensure_app_role() {
  psql_owner -c "DO \$\$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'routevpn_app') THEN CREATE ROLE routevpn_app NOLOGIN; END IF; END \$\$;"
}

# check_counts DB: the row counts in DB must match what was backed up; they
# are left in $counts as JSON members.
counts=''
check_counts() {
  local db=$1 t expect actual
  counts=''
  for t in users subscriptions devices vpn_peers audit_logs transactions usage_ledger jobs; do
    expect=$(sed -n "s/.*\"$t\" *: *\([0-9]*\).*/\1/p" "$meta")
    actual=$(psql_db "$db" -c "SELECT count(*) FROM $t")
    [ "$expect" = "$actual" ] || { echo "restore: $t has $actual rows, the backup had $expect" >&2; return 1; }
    counts+="${counts:+,}\"$t\":$actual"
  done
  echo "restore: row counts match the backup"
}

# meta_number KEY: a number from the metadata, or null.
meta_number() {
  local v
  v=$(sed -n "s/.*\"$1\" *: *\([0-9][0-9]*\).*/\1/p" "$meta" | head -n 1)
  printf '%s' "${v:-null}"
}

if [ "$yes" = --verify ]; then
  vdb=routevpn_verify
  [ "$dbname" != "$vdb" ] || { echo "restore: the database is called $vdb; a test restore needs that name" >&2; exit 1; }
  # shellcheck disable=SC2329 # run by the EXIT trap
  drop_verify() {
    psql_owner -c "DROP DATABASE IF EXISTS $vdb WITH (FORCE)" >/dev/null 2>&1 ||
      echo "restore: could not drop $vdb; drop it by hand: DROP DATABASE $vdb WITH (FORCE);" >&2
  }
  trap drop_verify EXIT
  # The copy needs about as much room as the database (indexes included).
  size=$(psql_owner -c "SELECT pg_database_size('$dbname')")
  data_dir=$(psql_owner -c "SHOW data_directory")
  free=$(dc exec -T "$pgsvc" df -Pk "$data_dir" | awk 'NR == 2 { print $4 }')
  if [[ $size =~ ^[0-9]+$ && $free =~ ^[0-9]+$ ]]; then
    need=$((size * 12 / 10 / 1024))
    if [ "$free" -lt "$need" ]; then
      echo "restore: not enough space for a test restore: $((free / 1024)) MiB free beside the database, about $((need / 1024)) MiB needed" >&2
      exit 1
    fi
  else
    echo "restore: could not check the free space; going on" >&2
  fi
  # The services reach the copy only through these runs: the URLs in the
  # compose files must follow POSTGRES_DB.
  grep -q "@[^/]*/$vdb?" < <(POSTGRES_DB=$vdb dc config 2>/dev/null) ||
    { echo "restore: the compose files do not take the database name from POSTGRES_DB" >&2; exit 1; }

  echo "restore: test restore into $vdb; database '$dbname' and the services are not touched"
  ensure_app_role >/dev/null
  psql_owner -c "SET client_min_messages = warning" -c "DROP DATABASE IF EXISTS $vdb WITH (FORCE)" -c "CREATE DATABASE $vdb" \
    -c "REVOKE CONNECT, TEMPORARY ON DATABASE $vdb FROM PUBLIC" -c "GRANT CONNECT ON DATABASE $vdb TO routevpn_app" >/dev/null
  reader | dc exec -T "$pgsvc" sh -c 'pg_restore -U "$POSTGRES_USER" -d "$1" --no-owner --exit-on-error' -- "$vdb"
  check_counts "$vdb"
  echo "restore: applying the migrations to the copy"
  POSTGRES_DB=$vdb dc run --rm --no-deps -T migrate >/dev/null
  migrated=$(psql_db "$vdb" -c "SELECT max(version_id) FROM goose_db_version")
  out=$(POSTGRES_DB=$vdb dc run --rm --no-deps -T admin audit-verify)
  printf 'restore: %s\n' "$out"
  entries=$(sed -n 's/.*intact: \([0-9][0-9]*\) entries verified.*/\1/p' <<<"$out" | tail -n 1)
  dump=$(basename "$file")
  dump=${dump%.age}
  dump=${dump%.dump}
  seconds=$(($(date +%s) - start))
  if [ -n "${RESTORE_RESULT_FILE:-}" ]; then
    printf '{"dump":"%s","bytes":%s,"seconds":%s,"schema_version":%s,"migrated_to":%s,"row_counts":{%s},"audit_entries":%s}' \
      "$dump" "$(meta_number bytes)" "$seconds" "$(meta_number schema_version)" "${migrated:-null}" "$counts" "${entries:-null}" \
      > "$RESTORE_RESULT_FILE"
  fi
  echo "restore: test restore of $dump passed in ${seconds}s; $vdb is dropped"
  exit 0
fi

if [ "$yes" != "--yes" ]; then
  read -r -p "Stop the services and replace database '$dbname'? Type the database name to continue: " answer
  [ "$answer" = "$dbname" ] || { echo "restore: aborted"; exit 1; }
fi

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

ensure_app_role
psql_owner -c "DROP DATABASE IF EXISTS routevpn_restore" -c "CREATE DATABASE routevpn_restore"
echo "restore: restoring into routevpn_restore"
reader | dc exec -T "$pgsvc" sh -c 'pg_restore -U "$POSTGRES_USER" -d routevpn_restore --no-owner --exit-on-error'

check_counts routevpn_restore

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
