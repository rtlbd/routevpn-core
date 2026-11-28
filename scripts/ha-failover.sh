#!/usr/bin/env bash
# Promotes the PostgreSQL standby of the HA overlay to primary
# (compose.ha.yaml; docs/operations/high-availability.md#postgresql-failover).
#
#   COMPOSE_FILES="-f compose.yaml -f compose.ha.yaml" scripts/ha-failover.sh [--yes] [--force]
#
# Steps:
#   1. find the standby (the running node in recovery) and show how far it
#      has replayed;
#   2. fence the other node: stop it and leave standby.signal in its data
#      directory, so it cannot come back as a second primary;
#   3. promote the standby (pg_promote) and wait until it accepts writes.
#
# The services connect to both nodes with target_session_attrs=read-write
# and move to the new primary by themselves. Replication is asynchronous:
# transactions the standby had not received when the primary failed are
# lost (they stay in the old node's data directory). With the old primary
# still running this is a switchover: stopping it first sends the standby
# all of its WAL, so nothing is lost.
#
# Afterwards: scripts/ha-rebuild-standby.sh <old primary> makes it the new
# standby.
#
# A node fenced by an earlier failover and never rebuilt is refused: its
# data stopped at that failover. --force promotes it anyway (only when its
# data is known to be the newest that exists).
set -euo pipefail

cd "$(dirname "$0")/.."
yes='' force=''
for a in "$@"; do
  case $a in
    --yes) yes=1 ;;
    --force) force=1 ;;
    *) echo "usage: scripts/ha-failover.sh [--yes] [--force]" >&2; exit 2 ;;
  esac
done
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
log() { echo "ha-failover: $*"; }

mapfile -t nodes < <(pg_services)
[ "${#nodes[@]}" -eq 2 ] || { echo "ha-failover: needs the HA overlay (COMPOSE_FILES=\"-f compose.yaml -f compose.ha.yaml\")" >&2; exit 2; }
target='' old=''
for n in "${nodes[@]}"; do
  role=$(pg_role "$n")
  log "$n: $role"
  if [ "$role" = standby ]; then
    [ -z "$target" ] || { echo "ha-failover: both nodes are standbys; promote one by hand" >&2; exit 1; }
    target=$n
  fi
done
[ -n "$target" ] || { echo "ha-failover: no running standby to promote" >&2; exit 1; }
for n in "${nodes[@]}"; do [ "$n" = "$target" ] || old=$n; done
if fenced=$(pg_fenced "$target"); then
  if [ -z "$force" ]; then
    echo "ha-failover: $target was fenced at $fenced and not rebuilt since: its data ends there, so promoting it would lose" \
      "everything written after. Bring back the node holding the newest data, or pass --force if $target holds it." >&2
    exit 1
  fi
  log "WARNING: promoting $target, fenced at $fenced (--force)"
fi

dc exec -T "$target" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -F " " -c "
  SELECT '\''replayed up to '\'' || coalesce(pg_last_wal_replay_lsn()::text, '\''-'\'') ||
         '\'', last transaction replayed at '\'' || coalesce(pg_last_xact_replay_timestamp()::text, '\''-'\'') ||
         '\'', receiver '\'' || coalesce((SELECT status FROM pg_stat_wal_receiver), '\''not streaming'\'')"' |
  sed "s/^/ha-failover: $target: /"

if [ -z "$yes" ]; then
  read -r -p "Fence $old and promote $target? Type the name of the node to promote ($target): " answer
  [ "$answer" = "$target" ] || { log "aborted"; exit 1; }
fi

start=$(date +%s.%N)
log "fencing $old (stop, standby.signal)"
pg_fence "$old"
log "promoting $target"
# Promotion waits for the WAL summarizer (summarize_wal=on, for incremental
# backups) to reach the end of the WAL. An idle summarizer sleeps for up to
# 30 s; a configuration reload wakes it. So: request the promotion without
# waiting, and reload once a second until the node accepts writes.
pgq() { dc exec -T "$target" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"' -- "$1"; }
[ "$(pgq "SELECT pg_promote(false)")" = t ] || { echo "ha-failover: the promotion request failed" >&2; exit 1; }
promoted=''
for _ in $(seq 1 60); do
  if [ "$(pgq "SELECT pg_is_in_recovery()" 2>/dev/null || true)" = f ]; then promoted=1; break; fi
  pgq "SELECT pg_reload_conf()" >/dev/null 2>&1 || true
  sleep 1
done
[ -n "$promoted" ] || { echo "ha-failover: $target did not finish promoting within 60 s; see: docker compose logs $target" >&2; exit 1; }
[ "$(pg_role "$target")" = primary ] || { echo "ha-failover: $target is not accepting writes" >&2; exit 1; }
# The timeline of the WAL being written (pg_control_checkpoint() still shows
# the last checkpoint's until the end-of-recovery checkpoint completes).
timeline=$(dc exec -T "$target" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT ('\''x'\'' || substr(pg_walfile_name(pg_current_wal_lsn()), 1, 8))::bit(32)::int"')
log "$target is the primary (timeline $timeline) after $(awk -v s="$start" -v e="$(date +%s.%N)" 'BEGIN { printf "%.1f", e - s }') s"
log "next: scripts/ha-rebuild-standby.sh $old  (makes $old the standby of $target)"
