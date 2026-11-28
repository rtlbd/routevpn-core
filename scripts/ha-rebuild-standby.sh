#!/usr/bin/env bash
# Rebuilds a PostgreSQL node of the HA overlay as the standby of the current
# primary (compose.ha.yaml; docs/operations/high-availability.md).
#
#   COMPOSE_FILES="-f compose.yaml -f compose.ha.yaml" scripts/ha-rebuild-standby.sh <service> [--yes]
#
# Used after scripts/ha-failover.sh (for the old primary), after a
# point-in-time restore, or when a standby can no longer follow. The node's
# data directory is moved aside (pre_rebuild_<ts>; only the newest is kept)
# and replaced with a base backup of the primary; the node then streams
# from it. A former primary may hold transactions the new primary never
# received: they stay in pre_rebuild_<ts> until the next rebuild.
set -euo pipefail

cd "$(dirname "$0")/.."
svc='' yes=''
for a in "$@"; do
  case $a in
    --yes) yes=1 ;;
    -*) echo "usage: scripts/ha-rebuild-standby.sh <service> [--yes]" >&2; exit 2 ;;
    *) svc=$a ;;
  esac
done
[ -n "$svc" ] || { echo "usage: scripts/ha-rebuild-standby.sh <service> [--yes]" >&2; exit 2; }
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
log() { echo "ha-rebuild-standby: $*"; }

mapfile -t nodes < <(pg_services)
[ "${#nodes[@]}" -eq 2 ] || { echo "ha-rebuild-standby: needs the HA overlay (COMPOSE_FILES=\"-f compose.yaml -f compose.ha.yaml\")" >&2; exit 2; }
printf '%s\n' "${nodes[@]}" | grep -qx -- "$svc" || { echo "ha-rebuild-standby: $svc is not one of: ${nodes[*]}" >&2; exit 2; }
primary=$(pg_primary)
[ "$primary" != "$svc" ] || { echo "ha-rebuild-standby: $svc is the primary; refusing to replace it" >&2; exit 1; }

if [ -z "$yes" ]; then
  read -r -p "Replace the data of $svc with a copy of $primary? Type the service name ($svc): " answer
  [ "$answer" = "$svc" ] || { log "aborted"; exit 1; }
fi

start=$(date +%s)
ts=$(date -u +%Y%m%dt%H%M%Sz)
log "stopping $svc"
dc --progress quiet stop "$svc"
log "moving its data aside (pre_rebuild_$ts) and cloning $primary"
dc --progress quiet run --rm --no-deps -T --entrypoint sh -e HA_CLONE_FROM="$primary" "$svc" -c '
  set -eu
  ts=$1
  parent=$(dirname "$PGDATA")
  if [ -e "$PGDATA" ]; then
    for old in "$parent"/pre_rebuild_*; do [ -e "$old" ] && rm -rf "$old"; done
    mv "$PGDATA" "$parent/pre_rebuild_$ts"
  fi
  exec sh /etc/routevpn/postgres/ha-entrypoint.sh clone
' -- "$ts"
dc --progress quiet up -d --no-deps "$svc"
for _ in $(seq 1 120); do
  status=$(dc exec -T "$svc" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT status FROM pg_stat_wal_receiver"' 2>/dev/null || true)
  [ "$status" = streaming ] && break
  sleep 1
done
[ "$status" = streaming ] || { echo "ha-rebuild-standby: $svc is not streaming from $primary after 2 minutes; see: docker compose logs $svc" >&2; exit 1; }
log "$svc streams from $primary (done in $(( $(date +%s) - start )) s)"
