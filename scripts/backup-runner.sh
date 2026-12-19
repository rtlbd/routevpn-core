#!/usr/bin/env bash
# The backup runner (ADR-0042; docs/operations/backup-restore.md#the-dashboard).
#
#   scripts/backup-runner.sh           run until stopped (routevpn-backup-runner.service)
#   scripts/backup-runner.sh once      one round: heartbeat, settings, one operation (tests)
#
# Administrators manage backups from the dashboard; the API only queues
# operations in backup_operations. This root service on the database host
# takes them one at a time, checks every parameter again, and runs the
# existing scripts: backup.sh, pitr-backup.sh, offsite-copy.sh,
# offsite-fetch.sh, restore.sh (also --verify, a test restore) and
# pitr-restore.sh. It never runs anything
# else, and nothing it reads from the database becomes a command: every
# value is matched against a fixed pattern first.
#
# It also
#   - reports a heartbeat and what is on the host (the dumps in BACKUP_DIR,
#     the base backups in the archive) to backup_runner_state;
#   - applies the schedule and retention set in the dashboard to the backup
#     timers, with drop-ins named 50-dashboard.conf;
#   - copies the WAL to every enabled dashboard destination every few
#     minutes, and queues the daily off-host copy at the set time.
#
# Secrets: the destinations' secret keys and a restore's (or a test
# restore's) age identity are
# sealed in the database. `admin backup-runner secrets` (cmd/admin), which
# holds the key, writes them as files into a directory of this service's
# tmpfs (RuntimeDirectory, /run/routevpn-backup), mounted into the one-off
# admin container; they are removed when the operation ends.
#
# Environment (from /etc/routevpn/backup.env): COMPOSE_PROJECT_NAME,
# COMPOSE_FILES, BACKUP_AGE_RECIPIENT, POSTGRES_SERVICE; BACKUP_DIR (default
# /var/backups/routevpn), BACKUP_RUNNER_RUN_DIR (default
# /run/routevpn-backup), BACKUP_RUNNER_STATE_DIR (default
# /var/lib/routevpn/backup-runner), BACKUP_RUNNER_OFFSITE_STATE_DIR (default
# /var/lib/routevpn/offsite; each destination keeps its record of the copied
# WAL in dest-<id> there), BACKUP_RUNNER_APP_UID (the application
# image's user, default 65532), ROUTEVPN_SYSTEMD_DIR (default
# /etc/systemd/system), BACKUP_RUNNER_TOTP_KEY_FILE (default: the file of the
# compose secret totp_encryption_key), BACKUP_RUNNER_POLL (seconds between rounds, default
# 5), BACKUP_RUNNER_SCHEDULE=0 (do not touch the timers), BACKUP_RUNNER_SYSTEMCTL
# (a stand-in for systemctl, for tests: then systemd need not run).
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
# The path it was started through is kept: when a deploy moves "current" to
# a new release (and later removes this one), the runner leaves when idle and
# systemd starts it again in the new release.
started_through=$(cd "$(dirname "$0")/.." && pwd -L)
cd -P "$(dirname "$0")/.."
export LC_ALL=C
umask 077
mode=${1:-loop}
case $mode in loop | once) ;; *) echo "usage: scripts/backup-runner.sh [once]" >&2; exit 2 ;; esac

runner_version=1
backup_dir=${BACKUP_DIR:-/var/backups/routevpn}
run_dir=${BACKUP_RUNNER_RUN_DIR:-/run/routevpn-backup}
state_dir=${BACKUP_RUNNER_STATE_DIR:-/var/lib/routevpn/backup-runner}
app_uid=${BACKUP_RUNNER_APP_UID:-65532}
systemd_dir=${ROUTEVPN_SYSTEMD_DIR:-/etc/systemd/system}
offsite_state=${BACKUP_RUNNER_OFFSITE_STATE_DIR:-/var/lib/routevpn/offsite}
systemctl=${BACKUP_RUNNER_SYSTEMCTL:-systemctl}
poll=${BACKUP_RUNNER_POLL:-5}
lock_file=${BACKUP_RUNNER_LOCK:-/run/lock/routevpn-backup.lock}
[[ $app_uid =~ ^[0-9]+$ && $poll =~ ^[0-9]+$ ]] || { echo "backup-runner: BACKUP_RUNNER_APP_UID and BACKUP_RUNNER_POLL are numbers" >&2; exit 2; }
# Only the identity an operation brings decrypts anything.
unset AGE_IDENTITY_FILE
mkdir -p "$run_dir" "$state_dir" "$backup_dir"
chmod 0700 "$run_dir" "$state_dir"

# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh

say() { echo "backup-runner: $*"; }

# text BYTES: the end of stdin as valid UTF-8 without NUL bytes, for a text
# column (a cut can split a character).
text() { tail -c "$1" | tr -d '\000' | iconv -c -f UTF-8 -t UTF-8 2>/dev/null || true; }

uuid_re='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
dump_re='^routevpn-[0-9]{8}T[0-9]{6}Z$'
base_re='^[0-9]{8}T[0-9]{6}Z-(full|incremental)$'
time_re='^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'
hhmm_re='^([01][0-9]|2[0-3]):[0-5][0-9]$'
# An X25519 key (62 characters) or a hybrid ML-KEM-768 + X25519 one (1959,
# age1pq1...; age 1.4 and later make these by default).
recipient_re='^age1(pq1)?[a-z0-9]+$'

# --- Database ------------------------------------------------------------------
# sql [-v name=value ...] < SQL: runs SQL as the database owner on the
# primary; values reach psql as variables (:'name'), never inside the SQL.
sql() {
  dc exec -T "$pgsvc" sh -c 'psql -X -q -At -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" "$@"' -- "$@"
}

have_tables() {
  [ "$(sql <<<"SELECT to_regclass('public.backup_operations') IS NOT NULL AND to_regclass('public.backup_runner_state') IS NOT NULL")" = t ]
}

started_iso=$(date -u +%Y-%m-%dT%H:%M:%SZ)
recipient=${BACKUP_AGE_RECIPIENT:-}
[[ $recipient =~ $recipient_re ]] && { [ ${#recipient} = 62 ] || [ ${#recipient} = 1959 ]; } || recipient=''

# inventory prints what is on the host as JSON (BackupOverview.runner.inventory).
inventory() {
  local f name data enc sep='' out='{"logical":['
  for f in "$backup_dir"/routevpn-*.json; do
    [ -f "$f" ] && [ ! -L "$f" ] || continue
    name=${f##*/}
    name=${name%.json}
    [[ $name =~ $dump_re ]] || continue
    if [ -f "$backup_dir/$name.dump.age" ]; then
      data="$backup_dir/$name.dump.age" enc=true
    elif [ -f "$backup_dir/$name.dump" ]; then
      data="$backup_dir/$name.dump" enc=false
    else
      continue
    fi
    out+="$sep{\"name\":\"$name\",\"bytes\":$(stat -c %s "$data"),\"encrypted\":$enc,\"modified_at\":\"$(date -u -d "@$(stat -c %Y "$data")" +%Y-%m-%dT%H:%M:%SZ)\"}"
    sep=,
  done
  out+='],"base":['
  sep=''
  local id at kind
  # shellcheck disable=SC2016 # expanded in the container
  while read -r id at; do
    [[ $id =~ $base_re && $at =~ ^[0-9]+$ ]] || continue
    kind=${id##*-}
    out+="$sep{\"id\":\"$id\",\"kind\":\"$kind\",\"modified_at\":\"$(date -u -d "@$at" +%Y-%m-%dT%H:%M:%SZ)\"}"
    sep=,
  done < <(dc exec -T "$pgsvc" sh -c 'cd /archive/base 2>/dev/null || exit 0
    for f in *.json; do [ -f "$f" ] && printf "%s %s\n" "${f%.json}" "$(stat -c %Y "$f")"; done' 2>/dev/null || true)
  out+=']'
  local free
  free=$(df -P -B1 "$backup_dir" 2>/dev/null | awk 'NR == 2 { print $4 }') || free=''
  [[ $free =~ ^[0-9]+$ ]] && out+=",\"backup_dir_free_bytes\":$free"
  free=$(dc exec -T "$pgsvc" sh -c 'df -P -B1 /archive 2>/dev/null' 2>/dev/null | awk 'NR == 2 { print $4 }') || free=''
  [[ $free =~ ^[0-9]+$ ]] && out+=",\"archive_free_bytes\":$free"
  printf '%s}' "$out"
}

# heartbeat [inventory-json]: an empty inventory keeps the stored one.
heartbeat() {
  sql -v host="$(hostname)" -v version="$runner_version" -v recipient="$recipient" -v inv="${1:-}" -v started="$started_iso" <<'SQL' >/dev/null
INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version, age_recipient, inventory, started_at)
VALUES (now(), left(:'host', 253), :'version', nullif(:'recipient', ''), coalesce(nullif(:'inv', '')::jsonb, '{}'), :'started')
ON CONFLICT (id) DO UPDATE SET heartbeat_at = now(), hostname = EXCLUDED.hostname, runner_version = EXCLUDED.runner_version,
    age_recipient = EXCLUDED.age_recipient, started_at = EXCLUDED.started_at,
    inventory = CASE WHEN :'inv' = '' THEN backup_runner_state.inventory ELSE EXCLUDED.inventory END;
SQL
}

# op_step ID STEP: what the operation is doing now.
op_step() {
  say "operation $1: $2"
  sql -v id="$1" -v step="$2" <<'SQL' >/dev/null 2>&1 || true
UPDATE backup_operations SET step = left(:'step', 200), updated_at = now() WHERE id = :'id' AND status = 'running';
SQL
}

# op_log ID FILE: the end of the operation's log. During a restore the
# database is away: then nothing is written.
op_log() {
  [ -s "$2" ] || return 0
  sql -v id="$1" -v log="$(text 16000 < "$2")" <<'SQL' >/dev/null 2>&1 || true
UPDATE backup_operations SET log_tail = :'log', updated_at = now() WHERE id = :'id' AND status = 'running';
SQL
}

# op_finish ID STATUS ERROR RESULT-JSON LOG-FILE
op_finish() {
  local log=''
  [ ! -s "$5" ] || log=$(text 16000 < "$5")
  sql -v id="$1" -v status="$2" -v err="$(printf '%s' "$3" | text 1900)" -v result="$4" -v log="$log" <<'SQL' >/dev/null
UPDATE backup_operations SET status = :'status', step = 'done', finished_at = now(), updated_at = now(),
    error = nullif(:'err', ''), result = nullif(:'result', '')::jsonb, log_tail = nullif(:'log', ''), secret_sealed = NULL
WHERE id = :'id';
SQL
}

# --- Settings ------------------------------------------------------------------
# Applied settings: the version in the state file and in backup_runner_state.
settings_file="$state_dir/settings"
keep_days=14
wal_minutes=5
offsite_time=04:15

read_settings() {
  local row
  row=$(sql <<<"SELECT version, logical_keep_days, pitr_keep_full, full_weekday, to_char(pitr_time, 'HH24:MI'),
    to_char(prune_time, 'HH24:MI'), to_char(logical_time, 'HH24:MI'), to_char(offsite_time, 'HH24:MI'), offsite_wal_minutes
    FROM backup_settings") || return 1
  IFS='|' read -r s_version s_keep_days s_keep_full s_weekday s_pitr s_prune s_logical s_offsite s_wal <<<"$row"
  [[ $s_version =~ ^[0-9]+$ && $s_keep_days =~ ^[0-9]+$ && $s_keep_full =~ ^[0-9]+$ && $s_weekday =~ ^[0-6]$ &&
    $s_pitr =~ $hhmm_re && $s_prune =~ $hhmm_re && $s_logical =~ $hhmm_re && $s_offsite =~ $hhmm_re && $s_wal =~ ^[0-9]+$ ]] || {
    say "the backup settings in the database are not valid; ignored"
    return 1
  }
  ((s_keep_days >= 1 && s_keep_days <= 365 && s_keep_full >= 1 && s_keep_full <= 52 && s_wal >= 1 && s_wal <= 60)) || return 1
  keep_days=$s_keep_days wal_minutes=$s_wal offsite_time=$s_offsite
}

# dropin UNIT CONTENT: writes UNIT.d/50-dashboard.conf when it differs.
dropins_changed=''
dropin() {
  local d="$systemd_dir/$1.d" f
  f="$d/50-dashboard.conf"
  if [ -f "$f" ] && [ "$(cat "$f")" = "$2" ]; then return 0; fi
  install -d -m 0755 "$d"
  printf '%s\n' "$2" > "$f.tmp"
  chmod 0644 "$f.tmp"
  mv -f "$f.tmp" "$f"
  dropins_changed=1
}

apply_settings() {
  read_settings || return 0
  local applied=''
  [ ! -f "$settings_file" ] || applied=$(cat "$settings_file")
  [ "$applied" != "$s_version" ] || return 0
  local err=''
  if [ "${BACKUP_RUNNER_SCHEDULE:-1}" = 0 ]; then
    : # tests: the version is recorded, the timers are left alone
  elif { [ ! -d /run/systemd/system ] && [ -z "${BACKUP_RUNNER_SYSTEMCTL:-}" ]; } || ! command -v "$systemctl" >/dev/null; then
    err="systemd is not running on $(hostname): the schedule cannot be applied"
  else
    local days=(Sun Mon Tue Wed Thu Fri Sat) others='' i
    for i in 0 1 2 3 4 5 6; do
      [ "$i" = "$s_weekday" ] || others+="${others:+,}${days[$i]}"
    done
    dropins_changed=''
    dropin routevpn-pitr-full.timer "[Timer]
OnCalendar=
OnCalendar=${days[$s_weekday]} *-*-* $s_pitr:00"
    dropin routevpn-pitr-incremental.timer "[Timer]
OnCalendar=
OnCalendar=$others *-*-* $s_pitr:00"
    dropin routevpn-pitr-prune.timer "[Timer]
OnCalendar=
OnCalendar=*-*-* $s_prune:00"
    dropin routevpn-pitr-prune.service "[Service]
ExecStart=
ExecStart=/usr/bin/flock /run/lock/routevpn-backup.lock scripts/pitr-prune.sh --keep-full $s_keep_full"
    dropin routevpn-backup.timer "[Timer]
OnCalendar=
OnCalendar=*-*-* $s_logical:00"
    dropin routevpn-backup.service "[Service]
ExecStart=
ExecStart=/usr/bin/flock /run/lock/routevpn-backup.lock /usr/bin/env BACKUP_KEEP_DAYS=$s_keep_days scripts/backup.sh /var/backups/routevpn"
    dropin routevpn-offsite.timer "[Timer]
OnCalendar=
OnCalendar=*-*-* $s_offsite:00"
    dropin routevpn-offsite-wal.timer "[Timer]
OnCalendar=
OnCalendar=*:0/$s_wal"
    if [ -n "$dropins_changed" ]; then
      if ! "$systemctl" daemon-reload; then
        err="systemctl daemon-reload failed"
      else
        # Only timers that are running take the new schedule now; the
        # others keep it for when they are enabled.
        "$systemctl" try-restart routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer \
          routevpn-backup.timer routevpn-offsite.timer routevpn-offsite-wal.timer || err="could not restart the backup timers"
      fi
    fi
  fi
  sql -v version="$s_version" -v err="$err" <<'SQL' >/dev/null
UPDATE backup_runner_state SET settings_version = :'version'::integer, settings_error = nullif(:'err', '');
SQL
  if [ -z "$err" ]; then
    printf '%s\n' "$s_version" > "$settings_file"
    say "applied backup settings version $s_version"
  else
    say "backup settings version $s_version: $err"
  fi
}

# --- Secrets -------------------------------------------------------------------
# A directory per operation in the tmpfs; xfer is the one-off admin
# container's /xfer.
opdir=''
xfer=''
new_opdir() {
  opdir="$run_dir/op-$1"
  xfer="$opdir/xfer"
  mkdir -m 0700 "$opdir"
  install -d -m 0700 -o "$app_uid" -g "$app_uid" "$xfer"
}
drop_opdir() {
  if [ -n "$opdir" ] && [ -d "$opdir" ]; then
    find "$opdir" -type f -exec truncate -s 0 {} + 2>/dev/null || true
    rm -rf -- "$opdir"
  fi
  opdir='' xfer=''
}

# key_file prints the host path of the compose secret totp_encryption_key,
# the key the destinations and identities are sealed with
# (BACKUP_RUNNER_TOTP_KEY_FILE, or the path in the rendered Compose
# configuration).
key_file() {
  local f=${BACKUP_RUNNER_TOTP_KEY_FILE:-}
  if [ -z "$f" ]; then
    f=$(dc config 2>/dev/null | awk '
      /^secrets:/ { s = 1; next }
      s && /^[^ ]/ { s = 0 }
      s && /^  totp_encryption_key:/ { k = 1; next }
      k && /^  [^ ]/ { k = 0 }
      k && /^    file: / { print $2; exit }')
  fi
  [[ $f == /* ]] && [ -f "$f" ] || { say "the key file (compose secret totp_encryption_key) was not found"; return 1; }
  printf '%s' "$f"
}

# admin ARGS...: the admin CLI in a one-off container, with the key and xfer
# (as /xfer). The CLI is not given the key otherwise
# (docs/operations/key-rotation.md).
admin() {
  local key
  key=$(key_file) || return 1
  dc run --rm -T --no-deps -v "$xfer:/xfer" -v "$key:/run/secrets/totp_encryption_key:ro" \
    -e AUTH_TOTP_ENCRYPTION_KEY_FILE=/run/secrets/totp_encryption_key admin "$@"
}

# secrets ARGS...: runs `admin backup-runner secrets --dir /xfer ARGS...`.
# The container has exited when this returns, so what it left in xfer
# changes no more; only regular files are taken from there.
secrets() {
  admin backup-runner secrets --dir /xfer "$@" > "$opdir/secrets.out"
}

# take FILE DEST: copies a regular file the container wrote into the
# runner's own space.
take() {
  local src="$xfer/$1"
  [ -f "$src" ] && [ ! -L "$src" ] || { say "the admin container did not write $1"; return 1; }
  [ "$(stat -c %s "$src")" -le 4096 ] || { say "$1 is too large"; return 1; }
  cat < "$src" > "$2"
  chmod 0600 "$2"
  : > "$src"
}

# load_destination ID: exports the destination's OFFSITE_* settings from the
# file the admin container wrote; each value is checked against its pattern.
load_destination() {
  local id=$1 line name value env="$opdir/$1.env"
  take "$id.env" "$env" || return 1
  take "$id.secret" "$opdir/$id.secret" || return 1
  unset OFFSITE_S3_BUCKET OFFSITE_S3_PREFIX OFFSITE_S3_ENDPOINT OFFSITE_S3_REGION OFFSITE_S3_PROVIDER \
    OFFSITE_S3_ACCESS_KEY_ID OFFSITE_S3_ACCESS_KEY_ID_FILE OFFSITE_S3_SECRET_ACCESS_KEY OFFSITE_S3_SECRET_ACCESS_KEY_FILE \
    OFFSITE_DESTINATION_ID OFFSITE_DESTINATION_VERSION
  while IFS= read -r line; do
    [[ $line =~ ^([A-Z0-9_]+)=(.*)$ ]] || { say "destination $id: unexpected line"; return 1; }
    name=${BASH_REMATCH[1]} value=${BASH_REMATCH[2]}
    case $name in
      OFFSITE_DESTINATION_ID) [[ $value =~ $uuid_re && $value = "$id" ]] ;;
      OFFSITE_DESTINATION_VERSION) [[ $value =~ ^[0-9]+$ ]] ;;
      OFFSITE_S3_PROVIDER) [[ $value =~ ^(Cloudflare|Other)$ ]] ;;
      OFFSITE_S3_ENDPOINT) [[ -z $value || $value =~ ^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] ;;
      OFFSITE_S3_BUCKET) [[ $value =~ ^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$ ]] ;;
      OFFSITE_S3_PREFIX) [[ $value =~ ^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$ && ! $value =~ (^|/)\.\.?(/|$) ]] ;;
      OFFSITE_S3_REGION) [[ $value =~ ^[a-z0-9-]{0,32}$ ]] ;;
      OFFSITE_S3_ACCESS_KEY_ID) [[ $value =~ ^[A-Za-z0-9+/=_.-]{1,128}$ ]] ;;
      *) false ;;
    esac || { say "destination $id: $name is not valid"; return 1; }
    export "$name=$value"
  done < "$env"
  [ "${OFFSITE_DESTINATION_ID:-}" = "$id" ] && [ -n "${OFFSITE_S3_BUCKET:-}" ] || { say "destination $id: incomplete settings"; return 1; }
  grep -Eqx '[A-Za-z0-9+/=_.~-]{8,128}' "$opdir/$id.secret" || { say "destination $id: the secret key is not valid"; return 1; }
  export OFFSITE_S3_SECRET_ACCESS_KEY_FILE="$opdir/$id.secret"
  # Each destination keeps its own record of the WAL it holds.
  export OFFSITE_STATE_DIR="$offsite_state/dest-$id"
  export OFFSITE_LOGICAL_DIR="$backup_dir"
}

# take_identity: the restore's age identity, when the operation has one.
take_identity() {
  grep -qx identity "$opdir/secrets.out" || return 0
  take identity "$opdir/identity" || return 1
  grep -Eqx 'AGE-SECRET-KEY-(PQ-)?1[0-9A-Z]{58}' "$opdir/identity" || { say "the identity is not an age identity"; return 1; }
  export AGE_IDENTITY_FILE="$opdir/identity"
}

# --- Operations ----------------------------------------------------------------
# An operation runs in a subshell; what it found (JSON, BackupOperation.result)
# it writes to $opdir/result.

# copy_to DEST MODE: scripts/offsite-copy.sh MODE to one destination.
copy_to() {
  (
    load_destination "$1"
    exec scripts/offsite-copy.sh "$2"
  )
}

op_backup_logical() { BACKUP_KEEP_DAYS=$keep_days scripts/backup.sh "$backup_dir"; }
op_backup_full() { scripts/pitr-backup.sh full; }
op_backup_incremental() { scripts/pitr-backup.sh incremental; }

op_offsite_copy() {
  local id ids=() failed=0
  if [ -n "$p_dest" ]; then secrets --destination "$p_dest"; else secrets; fi
  mapfile -t ids < <(grep -E "$uuid_re" "$opdir/secrets.out" || true)
  [ "${#ids[@]}" -gt 0 ] || { echo "no enabled destination"; return 1; }
  for id in "${ids[@]}"; do
    op_step "$op_id" "copying to destination $id"
    copy_to "$id" all || failed=$((failed + 1))
  done
  [ "$failed" -eq 0 ] || { echo "the copy to $failed of ${#ids[@]} destinations failed"; return 1; }
}

op_destination_test() {
  secrets --destination "$p_dest"
  local started bytes
  started=$(date +%s)
  printf 'RouteVPN connection test %s from %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$(hostname)" > "$opdir/probe"
  bytes=$(stat -c %s "$opdir/probe")
  (
    load_destination "$p_dest"
    offsite_name=destination-test
    # shellcheck source=scripts/lib/offsite.sh
    . scripts/lib/offsite.sh
    offsite_init
    rc rcat "$offsite_dest/connection-test/$op_id.txt" < "$opdir/probe"
    echo "wrote $offsite_dest/connection-test/$op_id.txt"
  )
  printf '{"bytes":%s,"seconds":%s}' "$bytes" "$(($(date +%s) - started))" > "$opdir/result"
}

op_destination_list() {
  secrets --destination "$p_dest"
  (
    load_destination "$p_dest"
    offsite_name=destination-list
    # shellcheck source=scripts/lib/offsite.sh
    . scripts/lib/offsite.sh
    offsite_init
    rc_ls logical | sed -n 's/\.json$//p' | grep -E "$dump_re" | sort -r > "$opdir/logical" || true
    rc_ls pitr/base | sed -n 's/\.json$//p' | grep -E "$base_re" | sort -r > "$opdir/base" || true
  )
  local n sep='' out='{"logical":['
  while read -r n; do out+="$sep\"$n\""; sep=,; done < "$opdir/logical"
  out+='],"base":['
  sep=''
  while read -r n; do out+="$sep\"$n\""; sep=,; done < "$opdir/base"
  printf '%s]}' "$out" > "$opdir/result"
  echo "$(wc -l < "$opdir/logical") dumps and $(wc -l < "$opdir/base") base backups in the destination"
}

# A restore. The current database is backed up first; the record of the
# operation is saved before the database is replaced and written into the
# new one afterwards (admin backup-runner restore-finished).
op_restore() {
  if [ "$p_source" = destination ]; then
    secrets --destination "$p_dest" --operation "$op_id"
  else
    secrets --operation "$op_id"
  fi
  take_identity
  sql -v id="$op_id" > "$xfer/record.json" <<'SQL'
SELECT row_to_json(x) FROM (SELECT o.id, o.kind, o.params, o.reason, o.requested_by, u.email AS requested_by_email,
    o.created_at, o.started_at FROM backup_operations o LEFT JOIN users u ON u.id = o.requested_by WHERE o.id = :'id') x;
SQL
  [ -s "$xfer/record.json" ] || { echo "the operation could not be saved"; return 1; }
  chown "$app_uid:$app_uid" "$xfer/record.json"

  op_step "$op_id" "backing up the current database"
  BACKUP_KEEP_DAYS='' scripts/backup.sh "$backup_dir"

  local fetch_dir="$backup_dir/restore-$op_id" file=''
  if [ "$p_source" = destination ]; then
    op_step "$op_id" "fetching from the destination"
    mkdir -p "$fetch_dir"
    if [ "$op_kind" = restore_logical ]; then
      ( load_destination "$p_dest"; exec scripts/offsite-fetch.sh logical "$p_dump" "$fetch_dir" )
      file="$fetch_dir/$p_dump.dump.age"
    else
      ( load_destination "$p_dest"; OFFSITE_FETCH_DIR="$fetch_dir" exec scripts/offsite-fetch.sh pitr )
    fi
  elif [ "$op_kind" = restore_logical ]; then
    if [ -f "$backup_dir/$p_dump.dump.age" ]; then file="$backup_dir/$p_dump.dump.age"; else file="$backup_dir/$p_dump.dump"; fi
    [ -f "$file" ] && [ ! -L "$file" ] || { echo "$p_dump is not in $backup_dir"; return 1; }
  fi
  if [[ $file == *.age ]] && [ -z "${AGE_IDENTITY_FILE:-}" ]; then
    echo "$p_dump is encrypted and no identity was given"
    return 1
  fi

  op_step "$op_id" "restoring (the API is stopped until the restore ends)"
  if [ "$op_kind" = restore_logical ]; then
    RESTORE_KEEP_EDGE=1 scripts/restore.sh "$file" --yes
  elif [ "$p_target" = latest ]; then
    RESTORE_KEEP_EDGE=1 scripts/pitr-restore.sh --latest --yes
  else
    # 2026-11-28T03:45:00Z -> '2026-11-28 03:45:00+00'
    local t=${p_time/T/ }
    RESTORE_KEEP_EDGE=1 scripts/pitr-restore.sh --target-time "${t%Z}+00" --yes
  fi
  [ ! -d "$fetch_dir" ] || rm -rf -- "$fetch_dir"
}

# A test restore (migration 00046): the dump, fetched from a destination if
# need be, is restored into a scratch database beside the database, checked,
# migrated and dropped (scripts/restore.sh --verify). Nothing else is
# touched; the outcome is the operation's result.
op_verify_logical() {
  if [ "$p_source" = destination ]; then
    secrets --destination "$p_dest" --operation "$op_id"
  else
    secrets --operation "$op_id"
  fi
  take_identity
  local fetch_dir="$backup_dir/restore-$op_id" file
  if [ "$p_source" = destination ]; then
    op_step "$op_id" "fetching from the destination"
    mkdir -p "$fetch_dir"
    ( load_destination "$p_dest"; exec scripts/offsite-fetch.sh logical "$p_dump" "$fetch_dir" )
    file="$fetch_dir/$p_dump.dump.age"
  else
    if [ -f "$backup_dir/$p_dump.dump.age" ]; then file="$backup_dir/$p_dump.dump.age"; else file="$backup_dir/$p_dump.dump"; fi
    [ -f "$file" ] && [ ! -L "$file" ] || { echo "$p_dump is not in $backup_dir"; return 1; }
  fi
  if [[ $file == *.age ]] && [ -z "${AGE_IDENTITY_FILE:-}" ]; then
    echo "$p_dump is encrypted and no identity was given"
    return 1
  fi
  op_step "$op_id" "test restore into a scratch database (the database and the services are not touched)"
  RESTORE_RESULT_FILE="$opdir/result" scripts/restore.sh "$file" --verify
  [ ! -d "$fetch_dir" ] || rm -rf -- "$fetch_dir"
}

# The outcome of the last operations, kept on the host: a restored database
# holds a dump's own operation as still running (the dump was made while it
# ran), and a restore marks such operations interrupted. Afterwards their
# outcome is written back from here.
finished_file="$state_dir/finished"
remember() {
  printf '%s %s\n' "$1" "$2" >> "$finished_file"
  tail -n 100 "$finished_file" > "$finished_file.tmp" && mv -f "$finished_file.tmp" "$finished_file"
}
replay_finished() {
  local id status
  [ -f "$finished_file" ] || return 0
  while read -r id status; do
    [[ $id =~ $uuid_re && $status =~ ^(succeeded|failed)$ ]] || continue
    sql -v id="$id" -v status="$status" <<'SQL' >/dev/null 2>&1 || true
UPDATE backup_operations SET status = :'status', step = 'done', updated_at = now(),
    error = CASE WHEN :'status' = 'succeeded' THEN NULL ELSE 'failed; the details went with the database the restore replaced' END,
    log_tail = 'Recorded again after a restore: the log went with the database the restore replaced.'
WHERE id = :'id' AND status = 'failed' AND error LIKE 'interrupted:%';
SQL
  done < "$finished_file"
}

# finish_restore STATUS ERROR LOG: records the restore in the database the
# restore left, as the admin CLI (audit, e-mail); falls back to a plain
# update when that fails.
finish_restore() {
  printf '%s' "$2" | text 1900 > "$xfer/error"
  [ ! -s "$3" ] || text 16000 < "$3" > "$xfer/log"
  chown "$app_uid:$app_uid" "$xfer/error" "$xfer/log" 2>/dev/null || true
  pgsvc=$(pg_target) || true
  if admin backup-runner restore-finished --dir /xfer --status "$1"; then
    replay_finished
    return 0
  fi
  say "operation $op_id: could not record the restore with the admin CLI; recording it directly"
  op_finish "$op_id" "$1" "$2" '' "$3" || say "operation $op_id: could not record the restore at all"
}

# run_op: the operation claimed in op_* variables.
run_op() {
  local log status=succeeded err='' pusher result=''
  new_opdir "$op_id"
  log="$opdir/log"
  : > "$log"
  # Validate everything again: the database is not trusted with commands.
  case $op_kind in
    backup_logical | backup_full | backup_incremental) ;;
    offsite_copy) [ -z "$p_dest" ] || [[ $p_dest =~ $uuid_re ]] || err="invalid destination" ;;
    destination_test | destination_list) [[ $p_dest =~ $uuid_re ]] || err="invalid destination" ;;
    restore_logical | restore_pitr | verify_logical)
      case $p_source in
        local) [ -z "$p_dest" ] || err="invalid source" ;;
        destination) [[ $p_dest =~ $uuid_re ]] || err="invalid destination" ;;
        *) err="invalid source" ;;
      esac
      if [ "$op_kind" != restore_pitr ]; then
        [[ $p_dump =~ $dump_re ]] || err="invalid dump"
      else
        case $p_target in
          latest) ;;
          time) [[ $p_time =~ $time_re ]] || err="invalid target time" ;;
          *) err="invalid target" ;;
        esac
      fi
      ;;
    *) err="unknown kind" ;;
  esac
  if [ -n "$err" ]; then
    say "operation $op_id ($op_kind) refused: $err"
    op_finish "$op_id" failed "refused by the runner: $err" '' "$log" || true
    drop_opdir
    return 0
  fi

  say "operation $op_id: $op_kind started"
  # The log reaches the dashboard every few seconds, the heartbeat too.
  (
    while sleep 5; do
      op_log "$op_id" "$log"
      heartbeat '' >/dev/null 2>&1 || true
    done
  ) &
  pusher=$!
  # One backup job at a time on this host: the timers' units take the same
  # lock. The heartbeat goes on while this waits.
  if ! flock -n 8; then
    op_step "$op_id" "waiting for another backup job to finish"
    flock 8
  fi
  set +e
  (
    set -e
    "op_${op_kind/restore_*/restore}"
  ) >> "$log" 2>&1
  local rc=$?
  set -e
  [ ! -f "$opdir/result" ] || result=$(head -c 190000 "$opdir/result")
  kill "$pusher" 2>/dev/null || true
  wait "$pusher" 2>/dev/null || true
  flock -u 8
  if [ "$rc" -ne 0 ]; then
    status=failed
    err=$(grep -v '^$' "$log" | tail -n 3 | tr '\n' ' ')
    err=${err:-exit status $rc}
  fi
  # The fetched copies of a failed restore or test restore are not kept.
  [ ! -d "$backup_dir/restore-$op_id" ] || rm -rf -- "$backup_dir/restore-$op_id"
  case $op_kind in
    restore_*) finish_restore "$status" "$err" "$log" ;;
    *)
      op_finish "$op_id" "$status" "$err" "$result" "$log" || say "operation $op_id: could not record the result"
      remember "$op_id" "$status"
      ;;
  esac
  say "operation $op_id: $op_kind $status"
  drop_opdir
}

# claim: the oldest queued operation becomes running; sets op_* and p_*.
claim() {
  local row
  row=$(sql <<'SQL'
UPDATE backup_operations SET status = 'running', started_at = now(), updated_at = now(), step = 'starting'
WHERE id = (SELECT id FROM backup_operations WHERE status = 'queued' ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING id, kind, coalesce(params->>'destination_id', ''), coalesce(params->>'source', ''), coalesce(params->>'dump', ''),
    coalesce(params->>'target', ''), coalesce(to_char((params->>'target_time')::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '');
SQL
  ) || return 1
  [ -n "$row" ] || return 1
  IFS='|' read -r op_id op_kind p_dest p_source p_dump p_target p_time <<<"$row"
  [[ $op_id =~ $uuid_re ]] || return 1
}

# --- Scheduled off-host copies to the dashboard destinations -------------------
wal_mark="$state_dir/wal-last"
daily_mark="$state_dir/daily-last"

destinations_enabled() {
  [ "$(sql <<<"SELECT count(*) FROM backup_destinations WHERE enabled")" -gt 0 ] 2>/dev/null
}

wal_tick() {
  [ -n "$recipient" ] || return 0
  local now last=0
  now=$(date +%s)
  [ ! -f "$wal_mark" ] || last=$(cat "$wal_mark")
  [[ $last =~ ^[0-9]+$ ]] || last=0
  ((now - last >= wal_minutes * 60)) || return 0
  echo "$now" > "$wal_mark"
  destinations_enabled || return 0
  op_id=wal-$now
  new_opdir "$op_id"
  local id
  if secrets; then
    while read -r id; do
      [[ $id =~ $uuid_re ]] || continue
      copy_to "$id" wal > "$opdir/log-$id" 2>&1 || { say "WAL copy to destination $id failed:"; tail -n 5 "$opdir/log-$id"; }
    done < "$opdir/secrets.out"
  else
    say "WAL copy: the destinations could not be read"
  fi
  drop_opdir
}

# daily_tick queues the daily copy of everything (an operation the
# dashboard shows) once a day, at or after offsite_time.
daily_tick() {
  local today last=''
  today=$(date +%F)
  [ ! -f "$daily_mark" ] || last=$(cat "$daily_mark")
  [ "$last" != "$today" ] || return 0
  [[ "$(date +%H:%M)" > "$offsite_time" || "$(date +%H:%M)" = "$offsite_time" ]] || return 0
  echo "$today" > "$daily_mark"
  [ -n "$recipient" ] || return 0
  destinations_enabled || return 0
  sql <<<"INSERT INTO backup_operations (kind) VALUES ('offsite_copy')" >/dev/null && say "queued the daily off-host copy"
}

# --- Main loop -------------------------------------------------------------------
stopping=''
trap 'stopping=1' TERM INT
exec 8>> "$lock_file"

recover() {
  # An operation that was running when the runner stopped did not finish.
  local n
  n=$(sql <<'SQL'
WITH f AS (
  UPDATE backup_operations SET status = 'failed', step = 'done', finished_at = now(), updated_at = now(), secret_sealed = NULL,
      error = 'the backup runner stopped while the operation ran; check the host before trying again'
  WHERE status = 'running' RETURNING 1)
SELECT count(*) FROM f;
SQL
  ) || return 1
  [ "$n" = 0 ] || say "marked $n interrupted operations as failed"
}

# What a previous run left in the tmpfs (secrets included) goes first.
for d in "$run_dir"/op-*; do
  [ ! -d "$d" ] || rm -rf -- "$d"
done

recovered=''
last_inventory=0
while [ -z "$stopping" ]; do
  if ! pgsvc=$(pg_target 2>/dev/null) || ! have_tables 2>/dev/null; then
    say "the database is not reachable (or not migrated to 00043); retrying"
    [ "$mode" = loop ] || exit 1
    sleep 15
    continue
  fi
  now=$(date +%s)
  if ((now - last_inventory >= 60)) || [ "$mode" = once ]; then
    heartbeat "$(inventory)" || say "heartbeat failed"
    last_inventory=$now
  else
    heartbeat '' || say "heartbeat failed"
  fi
  if [ -z "$recovered" ]; then recover && recovered=1; fi
  apply_settings || say "the backup settings could not be applied"
  if claim; then
    run_op
    heartbeat "$(inventory)" || true
    last_inventory=$(date +%s)
  else
    daily_tick || true
    wal_tick || true
  fi
  [ "$mode" = loop ] || break
  # A new release is picked up by a restart (Restart=always).
  if [ "$(cd -P "$started_through" 2>/dev/null && pwd)" != "$PWD" ]; then
    say "$started_through is a new release; restarting there"
    break
  fi
  sleep "$poll" &
  wait $! || true
done
