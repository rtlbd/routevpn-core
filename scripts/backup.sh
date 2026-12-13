#!/usr/bin/env bash
# Logical backup of the RouteVPN database from the compose stack
# (docs/operations/backup-restore.md).
#
#   scripts/backup.sh [out-dir]          default /var/backups/routevpn
#
# Writes, for one point in time:
#   routevpn-<UTC timestamp>.dump        pg_dump custom format (compressed)
#                                        or .dump.age when encrypted
#   routevpn-<UTC timestamp>.json        metadata: schema version, row counts,
#                                        sizes, SHA-256 of the file
# and checks the archive with pg_restore --list before reporting success.
#
# Environment:
#   COMPOSE_PROJECT_NAME   the stack's project (default routevpn)
#   COMPOSE_FILES          extra "-f file" arguments for docker compose
#   POSTGRES_SERVICE       the node to back up (default: the current primary,
#                          scripts/lib/postgres.sh)
#   BACKUP_AGE_RECIPIENT   encrypt with age to this recipient (recommended
#                          before the file leaves the host); the plaintext
#                          dump is never written to disk then
#   BACKUP_KEEP_DAYS       after a successful backup, remove the dumps of this
#                          script (and their metadata) that have been in
#                          out-dir for more than this many days; empty: keep
#                          them all
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
out=${1:-/var/backups/routevpn}
keep_days=${BACKUP_KEEP_DAYS:-}
case $keep_days in
  '') ;;
  *[!0-9]*) keep_days=0 ;;
  *) keep_days=$((10#$keep_days)) ;;
esac
if [ "$keep_days" = 0 ]; then
  echo "backup: BACKUP_KEEP_DAYS must be a number of days, 1 or more" >&2
  exit 2
fi
umask 077 # the directory too, when it is created here
mkdir -p "$out"
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# The node to back up: the primary (compose.ha.yaml runs two).
pgsvc=$(pg_target)
psql_owner() { dc exec -T "$pgsvc" sh -c 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At "$@"' -- "$@"; }

ts=$(date -u +%Y%m%dT%H%M%SZ)
base="$out/routevpn-$ts"
start=$(date +%s)
# Per run, so two concurrent backups cannot mix up their counts.
counts_file="/tmp/backup-counts-$ts-$$.json"
file=
complete=
ours=() # files this run created; a failed run removes only these
cleanup() {
  [ -n "$complete" ] && return
  # A failed run leaves no partial dump or metadata behind.
  for f in "${ours[@]}"; do rm -f "$f"; done
  dc exec -T -e COUNTS_FILE="$counts_file" "$pgsvc" sh -c 'rm -f "$COUNTS_FILE"' >/dev/null 2>&1 || true
  echo "backup: failed; no backup was written" >&2
}
trap cleanup EXIT
# Reserve this run's names atomically (noclobber): two backups started in the
# same second must not overwrite each other's files.
set -C
reserve() {
  if ! : 2>/dev/null > "$1"; then
    echo "backup: $1 already exists (another backup started in the same second); try again" >&2
    exit 1
  fi
  ours+=("$1")
}
reserve "$base.json"

# One consistent point in time: a session inside the postgres container
# opens a REPEATABLE READ transaction and exports its snapshot; the row
# counts and pg_dump (--snapshot) both read that snapshot, so the counts
# describe exactly what is in the dump, on a live system and without
# downtime. The counts are left in a file in the container's tmpfs.
count_sql="SELECT json_build_object('schema_version', (SELECT max(version_id) FROM goose_db_version), 'row_counts', json_build_object(
  'users', (SELECT count(*) FROM users), 'subscriptions', (SELECT count(*) FROM subscriptions),
  'devices', (SELECT count(*) FROM devices), 'vpn_peers', (SELECT count(*) FROM vpn_peers),
  'audit_logs', (SELECT count(*) FROM audit_logs), 'transactions', (SELECT count(*) FROM transactions),
  'usage_ledger', (SELECT count(*) FROM usage_ledger), 'jobs', (SELECT count(*) FROM jobs)));"
snapshot_dump() {
  dc exec -T -e COUNT_SQL="$count_sql" -e COUNTS_FILE="$counts_file" "$pgsvc" sh -c '
    set -eu
    d=$(mktemp -d /tmp/backup.XXXXXX)
    mkfifo "$d/in" "$d/out"
    psql -X -q -At -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" < "$d/in" > "$d/out" &
    exec 3> "$d/in" 4< "$d/out"
    printf "%s\n" "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;" "SELECT pg_export_snapshot();" >&3
    read -r snap <&4
    printf "%s\n" "$COUNT_SQL" | tr "\n" " " >&3
    printf "\n" >&3
    read -r counts <&4
    pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --snapshot="$snap" --format=custom --compress=9
    printf "%s\n" "COMMIT;" >&3
    exec 3>&-
    wait
    printf "%s" "$counts" > "$COUNTS_FILE"
    rm -rf "$d"
  '
}

if [ -n "${BACKUP_AGE_RECIPIENT:-}" ]; then
  command -v age >/dev/null || { echo "backup: age is not installed" >&2; exit 1; }
  file="$base.dump.age"
  reserve "$file"
  snapshot_dump | age -r "$BACKUP_AGE_RECIPIENT" >| "$file"
else
  file="$base.dump"
  reserve "$file"
  snapshot_dump >| "$file"
  echo "backup: WARNING: the dump is not encrypted; set BACKUP_AGE_RECIPIENT before it leaves this host" >&2
fi
info=$(dc exec -T -e COUNTS_FILE="$counts_file" "$pgsvc" sh -c 'cat "$COUNTS_FILE" && rm -f "$COUNTS_FILE"')
version=$(printf '%s' "$info" | sed -n 's/.*"schema_version" *: *\([0-9]*\).*/\1/p')
counts=$(printf '%s' "$info" | sed -n 's/.*"row_counts" *: *\({[^}]*}\).*/\1/p')
[ -n "$version" ] && [ -n "$counts" ] || { echo "backup: could not read the snapshot metadata" >&2; exit 1; }

# The archive must be complete and readable (an encrypted one is checked
# after the decryption step of a restore).
if [ -z "${BACKUP_AGE_RECIPIENT:-}" ]; then
  entries=$(dc exec -T "$pgsvc" pg_restore --list < "$file" | grep -c ';' || true)
  [ "$entries" -gt 100 ] || { echo "backup: archive check failed ($entries entries)" >&2; exit 1; }
fi
sum=$(sha256sum "$file" | cut -d' ' -f1)
size=$(stat -c %s "$file")
elapsed=$(( $(date +%s) - start ))
cat >| "$base.json" <<EOF
{"file": "$(basename "$file")", "sha256": "$sum", "bytes": $size, "created_at": "$ts", "seconds": $elapsed,
 "schema_version": $version, "encrypted": $([ -n "${BACKUP_AGE_RECIPIENT:-}" ] && echo true || echo false), "row_counts": $counts}
EOF
complete=1
# Recorded in the backup catalogue (migration 00022) for the backup alerts.
# The row is not part of this dump, which is already complete.
started_iso=$(date -u -d "@$start" +%Y-%m-%dT%H:%M:%SZ)
if ! dc exec -T "$pgsvc" sh -c 'psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
  -v label="$1" -v started="$2" -v bytes="$3"' -- "routevpn-$ts" "$started_iso" "$size" <<'SQL'
SELECT to_regclass('public.backup_runs') IS NOT NULL AS has_catalog \gset
\if :has_catalog
INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes)
VALUES ('logical', :'label', :'started'::timestamptz, now(), :'bytes'::bigint);
\endif
SQL
then
  echo "backup: WARNING: the backup is complete, but recording it in backup_runs failed" >&2
fi
echo "backup: wrote $file ($size bytes, schema $version, ${elapsed}s)"

# Retention on this host. Only this script's names, only in this directory,
# and a dump goes together with its metadata (which is written last). The age
# is the time the file arrived here (ctime), not the date in its name: a dump
# fetched back for a restore (scripts/offsite-fetch.sh) is not removed because
# it is old. The trailing slash makes find enter the directory when $out is a
# symbolic link to it; it still lists only the files directly in it.
if [ -n "$keep_days" ]; then
  removed=0
  while IFS= read -r old; do
    rm -f -- "${old%.json}.dump" "${old%.json}.dump.age" "$old"
    removed=$((removed + 1))
  done < <(find "${out%/}/" -maxdepth 1 -type f -regextype posix-extended \
    -regex '.*/routevpn-[0-9]{8}T[0-9]{6}Z\.json' -cmin "+$((keep_days * 1440))")
  [ "$removed" -eq 0 ] || echo "backup: dumps older than $keep_days days removed from $out: $removed"
fi
