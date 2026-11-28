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
#      then PostgreSQL;
#   3. move the current data directory aside (pre_pitr_<ts>, kept for
#      inspection; remove it by hand) and rebuild it from the chain
#      (pg_combinebackup);
#   4. start PostgreSQL in archive recovery: it replays the archived WAL up
#      to the target (or to the end of the archive with --latest) and
#      promotes to a new timeline;
#   5. run migrate, start the stack and verify the audit chain.
#
# Afterwards: take a new full backup (the new timeline needs one), reconcile
# every node, and re-apply revocations made after the target time.
# Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES.
set -euo pipefail

cd "$(dirname "$0")/.."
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
psql_owner() { dc exec -T postgres sh -c 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At "$@"' -- "$@"; }
start=$(date +%s)

dc up -d --wait postgres >/dev/null
# The target as epoch seconds, parsed by PostgreSQL itself (the same
# parser recovery_target_time uses), so a malformed value fails here.
if [ -n "$target" ]; then
  target_epoch=$(psql_owner -c "SELECT floor(extract(epoch FROM '$(printf '%s' "$target" | sed "s/'/''/g")'::timestamptz))::bigint")
  [ "$target_epoch" -le "$(date +%s)" ] || { echo "pitr-restore: the target is in the future" >&2; exit 1; }
else
  target_epoch=$(date +%s)
fi

# Complete backups: a directory with its .json; "<id> <kind> <parent> <finished epoch>".
backups=$(dc exec -T -u postgres postgres sh -c '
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

dbname=$(dc exec -T postgres sh -c 'printf %s "$POSTGRES_DB"')
if [ -z "$yes" ]; then
  read -r -p "Stop the services and replace the whole PostgreSQL cluster? Type the database name ($dbname) to continue: " answer
  [ "$answer" = "$dbname" ] || { echo "pitr-restore: aborted"; exit 1; }
fi

ts=$(date -u +%Y%m%dt%H%M%Sz)
aside=/var/lib/postgresql/19/pre_pitr_$ts
swapped=
on_exit() {
  status=$?
  [ "$status" -eq 0 ] && return
  if [ -z "$swapped" ]; then
    echo "pitr-restore: failed before the data directory was replaced; nothing changed. Starting the stack again." >&2
    dc up -d >/dev/null 2>&1 || echo "pitr-restore: could not start the stack; run: docker compose up -d" >&2
  else
    echo "pitr-restore: failed after the data directory was replaced. The previous one is $aside." >&2
    echo "  To go back: docker compose stop postgres, then in a helper container (as root):" >&2
    echo "    mv /var/lib/postgresql/19/docker /var/lib/postgresql/19/failed_pitr_$ts && mv $aside /var/lib/postgresql/19/docker" >&2
    echo "  then: docker compose up -d" >&2
  fi
}
trap on_exit EXIT

echo "pitr-restore: stopping api, worker, nodegw, nginx, then postgres"
dc stop api worker nodegw nginx
dc stop postgres

# A one-off container with the postgres service's volumes; root, so it may
# rename the data directory (its parent belongs to root in the image).
recovery_conf="restore_command = '/etc/routevpn/postgres/restore-wal.sh %f %p'
recovery_target_timeline = 'latest'"
if [ -n "$target" ]; then
  recovery_conf="$recovery_conf
recovery_target_time = '$(printf '%s' "$target" | sed "s/'/''/g")'
recovery_target_action = 'promote'"
fi
# shellcheck disable=SC2086 # the chain is a list of backup ids
dc run --rm --no-deps -T --entrypoint sh -e RECOVERY_CONF="$recovery_conf" postgres -c '
  set -eu
  aside=$1; shift
  data=$PGDATA
  mv "$data" "$aside"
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
' -- "$aside" $chain
swapped=1
echo "pitr-restore: data directory rebuilt; the previous one is $aside"

echo "pitr-restore: replaying WAL"
dc up -d postgres >/dev/null
for _ in $(seq 1 600); do
  state=$(psql_owner -c "SELECT pg_is_in_recovery()" 2>/dev/null || true)
  [ "$state" = "f" ] && break
  # A failed recovery exits; restart: unless-stopped then retries it in a loop.
  pgstate=$(dc ps -a --format '{{.State}}' postgres 2>/dev/null || true)
  if [ "$pgstate" = exited ] || [ "$pgstate" = restarting ]; then
    dc stop postgres >/dev/null 2>&1 || true
    dc logs --tail 20 postgres >&2
    echo "pitr-restore: PostgreSQL stopped during recovery (for example: the target is after the end of the archive)" >&2
    exit 1
  fi
  sleep 1
done
[ "$state" = "f" ] || { echo "pitr-restore: recovery did not finish within 10 minutes" >&2; exit 1; }
# The recovery settings are only for this recovery.
psql_owner -c "ALTER SYSTEM RESET restore_command" -c "ALTER SYSTEM RESET recovery_target_timeline" \
  -c "ALTER SYSTEM RESET recovery_target_time" -c "ALTER SYSTEM RESET recovery_target_action" -c "SELECT pg_reload_conf()" >/dev/null
timeline=$(psql_owner -c "SELECT timeline_id FROM pg_control_checkpoint()")
reached=$(psql_owner -c "SELECT max(occurred_at) FROM audit_logs")
echo "pitr-restore: recovered to timeline $timeline; newest audit record $reached"

dc run --rm migrate >/dev/null
dc up -d --wait
dc run --rm -T admin audit-verify
echo "pitr-restore: done in $(( $(date +%s) - start ))s. Next: take a full backup (scripts/pitr-backup.sh full), reconcile every node and re-apply revocations made after the target time."
