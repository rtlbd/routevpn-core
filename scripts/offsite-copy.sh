#!/usr/bin/env bash
# Off-host copies of the backups, to S3-compatible object storage
# (docs/operations/backup-restore.md#off-host-copies).
#
#   scripts/offsite-copy.sh wal    new WAL archive files (run every 5 minutes)
#   scripts/offsite-copy.sh all    WAL, base backups and logical dumps (daily)
#
# Everything is encrypted on this host with age to BACKUP_AGE_RECIPIENT
# before it leaves it; the logical dumps are already (scripts/backup.sh), and
# unencrypted ones are never copied. Objects are only ever added: the script
# never overwrites or deletes one. Retention is the bucket's job (lifecycle
# rules, ideally with object lock). Layout under the prefix:
#
#   pitr/wal/<segment>.zst.age              one per archived WAL file
#   pitr/base/<id>.tar.age                  one base backup (tar of its directory
#                                           and metadata), then
#   pitr/base/<id>.json                     its metadata with the SHA-256 of the
#                                           .tar.age, written last: a backup
#                                           without it is incomplete
#   logical/routevpn-<ts>.dump.age, .json   as scripts/backup.sh wrote them
#
# Each successful run is recorded in backup_runs (migration 00025): kind
# offsite_wal (one row per hour, updated by every run) and, for "all",
# offsite. RouteVPNOffsiteWALStale and RouteVPNOffsiteBackupStale fire when
# they stop.
#
# Environment: the OFFSITE_S3_* settings (scripts/lib/offsite.sh),
# BACKUP_AGE_RECIPIENT (required), OFFSITE_LOGICAL_DIR (default
# /var/backups/routevpn), OFFSITE_STATE_DIR (default /var/lib/routevpn/offsite:
# the names of the WAL files already copied), OFFSITE_STAGE_DIR (default
# /var/tmp: encrypted WAL before upload), COMPOSE_PROJECT_NAME,
# COMPOSE_FILES, POSTGRES_SERVICE.
set -euo pipefail

cd "$(dirname "$0")/.."
export LC_ALL=C # one sort order for sort and comm
offsite_name=offsite-copy
mode=${1:-}
case $mode in wal | all) ;; *) echo "usage: scripts/offsite-copy.sh wal|all" >&2; exit 2 ;; esac
umask 077
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# shellcheck source=scripts/lib/offsite.sh
. scripts/lib/offsite.sh
offsite_init
[ -n "${BACKUP_AGE_RECIPIENT:-}" ] || offsite_fail "BACKUP_AGE_RECIPIENT is required: nothing leaves the host unencrypted"
export BACKUP_AGE_RECIPIENT
logical_dir=${OFFSITE_LOGICAL_DIR:-/var/backups/routevpn}
state_dir=${OFFSITE_STATE_DIR:-/var/lib/routevpn/offsite}
mkdir -p "$state_dir"
# Any running node: the archive volume is shared.
pgsvc=$(pg_target)
pg() { local script=$1; shift; dc exec -T -u postgres "$pgsvc" sh -c "$script" -- "$@"; }

started=$(date +%s)
# Staging is bind-mounted into the rclone container, so it must be a path
# the Docker daemon sees (with a containerised CI runner, its work directory).
stage=$(mktemp -d "${OFFSITE_STAGE_DIR:-/var/tmp}/routevpn-offsite.XXXXXX")
trap 'rm -rf "$stage"' EXIT
bytes_total=0
add_bytes() { bytes_total=$(( bytes_total + $1 )); }

# --- WAL ---------------------------------------------------------------------
# The names already copied are kept in a state file, so a run does not list
# the whole remote archive. Without the file (a new host, or lost state) it
# is rebuilt from the remote listing.
copy_wal() {
  local state="$state_dir/wal-copied" local_names new n
  if [ ! -s "$state" ]; then
    rc_ls pitr/wal | sed -n 's/\.age$//p' | sort > "$state.tmp"
    mv "$state.tmp" "$state"
  fi
  # Completed archive files only: archive-wal.sh writes ".<name>.<pid>.tmp"
  # and renames it.
  local_names=$(pg 'cd /archive/wal && ls -1' | { grep -E '^[0-9A-F]{8}[0-9A-Fa-z.]*\.zst$' || true; } | sort)
  new=$(comm -23 <(printf '%s\n' "$local_names" | sed '/^$/d') "$state" | awk 'NR <= 2000')
  if [ -z "$new" ]; then
    echo "$offsite_name: WAL: nothing new"
    return
  fi
  n=$(printf '%s\n' "$new" | grep -c .)
  mkdir -m 700 "$stage/wal"
  # One tar stream out of the container; GNU tar hands each member to age,
  # so no WAL reaches this host's disk unencrypted.
  # shellcheck disable=SC2016 # expanded by the shell tar starts
  # shellcheck disable=SC2086 # one argument per name (no spaces: checked above)
  pg 'cd /archive/wal && exec tar -cf - "$@"' $new |
    STAGE="$stage/wal" tar -xf - --to-command='case $TAR_FILENAME in */* | .*) exit 1 ;; esac; age -r "$BACKUP_AGE_RECIPIENT" > "$STAGE/$TAR_FILENAME.age"'
  [ "$(find "$stage/wal" -type f -name '*.age' | wc -l)" -eq "$n" ] || offsite_fail "WAL: expected $n encrypted files"
  add_bytes "$(du -sb "$stage/wal" | cut -f1)"
  # --immutable: an object that exists with other content is an error, never
  # overwritten. --error-on-no-transfer: files to copy were found, so copying
  # none means the mount was wrong (an empty directory), not success.
  rc -v "$stage/wal:/src:ro" -- copy --immutable --no-traverse --error-on-no-transfer /src "$offsite_dest/pitr/wal"
  sort -m "$state" <(printf '%s\n' "$new") | uniq > "$state.tmp"
  mv "$state.tmp" "$state"
  echo "$offsite_name: WAL: copied $n files"
}

# --- Base backups --------------------------------------------------------------
copy_base() {
  local complete remote id meta sum
  complete=$(pg 'cd /archive/base && for j in *.json; do b=${j%.json}; [ -d "$b" ] && echo "$b"; done; true' |
    { grep -E '^[0-9]{8}T[0-9]{6}Z-(full|incremental)$' || true; } | sort)
  remote=$(rc_ls pitr/base | sed -n 's/\.json$//p' | sort)
  for id in $(comm -23 <(printf '%s\n' "$complete" | sed '/^$/d') <(printf '%s\n' "$remote" | sed '/^$/d')); do
    meta=$(pg 'cat "/archive/base/$1.json"' "$id")
    rm -f "$stage/sum.fifo"
    mkfifo "$stage/sum.fifo"
    sha256sum < "$stage/sum.fifo" | cut -c1-64 > "$stage/sum" &
    # The base backup may be removed by pitr-prune.sh while it is read; the
    # systemd units share one lock, and a failed run is retried the next day.
    pg 'cd /archive/base && exec tar -cf - "$1" "$1.json"' "$id" |
      age -r "$BACKUP_AGE_RECIPIENT" | tee "$stage/sum.fifo" |
      rc rcat "$offsite_dest/pitr/base/$id.tar.age"
    wait $!
    sum=$(cat "$stage/sum")
    [ ${#sum} -eq 64 ] || offsite_fail "base $id: no checksum"
    # The metadata is written last: it marks the copy complete.
    printf '%s, "archive_sha256": "%s"}\n' "${meta%\}}" "$sum" | rc rcat "$offsite_dest/pitr/base/$id.json"
    add_bytes "$(printf '%s' "$meta" | sed -n 's/.*"bytes": *\([0-9]*\).*/\1/p')"
    echo "$offsite_name: base: copied $id"
  done
}

# --- Logical dumps -------------------------------------------------------------
copy_logical() {
  local remote json name file want got count=0
  [ -d "$logical_dir" ] || { echo "$offsite_name: logical: $logical_dir does not exist; skipped"; return; }
  remote=$(rc_ls logical | sort)
  : > "$stage/dumps"
  : > "$stage/metas"
  for json in "$logical_dir"/routevpn-*.json; do
    [ -s "$json" ] || continue # missing, or reserved by a backup still running
    name=$(basename "$json")
    file=$(sed -n 's/.*"file": *"\([^"]*\)".*/\1/p' "$json")
    if ! grep -q '"encrypted": *true' "$json"; then
      echo "$offsite_name: logical: WARNING: $file is not encrypted; it stays on this host" >&2
      continue
    fi
    case $file in routevpn-*.dump.age) ;; *) offsite_fail "logical: $name names an unexpected file '$file'" ;; esac
    grep -qx -- "$name" <<<"$remote" && continue
    want=$(sed -n 's/.*"sha256": *"\([0-9a-f]\{64\}\)".*/\1/p' "$json")
    got=$(sha256sum "$logical_dir/$file" | cut -d' ' -f1)
    [ "$want" = "$got" ] || offsite_fail "logical: $file does not match its checksum; not copied"
    echo "$file" >> "$stage/dumps"
    echo "$name" >> "$stage/metas"
    add_bytes "$(stat -c %s "$logical_dir/$file")"
    count=$((count + 1))
  done
  [ "$count" -gt 0 ] || { echo "$offsite_name: logical: nothing new"; return; }
  # The dumps first, then their metadata.
  for list in dumps metas; do
    rc -v "$logical_dir:/src:ro" -v "$stage/$list:/list:ro" -- \
      copy --immutable --no-traverse --error-on-no-transfer --files-from-raw /list /src "$offsite_dest/logical"
  done
  echo "$offsite_name: logical: copied $count dumps"
}

# --- Catalogue -----------------------------------------------------------------
# kind offsite_wal: one row per UTC hour, its finished_at moved forward by
# each run, so the table grows by at most 24 rows a day.
record() {
  local kind=$1 label=$2 catalog started_iso
  started_iso=$(date -u -d "@$started" +%Y-%m-%dT%H:%M:%SZ)
  catalog=$(POSTGRES_SERVICE='' pg_primary 2>/dev/null) || catalog=$pgsvc
  if ! dc exec -T "$catalog" sh -c 'psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
    -v kind="$1" -v label="$2" -v started="$3" -v bytes="$4"' -- "$kind" "$label" "$started_iso" "$bytes_total" <<'SQL'
SELECT to_regclass('public.backup_runs') IS NOT NULL AS has_catalog \gset
\if :has_catalog
INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes)
VALUES (:'kind', :'label', :'started'::timestamptz, now(), :'bytes'::bigint)
ON CONFLICT (label) DO UPDATE SET finished_at = EXCLUDED.finished_at, bytes = backup_runs.bytes + EXCLUDED.bytes;
\endif
SQL
  then
    echo "$offsite_name: WARNING: the copy is complete but could not be recorded in backup_runs" >&2
  fi
}

copy_wal
record offsite_wal "offsite-wal-$(date -u +%Y%m%dT%H)"
if [ "$mode" = all ]; then
  copy_base
  copy_logical
  record offsite "offsite-$(date -u +%Y%m%dT%H%M%SZ)"
fi
echo "$offsite_name: done ($mode, $bytes_total bytes, $(( $(date +%s) - started ))s) to $offsite_dest"
