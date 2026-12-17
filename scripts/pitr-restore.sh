#!/usr/bin/env bash
# Point-in-time recovery of the compose PostgreSQL
# (docs/operations/backup-restore.md#point-in-time-recovery).
#
#   scripts/pitr-restore.sh --target-time '2026-11-28 03:45:00+00' [--yes]
#   scripts/pitr-restore.sh --latest [--yes]
#
# Steps:
#   1. choose the newest backup chain (a full backup and the incrementals
#      after it) that finished before the target; refuse a target before
#      every backup;
#   2. stop the services that use the database (api, worker, nodegw, nginx),
#      archive the newest WAL when PostgreSQL still runs, then stop it;
#   3. move the current data directory aside (pre_pitr_<ts>, kept for
#      inspection; remove it by hand) and rebuild it from the chain
#      (pg_combinebackup);
#   4. start PostgreSQL in archive recovery: it replays the archived WAL up
#      to the target (or to the end of the archive with --latest) and
#      promotes to a new timeline;
#   5. run migrate, start the stack and verify the audit chain.
#
# With the HA overlay (compose.ha.yaml) the restore goes into the current
# primary (or POSTGRES_SERVICE); the other node is fenced before the data
# directory is replaced and rebuilt as the new standby once recovery ends
# (scripts/ha-rebuild-standby.sh): it holds the abandoned timeline.
#
# Afterwards: take a new full backup (the new timeline needs one), reconcile
# every node, and re-apply revocations made after the target time.
# Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES, POSTGRES_SERVICE,
# RESTORE_KEEP_EDGE=1 (keep nginx running; the backup runner sets it).
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
target='' latest='' yes=''
while [ $# -gt 0 ]; do
  case $1 in
    --target-time) target=${2:?--target-time needs a value}; shift 2 ;;
    --latest) latest=1; shift ;;
    --yes) yes=1; shift ;;
    *) echo "usage: scripts/pitr-restore.sh --target-time '<timestamp with zone>' | --latest [--yes]" >&2; exit 2 ;;
  esac
done
if [ -z "$target" ] && [ -z "$latest" ]; then
  echo "pitr-restore: give --target-time or --latest" >&2
  exit 2
fi
if [ -n "$target" ] && [ -n "$latest" ]; then
  echo "pitr-restore: --target-time and --latest exclude each other" >&2
  exit 2
fi
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# The node to restore: POSTGRES_SERVICE, else the running primary, else
# "postgres" (nothing runs, for example after the loss of the host). Never a
# node while another one is the primary.
mapfile -t pgnodes < <(pg_services)
primaries=()
for n in "${pgnodes[@]}"; do
  if [ "$(pg_role "$n")" = primary ]; then primaries+=("$n"); fi
done
[ "${#primaries[@]}" -le 1 ] || { echo "pitr-restore: more than one primary (${primaries[*]}); fence one first" >&2; exit 1; }
if [ -n "${POSTGRES_SERVICE:-}" ]; then
  pgsvc=$(pg_target)
elif [ "${#primaries[@]}" -eq 1 ]; then
  pgsvc=${primaries[0]}
else
  pgsvc=postgres
fi
if [ "${#primaries[@]}" -eq 1 ] && [ "${primaries[0]}" != "$pgsvc" ]; then
  echo "pitr-restore: ${primaries[0]} is the primary; restore into it, not into $pgsvc" >&2
  exit 1
fi
others=()
for n in "${pgnodes[@]}"; do
  if [ "$n" != "$pgsvc" ]; then others+=("$n"); fi
done
psql_owner() { dc exec -T "$pgsvc" sh -c 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At "$@"' -- "$@"; }
start=$(date +%s)

dc up -d --wait "$pgsvc" >/dev/null
# The target as epoch seconds, parsed by PostgreSQL itself (the same
# parser recovery_target_time uses), so a malformed value fails here.
if [ -n "$target" ]; then
  target_epoch=$(psql_owner -c "SELECT floor(extract(epoch FROM '$(printf '%s' "$target" | sed "s/'/''/g")'::timestamptz))::bigint")
  [ "$target_epoch" -le "$(date +%s)" ] || { echo "pitr-restore: the target is in the future" >&2; exit 1; }
else
  target_epoch=$(date +%s)
fi

# Complete backups: a directory with its .json; "<id> <kind> <parent> <finished epoch>".
backups=$(dc exec -T -u postgres "$pgsvc" sh -c '
  for j in /archive/base/*.json; do
    [ -f "$j" ] || continue
    b=${j%.json}; [ -d "$b" ] || continue
    id=$(basename "$b")
    kind=$(sed -n "s/.*\"kind\": \"\([a-z]*\)\".*/\1/p" "$j")
    parent=$(sed -n "s/.*\"parent\": \"\([^\"]*\)\".*/\1/p" "$j")
    fin=$(sed -n "s/.*\"finished_at\": \"\([^\"]*\)\".*/\1/p" "$j")
    echo "$id $kind ${parent:--} $(date -u -d "$(echo "$fin" | sed "s/T/ /; s/Z//")" +%s)"
  done' | sort)
[ -n "$backups" ] || { echo "pitr-restore: no complete backups in /archive/base" >&2; exit 1; }
# The newest backup that finished before the target: recovery must replay
# past a backup's end to reach a consistent state. finished_at is taken
# after pg_basebackup returned, in whole seconds; 2 s covers the rounding.
base=$(awk -v t="$target_epoch" '$4 + 2 <= t { b = $1 } END { print b }' <<<"$backups")
[ -n "$base" ] || { echo "pitr-restore: no backup finished before the target; the earliest is $(head -n1 <<<"$backups" | cut -d' ' -f1)" >&2; exit 1; }
chain=$base
cur=$base
while :; do
  parent=$(awk -v id="$cur" '$1 == id { print $3 }' <<<"$backups")
  [ "$parent" = "-" ] && break
  [ -n "$parent" ] || { echo "pitr-restore: the chain of $base is broken at $cur" >&2; exit 1; }
  grep -q "^$parent " <<<"$backups" || { echo "pitr-restore: parent $parent of $cur is missing" >&2; exit 1; }
  chain="$parent $chain"
  cur=$parent
done
echo "pitr-restore: chain: $chain"
echo "pitr-restore: target: ${target:-end of the WAL archive}"

dbname=$(dc exec -T "$pgsvc" sh -c 'printf %s "$POSTGRES_DB"')
if [ -z "$yes" ]; then
  read -r -p "Stop the services and replace the whole PostgreSQL cluster? Type the database name ($dbname) to continue: " answer
  [ "$answer" = "$dbname" ] || { echo "pitr-restore: aborted"; exit 1; }
fi

ts=$(date -u +%Y%m%dt%H%M%Sz)
aside=/var/lib/postgresql/19/pre_pitr_$ts
swapping='' swapped='' recovered=''
fenced=()
on_exit() {
  status=$?
  [ "$status" -eq 0 ] && return
  if [ -n "$recovered" ]; then
    echo "pitr-restore: the database was recovered, but a later step failed (see above); fix it and run the rest by hand" >&2
  elif [ -z "$swapped" ]; then
    # The swap step puts the previous data directory back when rebuilding
    # fails; check that it did before saying nothing changed.
    if [ -n "$swapping" ] && ! dc run --rm --no-deps -T --entrypoint sh "$pgsvc" -c \
      '[ -s "$PGDATA/PG_VERSION" ] && [ ! -e "$PGDATA/recovery.signal" ] && [ ! -e "$1" ]' -- "$aside" >/dev/null 2>&1; then
      echo "pitr-restore: rebuilding the data directory failed and the previous one may not be in place: check $aside" >&2
      echo "  and the data directory before starting anything. The stack was left stopped." >&2
      return
    fi
    echo "pitr-restore: failed before the data directory was replaced; nothing changed. Starting the stack again." >&2
    for n in "${fenced[@]}"; do pg_unfence "$n" || true; done
    dc up -d >/dev/null 2>&1 || echo "pitr-restore: could not start the stack; run: docker compose up -d" >&2
  else
    echo "pitr-restore: failed after the data directory was replaced. The previous one is $aside." >&2
    echo "  To go back: docker compose stop $pgsvc, then in a helper container (as root):" >&2
    echo "    mv /var/lib/postgresql/19/docker /var/lib/postgresql/19/failed_pitr_$ts && mv $aside /var/lib/postgresql/19/docker" >&2
    echo "  then: docker compose up -d" >&2
  fi
}
trap on_exit EXIT

# With RESTORE_KEEP_EDGE=1 (the backup runner, ADR-0042) nginx keeps
# running and answers 503 for the API until the stack is back.
stopped=(api worker nodegw)
[ "${RESTORE_KEEP_EDGE:-}" = 1 ] || stopped+=(nginx)
echo "pitr-restore: stopping ${stopped[*]}, then $pgsvc"
dc stop "${stopped[@]}"
# With the old cluster still running, archive its newest WAL first, so that
# the restore can reach everything written until the services stopped
# (otherwise up to archive_timeout of WAL is only in the old data directory).
if [ "$(pg_role "$pgsvc")" = primary ]; then
  last=$(psql_owner -c "SELECT pg_walfile_name(pg_switch_wal())")
  archived=''
  for _ in $(seq 1 60); do
    if [ "$(psql_owner -c "SELECT coalesce(last_archived_wal >= '$last', false) FROM pg_stat_archiver")" = t ]; then archived=1; break; fi
    sleep 1
  done
  if [ -n "$archived" ]; then
    echo "pitr-restore: WAL archived up to $last"
  else
    echo "pitr-restore: WARNING: $last was not archived within 60 s (is archiving failing?); the restore may miss the newest changes" >&2
  fi
fi
dc stop "$pgsvc"

# A one-off container with the postgres service's volumes; root, so it may
# rename the data directory (its parent belongs to root in the image).
recovery_conf="restore_command = '/etc/routevpn/postgres/restore-wal.sh %f %p'
recovery_target_timeline = 'latest'"
if [ -n "$target" ]; then
  recovery_conf="$recovery_conf
recovery_target_time = '$(printf '%s' "$target" | sed "s/'/''/g")'
recovery_target_action = 'promote'"
fi
for n in "${others[@]}"; do
  echo "pitr-restore: fencing $n; it is rebuilt as the standby afterwards"
  pg_fence "$n"
  fenced+=("$n")
done
swapping=1
# shellcheck disable=SC2086 # the chain is a list of backup ids
dc run --rm --no-deps -T --entrypoint sh -e RECOVERY_CONF="$recovery_conf" "$pgsvc" -c '
  set -eu
  aside=$1; shift
  data=$PGDATA
  mv "$data" "$aside"
  # On any failure from here on, put the previous data directory back.
  trap '\''rc=$?; if [ "$rc" -ne 0 ]; then rm -rf "$data" && mv "$aside" "$data" &&
    echo "pitr-restore: rebuilding failed; the previous data directory is back in place" >&2; fi'\'' EXIT
  install -d -o postgres -g postgres -m 700 "$data"
  set -- $(for id in "$@"; do printf "/archive/base/%s " "$id"; done)
  if [ $# -eq 1 ]; then
    gosu postgres cp -a "$1/." "$data/"
  else
    gosu postgres pg_combinebackup -o "$data" "$@"
  fi
  # Settings from the backup that must not survive into recovery.
  gosu postgres rm -f "$data/backup_manifest" "$data/postmaster.pid"
  printf "%s\n" "$RECOVERY_CONF" | gosu postgres tee -a "$data/postgresql.auto.conf" >/dev/null
  gosu postgres touch "$data/recovery.signal"
  trap - EXIT
' -- "$aside" $chain
swapped=1
echo "pitr-restore: data directory rebuilt; the previous one is $aside"

echo "pitr-restore: replaying WAL"
dc up -d --no-deps "$pgsvc" >/dev/null
for _ in $(seq 1 600); do
  state=$(psql_owner -c "SELECT pg_is_in_recovery()" 2>/dev/null || true)
  [ "$state" = "f" ] && break
  # A failed recovery exits; restart: unless-stopped then retries it in a loop.
  pgstate=$(dc ps -a --format '{{.State}}' "$pgsvc" 2>/dev/null || true)
  if [ "$pgstate" = exited ] || [ "$pgstate" = restarting ]; then
    dc stop "$pgsvc" >/dev/null 2>&1 || true
    dc logs --tail 20 "$pgsvc" >&2
    echo "pitr-restore: PostgreSQL stopped during recovery (for example: the target is after the end of the archive)" >&2
    exit 1
  fi
  sleep 1
done
[ "$state" = "f" ] || { echo "pitr-restore: recovery did not finish within 10 minutes" >&2; exit 1; }
# The recovery settings are only for this recovery.
psql_owner -c "ALTER SYSTEM RESET restore_command" -c "ALTER SYSTEM RESET recovery_target_timeline" \
  -c "ALTER SYSTEM RESET recovery_target_time" -c "ALTER SYSTEM RESET recovery_target_action" -c "SELECT pg_reload_conf()" >/dev/null
# The timeline of the WAL being written (pg_control_checkpoint() can still
# show the previous one until the end-of-recovery checkpoint completes).
timeline=$(psql_owner -c "SELECT ('x' || substr(pg_walfile_name(pg_current_wal_lsn()), 1, 8))::bit(32)::int")
reached=$(psql_owner -c "SELECT max(occurred_at) FROM audit_logs")
echo "pitr-restore: recovered to timeline $timeline; newest audit record $reached"

recovered=1
# Backups that finished after the target belong to the abandoned timeline:
# a later restore must not pick them. They are moved aside, not deleted.
if [ -n "$target" ]; then
  mapfile -t superseded < <(awk -v t="$target_epoch" '$4 > t { print $1 }' <<<"$backups")
  if [ "${#superseded[@]}" -gt 0 ]; then
    dc exec -T -u postgres "$pgsvc" sh -c 'd=/archive/base/superseded-$1; shift; mkdir -p "$d"
      for id; do mv "/archive/base/$id" "/archive/base/$id.json" "$d/"; done' -- "$ts" "${superseded[@]}"
    echo "pitr-restore: moved ${#superseded[@]} backup(s) of the abandoned timeline to /archive/base/superseded-$ts"
  fi
fi
# A fenced node holds the abandoned timeline and cannot follow the restored
# one (it stops at start); rebuild it before anything that depends on it.
for n in "${others[@]}"; do
  scripts/ha-rebuild-standby.sh "$n" --yes
done
dc run --rm migrate >/dev/null
dc up -d --wait
dc run --rm -T admin audit-verify
echo "pitr-restore: done in $(( $(date +%s) - start ))s. Next: take a full backup (scripts/pitr-backup.sh full), reconcile every node and re-apply revocations made after the target time."
