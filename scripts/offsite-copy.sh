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
#   pitr/base/<id>.json                     its metadata with the name and the
#                                           SHA-256 of the .tar.age, written
#                                           last: a backup without it is
#                                           incomplete
#   pitr/base/<id>.<n>.tar.age              the archive instead, when an
#                                           interrupted run left one without
#                                           metadata under the names before it
#   logical/routevpn-<ts>.dump.age, .json   as scripts/backup.sh wrote them
#
# What is missing is decided by the bucket, not by what this host remembers
# of earlier runs: a run that stopped half-way (killed, network lost, disk
# full) is finished by the next one, which copies only what the bucket does
# not hold yet. The three copies (WAL, base backups, dumps) do not depend on
# each other: when one fails, the others still run, and the script exits
# non-zero at the end.
#
# Each successful copy is recorded in backup_runs (migration 00025): kind
# offsite_wal (one row per hour, updated by every run) and, for "all" when
# the base backups and the dumps were copied, offsite.
# RouteVPNOffsiteWALStale and RouteVPNOffsiteBackupStale fire when they stop.
#
# Environment: the OFFSITE_S3_* settings (scripts/lib/offsite.sh),
# BACKUP_AGE_RECIPIENT (required), OFFSITE_LOGICAL_DIR (default
# /var/backups/routevpn), OFFSITE_STATE_DIR (default /var/lib/routevpn/offsite:
# the names of the WAL files known to be in the bucket, and the lock that
# keeps two copies from running together), OFFSITE_STAGE_DIR (default
# /var/tmp: encrypted WAL before upload), COMPOSE_PROJECT_NAME,
# COMPOSE_FILES, POSTGRES_SERVICE.
#
# A destination managed from the dashboard (ADR-0042) is copied to by the
# backup runner (scripts/backup-runner.sh), which sets OFFSITE_DESTINATION_ID
# to its ID and OFFSITE_STATE_DIR to a directory of its own: the runs are
# then recorded with backup_runs.destination_id and labels ending in the ID,
# so each destination has its own rows and its own WAL bookkeeping.
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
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
destination=${OFFSITE_DESTINATION_ID:-}
if [ -n "$destination" ]; then
  [[ $destination =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] ||
    offsite_fail "OFFSITE_DESTINATION_ID must be a destination ID (a lower-case UUID)"
fi
[ -n "${BACKUP_AGE_RECIPIENT:-}" ] || offsite_fail "BACKUP_AGE_RECIPIENT is required: nothing leaves the host unencrypted"
export BACKUP_AGE_RECIPIENT
logical_dir=${OFFSITE_LOGICAL_DIR:-/var/backups/routevpn}
state_dir=${OFFSITE_STATE_DIR:-/var/lib/routevpn/offsite}
mkdir -p "$state_dir"
# One copy at a time on this host. The systemd units wait for each other
# already (their own lock); this one also covers a run started by hand
# beside them. Two runs side by side would upload the same things: for WAL
# and dumps one of them only fails, but both would write a base backup's
# archive under one name, the later one over the earlier one. Without flock
# (which the units need anyway) the script runs as it did before.
if command -v flock >/dev/null; then
  exec 9> "$state_dir/lock"
  flock -n 9 || { echo "$offsite_name: another copy is running; waiting for it"; flock 9; }
fi
# Any running node: the archive volume is shared. Without one, the WAL and
# the base backups cannot be read and their copies fail; the dumps are files
# on this host and are still copied.
pgsvc=$(pg_target) || pgsvc=''
pg() { local script=$1; shift; dc exec -T -u postgres "$pgsvc" sh -c "$script" -- "$@"; }
need_pg() { [ -n "$pgsvc" ] || offsite_fail "$1: no PostgreSQL node to read the archive from (see above)"; }

started=$(date +%s)
# Staging is bind-mounted into the rclone container, so it must be a path
# the Docker daemon sees (with a containerised CI runner, its work directory).
stage=$(mktemp -d "${OFFSITE_STAGE_DIR:-/var/tmp}/routevpn-offsite.XXXXXX")
trap 'rm -rf "$stage"' EXIT
# The copies run in subshells (run_step), so the total is kept in a file.
: > "$stage/bytes"
add_bytes() { echo "$1" >> "$stage/bytes"; }
bytes_total() { awk '{ s += $1 } END { printf "%.0f\n", s }' "$stage/bytes"; }

# --- WAL ---------------------------------------------------------------------
# The names known to be in the bucket are kept in a state file, so a run
# does not list the whole remote archive. The file is only a cache of what
# the bucket holds. Before anything is encrypted, the bucket is asked for
# each name the cache does not have (one request per name, rc_have). A name
# the bucket already holds was copied by a run that did not live to write it
# down (killed, network lost, disk full): it is written down now and not
# copied again. Encrypting it again would give other bytes for the same
# name, which --immutable refuses, on that run and on every later one.
wal_state="$state_dir/wal-copied"
# What the cache describes: one prefix of one bucket at one endpoint.
wal_dest="$offsite_dest at ${OFFSITE_S3_ENDPOINT:-the default endpoint}"
# wal_copied NAMES adds names (one per line) to the state file.
wal_copied() {
  sort -u "$wal_state" <(printf '%s\n' "$1") > "$wal_state.tmp"
  mv "$wal_state.tmp" "$wal_state"
}

copy_wal() {
  local local_names pending have new n
  need_pg WAL
  # Without the file (a new host, lost state), or when it was written for
  # another bucket or prefix, or by a version of this script that did not
  # note for which, it is built again from the remote listing.
  if [ ! -s "$wal_state" ] || [ "$(cat "$wal_state.dest" 2>/dev/null || true)" != "$wal_dest" ]; then
    rc_ls pitr/wal | sed -n 's/\.age$//p' | sort -u > "$wal_state.tmp"
    mv "$wal_state.tmp" "$wal_state"
    printf '%s\n' "$wal_dest" > "$wal_state.dest.tmp"
    mv "$wal_state.dest.tmp" "$wal_state.dest"
  fi
  # Completed archive files only: archive-wal.sh writes ".<name>.<pid>.tmp"
  # and renames it.
  local_names=$(pg 'cd /archive/wal && ls -1' | { grep -E '^[0-9A-F]{8}[0-9A-Fa-z.]*\.zst$' || true; } | sort)
  pending=$(comm -23 <(printf '%s\n' "$local_names" | sed '/^$/d') <(sort -u "$wal_state") | awk 'NR <= 2000')
  if [ -z "$pending" ]; then
    echo "$offsite_name: WAL: nothing new"
    return
  fi
  printf '%s\n' "$pending" | sed 's/$/.age/' > "$stage/wal-pending"
  have=$(rc_have pitr/wal "$stage/wal-pending" | sed -n 's/\.age$//p' | sort)
  # Only names that were asked for, whatever the listing printed.
  have=$(comm -12 <(printf '%s\n' "$pending") <(printf '%s\n' "$have"))
  if [ -n "$have" ]; then
    wal_copied "$have"
    echo "$offsite_name: WAL: $(grep -c . <<<"$have") files were already in the bucket (an earlier run did not finish); not copied again"
  fi
  new=$(comm -23 <(printf '%s\n' "$pending") <(printf '%s\n' "$have"))
  if [ -z "$new" ]; then
    echo "$offsite_name: WAL: nothing left to copy"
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
  # overwritten (the bucket was just asked, so only a copy running beside
  # this one can cause that; the next run finds its objects).
  # --error-on-no-transfer: every staged file is missing in the bucket, so
  # copying none means the mount was wrong (an empty directory), not success.
  rc -v "$stage/wal:/src:ro" -- copy --immutable --no-traverse --error-on-no-transfer /src "$offsite_dest/pitr/wal"
  wal_copied "$new"
  echo "$offsite_name: WAL: copied $n files"
}

# --- Base backups --------------------------------------------------------------
# base_landed ARCHIVE BYTES: the bucket lists pitr/base/ARCHIVE with BYTES
# bytes, within about half a minute.
base_landed() {
  local try
  for try in 1 2 3 4 5 6; do
    sleep 5
    grep -qxF -- "$2 $1" < <(rc lsf --files-only --format sp --separator ' ' "$offsite_dest/pitr/base/" 2>/dev/null) && return 0
    [ "$try" -lt 6 ] || return 1
  done
}

copy_base() {
  local complete listing remote id meta sum size archive n sum_pid size_pid status
  need_pg base
  # shellcheck disable=SC2016 # expanded in the container
  complete=$(pg 'cd /archive/base && for j in *.json; do b=${j%.json}; [ -d "$b" ] && echo "$b"; done; true' |
    { grep -E '^[0-9]{8}T[0-9]{6}Z-(full|incremental)$' || true; } | sort)
  # One listing: this directory holds two objects for each backup.
  listing=$(rc_ls pitr/base)
  remote=$(sed -n 's/\.json$//p' <<<"$listing" | sort)
  for id in $(comm -23 <(printf '%s\n' "$complete" | sed '/^$/d') <(printf '%s\n' "$remote" | sed '/^$/d')); do
    # An archive without metadata is what an interrupted copy left. It may
    # be cut short and its checksum is not known, so it is not trusted, and
    # it is not overwritten either: this copy takes the next free name,
    # which the metadata records. What was left behind expires with the
    # bucket's lifecycle.
    archive=$id.tar.age n=1
    while grep -qxF -- "$archive" <<<"$listing"; do
      n=$((n + 1))
      archive=$id.$n.tar.age
    done
    [ "$n" -eq 1 ] || echo "$offsite_name: base: $id: an earlier copy was interrupted; this one is $archive"
    # shellcheck disable=SC2016 # expanded in the container
    meta=$(pg 'cat "/archive/base/$1.json"' "$id")
    rm -f "$stage/sum.fifo" "$stage/size.fifo"
    mkfifo "$stage/sum.fifo" "$stage/size.fifo"
    sha256sum < "$stage/sum.fifo" | cut -c1-64 > "$stage/sum" &
    sum_pid=$!
    wc -c < "$stage/size.fifo" | tr -d ' ' > "$stage/size" &
    size_pid=$!
    # The base backup may be removed by pitr-prune.sh while it is read; the
    # systemd units share one lock, and a failed run is retried the next day.
    # shellcheck disable=SC2016 # expanded in the container
    pg 'cd /archive/base && exec tar -cf - "$1" "$1.json"' "$id" |
      age -r "$BACKUP_AGE_RECIPIENT" | tee "$stage/sum.fifo" "$stage/size.fifo" |
      rc rcat "$offsite_dest/pitr/base/$archive" && status=(0 0 0 0) || status=("${PIPESTATUS[@]}")
    wait "$sum_pid" "$size_pid"
    sum=$(cat "$stage/sum") size=$(cat "$stage/size")
    [ ${#sum} -eq 64 ] || offsite_fail "base $id: no checksum"
    [[ $size =~ ^[0-9]+$ ]] || offsite_fail "base $id: no size"
    if [ "${status[*]}" != "0 0 0 0" ]; then
      # Reading, encrypting or counting failed: the stream may be cut short.
      [ "${status[*]:0:3}" = "0 0 0" ] || offsite_fail "base $id: reading or encrypting failed (exit ${status[*]})"
      # Only rclone failed. After a streamed upload it asks for the object
      # (HEAD) to learn its size, and Garage can answer 403 or 404 for a
      # moment after the upload completes. The upload is whole if the bucket
      # lists the object with every byte that was sent.
      base_landed "$archive" "$size" ||
        offsite_fail "base $id: the upload failed (rclone exit ${status[3]})"
      echo "$offsite_name: base: $archive: rclone could not read it back at once; the bucket lists all $size bytes"
    fi
    # The metadata is written last: it marks the copy complete. From a file,
    # not from a stream: rclone uploads a file whole or not at all, so an
    # interrupted run cannot leave empty metadata that would pass for a
    # complete copy.
    rm -rf "$stage/meta"
    mkdir -m 700 "$stage/meta"
    printf '%s, "archive": "%s", "archive_sha256": "%s"}\n' "${meta%\}}" "$archive" "$sum" > "$stage/meta/$id.json"
    rc -v "$stage/meta:/src:ro" -- copy --immutable --no-traverse --error-on-no-transfer /src "$offsite_dest/pitr/base"
    add_bytes "$(printf '%s' "$meta" | sed -n 's/.*"bytes": *\([0-9]*\).*/\1/p')"
    echo "$offsite_name: base: copied $id"
  done
}

# --- Logical dumps -------------------------------------------------------------
copy_logical() {
  local remote json name file want got list count=0 bad=0
  [ -d "$logical_dir" ] || { echo "$offsite_name: logical: $logical_dir does not exist; skipped"; return; }
  # Not being allowed to look is not the same as having nothing to copy.
  [ -r "$logical_dir" ] && [ -x "$logical_dir" ] || offsite_fail "logical: $(id -un) cannot read $logical_dir"
  remote=$(rc_ls logical | sort)
  : > "$stage/dumps"
  : > "$stage/metas"
  for json in "$logical_dir"/routevpn-*.json; do
    [ -s "$json" ] || continue # missing, or reserved by a backup still running
    name=$(basename "$json")
    # With its metadata in the bucket a dump is complete there: nothing of
    # it is read here again.
    grep -qxF -- "$name" <<<"$remote" && continue
    # One dump that cannot be copied does not keep the others on this host;
    # the run fails at the end.
    if [ ! -r "$json" ]; then
      echo "$offsite_name: logical: ERROR: $(id -un) cannot read $name; not copied" >&2
      bad=$((bad + 1))
      continue
    fi
    file=$(sed -n 's/.*"file": *"\([^"]*\)".*/\1/p' "$json")
    if ! grep -q '"encrypted": *true' "$json"; then
      echo "$offsite_name: logical: WARNING: $file is not encrypted; it stays on this host" >&2
      continue
    fi
    case $file in
      routevpn-*.dump.age) ;;
      *)
        echo "$offsite_name: logical: ERROR: $name names an unexpected file '$file'; not copied" >&2
        bad=$((bad + 1))
        continue
        ;;
    esac
    if grep -qxF -- "$file" <<<"$remote"; then
      # The dump is in the bucket and its metadata is not: a run stopped
      # between the two. Only the metadata is missing. (rclone would find
      # the dump unchanged and copy nothing, which --error-on-no-transfer
      # reports as a failure.)
      echo "$offsite_name: logical: $file is already in the bucket (an earlier run did not finish); copying its metadata"
    elif [ ! -r "$logical_dir/$file" ]; then
      echo "$offsite_name: logical: ERROR: $file is missing, or $(id -un) cannot read it; not copied" >&2
      bad=$((bad + 1))
      continue
    else
      want=$(sed -n 's/.*"sha256": *"\([0-9a-f]\{64\}\)".*/\1/p' "$json")
      got=$(sha256sum "$logical_dir/$file" | cut -d' ' -f1)
      if [ "$want" != "$got" ]; then
        echo "$offsite_name: logical: ERROR: $file does not match its checksum; not copied" >&2
        bad=$((bad + 1))
        continue
      fi
      echo "$file" >> "$stage/dumps"
      add_bytes "$(stat -c %s "$logical_dir/$file")"
    fi
    echo "$name" >> "$stage/metas"
    count=$((count + 1))
  done
  # The dumps first, then their metadata. Each list names only files the
  # bucket does not hold, so copying none of a list means the mount was
  # wrong. rclone reads the dumps where they are, in a directory this script
  # did not make: root keeps the capability for that (scripts/lib/offsite.sh).
  for list in dumps metas; do
    [ -s "$stage/$list" ] || continue
    rc "${offsite_as_root[@]}" -v "$logical_dir:/src:ro" -v "$stage/$list:/list:ro" -- \
      copy --immutable --no-traverse --error-on-no-transfer --files-from-raw /list /src "$offsite_dest/logical"
  done
  if [ "$count" -gt 0 ]; then
    echo "$offsite_name: logical: copied $count dumps"
  else
    echo "$offsite_name: logical: nothing new"
  fi
  [ "$bad" -eq 0 ] || offsite_fail "logical: $bad dumps were not copied (see above)"
}

# --- Catalogue -----------------------------------------------------------------
# kind offsite_wal: one row per UTC hour, its finished_at moved forward by
# each run, so the table grows by at most 24 rows a day.
record() {
  local kind=$1 label=$2 catalog started_iso
  started_iso=$(date -u -d "@$started" +%Y-%m-%dT%H:%M:%SZ)
  catalog=$(POSTGRES_SERVICE='' pg_primary 2>/dev/null) || catalog=$pgsvc
  # shellcheck disable=SC2016 # expanded in the container
  # A dashboard destination: its own label, and the destination's ID
  # (00043; a destination deleted meanwhile records none).
  if [ -n "$destination" ]; then label="$label-$destination"; fi
  if ! dc exec -T "$catalog" sh -c 'psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
    -v kind="$1" -v label="$2" -v started="$3" -v bytes="$4" -v destination="$5"' -- \
    "$kind" "$label" "$started_iso" "$(bytes_total)" "$destination" <<'SQL'
SELECT to_regclass('public.backup_runs') IS NOT NULL AS has_catalog,
       EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_name = 'backup_runs' AND column_name = 'destination_id') AS has_destination \gset
\if :has_catalog
\if :has_destination
INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes, destination_id)
SELECT :'kind', :'label', :'started'::timestamptz, now(), :'bytes'::bigint,
       (SELECT id FROM backup_destinations WHERE id::text = nullif(:'destination', ''))
ON CONFLICT (label) DO UPDATE SET finished_at = EXCLUDED.finished_at, bytes = backup_runs.bytes + EXCLUDED.bytes;
\else
INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes)
VALUES (:'kind', :'label', :'started'::timestamptz, now(), :'bytes'::bigint)
ON CONFLICT (label) DO UPDATE SET finished_at = EXCLUDED.finished_at, bytes = backup_runs.bytes + EXCLUDED.bytes;
\endif
\endif
SQL
  then
    echo "$offsite_name: WARNING: the copy is complete but could not be recorded in backup_runs" >&2
  fi
}

# --- Run ---------------------------------------------------------------------
# run_step NAME FUNCTION runs one copy in a subshell and leaves its exit
# status in step_status. In the subshell set -e is in force again, so the
# copy stops at its first failed command (nothing is recorded as copied
# after a failed upload), and only that copy ends: the others still run.
# Call it as a statement of its own. In an "if" or before "||", bash would
# ignore set -e in the whole copy.
failed=''
step_status=0
run_step() {
  set +e
  (
    set -e
    "$2"
  )
  step_status=$?
  set -e
  if [ "$step_status" -ne 0 ]; then
    echo "$offsite_name: $1: FAILED (exit $step_status)" >&2
    failed="$failed $1"
  fi
}

run_step WAL copy_wal
if [ "$step_status" -eq 0 ]; then
  record offsite_wal "offsite-wal-$(date -u +%Y%m%dT%H)"
fi
if [ "$mode" = all ]; then
  daily=ok
  run_step base copy_base
  [ "$step_status" -eq 0 ] || daily=failed
  run_step logical copy_logical
  [ "$step_status" -eq 0 ] || daily=failed
  # The daily row says that the base backups and the dumps are off the host;
  # the WAL has its own row and its own alert.
  if [ "$daily" = ok ]; then
    record offsite "offsite-$(date -u +%Y%m%dT%H%M%SZ)"
  fi
fi
if [ -n "$failed" ]; then
  echo "$offsite_name: FAILED ($mode):$failed (see above). What was copied stays; a later run copies only what is still missing." >&2
  exit 1
fi
echo "$offsite_name: done ($mode, $(bytes_total) bytes, $(( $(date +%s) - started ))s) to $offsite_dest"
