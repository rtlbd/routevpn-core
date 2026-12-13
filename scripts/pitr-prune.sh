#!/usr/bin/env bash
# Retention for point-in-time recovery
# (docs/operations/backup-restore.md#point-in-time-recovery).
#
#   scripts/pitr-prune.sh [--keep-full N]      (default 2)
#
# Keeps the newest N full backups and the incremental backups taken after
# the oldest of them; removes older backups, then the archived WAL that only
# those backups needed (pg_archivecleanup, up to the start of the oldest
# kept backup), with their backup history files. Timeline history files are
# always kept. Recovery is then possible to any point after the oldest kept
# full backup finished.
#
# Environment: COMPOSE_PROJECT_NAME, COMPOSE_FILES, POSTGRES_SERVICE (default:
# the current primary; see scripts/lib/postgres.sh).
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
keep=2
while [ $# -gt 0 ]; do
  case $1 in
    --keep-full) keep=${2:?--keep-full needs a number}; shift 2 ;;
    *) echo "usage: scripts/pitr-prune.sh [--keep-full N]" >&2; exit 2 ;;
  esac
done
case $keep in '' | *[!0-9]*) echo "pitr-prune: --keep-full must be a number" >&2; exit 2 ;; esac
[ "$keep" -ge 1 ] || { echo "pitr-prune: keep at least one full backup" >&2; exit 2; }
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/postgres.sh
. scripts/lib/postgres.sh
# Any running node: the archive volume is shared.
pgsvc=$(pg_target)

dc exec -T -u postgres "$pgsvc" sh -c '
  set -eu
  keep=$1
  cd /archive/base
  # Complete backups only (directory and .json), oldest first.
  complete=$(for j in *.json; do b=${j%.json}; [ -d "$b" ] && echo "$b"; done | grep -E "^[0-9]{8}T[0-9]{6}Z-(full|incremental)$" | sort || true)
  fulls=$(printf "%s\n" "$complete" | grep -e "-full$" || true)
  n=$(printf "%s\n" "$fulls" | grep -c . || true)
  if [ "$n" -le "$keep" ]; then
    echo "pitr-prune: $n full backups, keeping all"
    exit 0
  fi
  oldest_kept=$(printf "%s\n" "$fulls" | tail -n "$keep" | head -n 1)
  for b in $complete; do
    # Ids are UTC timestamps: everything before the oldest kept full backup
    # belongs to older chains.
    if [ "$b" \< "$oldest_kept" ]; then
      rm -rf -- "/archive/base/$b" "/archive/base/$b.json"
      echo "pitr-prune: removed backup $b"
    fi
  done
  # Abandoned partial backups (an interrupted run) older than a day.
  find /archive/base -maxdepth 1 -name "*.partial" -mtime +0 -exec rm -rf -- {} + -exec echo "pitr-prune: removed {}" \;
  wal=$(sed -n "s/^START WAL LOCATION: .*(file \([0-9A-F]\{24\}\)).*/\1/p" "/archive/base/$oldest_kept/backup_label")
  [ -n "$wal" ] || { echo "pitr-prune: cannot read the start WAL of $oldest_kept" >&2; exit 1; }
  before=$(ls /archive/wal | grep -c . || true)
  pg_archivecleanup -b -x .zst /archive/wal "$wal"
  after=$(ls /archive/wal | grep -c . || true)
  echo "pitr-prune: kept $keep full backups from $oldest_kept; WAL files $before -> $after (from $wal)"
' -- "$keep"
