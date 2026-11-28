# shellcheck shell=bash
# Helpers for the scripts that operate on the compose PostgreSQL: the
# backup, restore and HA scripts. Sourced; the caller defines dc().
#
# Without the HA overlay there is one node, "postgres". With compose.ha.yaml
# there are two, "postgres" and "postgres-standby", and either may be the
# primary.

# pg_services prints the PostgreSQL services of the compose project.
pg_services() {
  local all
  all=$(dc config --services) || return 1
  grep -xE 'postgres|postgres-standby' <<<"$all" | sort
}

# pg_role SERVICE prints primary, standby or down.
pg_role() {
  local r
  if [ -z "$(dc ps -q --status running "$1" 2>/dev/null)" ]; then
    echo down
    return
  fi
  r=$(dc exec -T "$1" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT pg_is_in_recovery()"' 2>/dev/null) || r=
  case $r in
    f) echo primary ;;
    t) echo standby ;;
    *) echo down ;;
  esac
}

# pg_primary prints the service that is the read-write primary. It fails
# unless exactly one is: none running, or two (split brain).
pg_primary() {
  local s found=()
  for s in $(pg_services); do
    [ "$(pg_role "$s")" = primary ] && found+=("$s")
  done
  case ${#found[@]} in
    1) echo "${found[0]}" ;;
    0) echo "no PostgreSQL primary is running" >&2; return 1 ;;
    *) echo "more than one PostgreSQL primary (${found[*]}): split brain; stop one and see docs/operations/high-availability.md" >&2; return 1 ;;
  esac
}

# pg_target prints the service a backup should read: POSTGRES_SERVICE when
# set, otherwise the current primary.
pg_target() {
  if [ -n "${POSTGRES_SERVICE:-}" ]; then
    grep -qx -- "$POSTGRES_SERVICE" <<<"$(pg_services)" || { echo "POSTGRES_SERVICE=$POSTGRES_SERVICE is not a PostgreSQL service" >&2; return 1; }
    echo "$POSTGRES_SERVICE"
    return
  fi
  pg_primary
}

# pg_fence SERVICE stops the node and marks its cluster as a standby
# (standby.signal), so that it can never start again as a second read-write
# primary, even after "docker compose up". It also leaves routevpn.fenced:
# the node's data may be behind or diverged, so ha-failover.sh refuses to
# promote it until it is rebuilt (a rebuild starts from a fresh copy).
# Harmless on a standby.
pg_fence() {
  dc --progress quiet stop "$1"
  dc --progress quiet run --rm --no-deps -T --entrypoint sh "$1" -c '
    d=${PGDATA:?}
    if [ -s "$d/PG_VERSION" ]; then
      touch "$d/standby.signal"
      date -u +%Y-%m-%dT%H:%M:%SZ > "$d/routevpn.fenced"
      chown postgres:postgres "$d/standby.signal" "$d/routevpn.fenced"
    fi' >/dev/null
}

# pg_unfence SERVICE removes the mark pg_fence left, for a node fenced
# moments ago whose data did not change after all (standby.signal stays).
pg_unfence() {
  dc --progress quiet run --rm --no-deps -T --entrypoint sh "$1" -c 'rm -f "$PGDATA/routevpn.fenced"' >/dev/null
}

# pg_fenced SERVICE prints when the running node was fenced, or fails if it
# was not.
pg_fenced() {
  dc exec -T "$1" sh -c 'cat "$PGDATA/routevpn.fenced"' 2>/dev/null
}
