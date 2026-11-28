#!/bin/sh
# PostgreSQL archive_command (docs/operations/backup-restore.md#point-in-time-recovery):
#
#   archive_command = '/etc/routevpn/postgres/archive-wal.sh %p %f'
#
# Compresses one WAL segment (or history/backup file) into the archive with
# zstd, atomically: a temporary file is written, verified and fsynced, then
# renamed. An existing archive file is never overwritten; archiving the same
# content again succeeds (PostgreSQL retries after a crash, and a promoted
# standby may offer segments the old primary already archived), different
# content fails so the problem is visible in pg_stat_archiver.
set -eu
src=$1
name=$2
dir=${ROUTEVPN_WAL_ARCHIVE_DIR:-/archive/wal}
case $name in
  */* | .* | "") echo "archive-wal: refusing file name '$name'" >&2; exit 1 ;;
esac
dst="$dir/$name.zst"
if [ -e "$dst" ]; then
  if zstd -q -dc "$dst" | cmp -s - "$src"; then
    exit 0
  fi
  echo "archive-wal: $dst already exists with different content" >&2
  exit 1
fi
tmp="$dir/.$name.$$.tmp"
trap 'rm -f "$tmp"' EXIT
zstd -q -3 -c "$src" > "$tmp"
zstd -q -t "$tmp"
sync "$tmp"
mv "$tmp" "$dst"
sync "$dir"
