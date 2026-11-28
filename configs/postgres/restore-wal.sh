#!/bin/sh
# PostgreSQL restore_command for point-in-time recovery and standbys:
#
#   restore_command = '/etc/routevpn/postgres/restore-wal.sh %f %p'
#
# A missing file is not an error: it ends archive recovery (or makes a
# standby switch to streaming), which PostgreSQL detects from exit status 1.
# A file that cannot be decompressed must not look missing, or recovery
# would silently stop before it: it exits with 126, which PostgreSQL treats
# as fatal (any status above 125), and recovery stops with an error.
set -u
name=$1
dst=$2
dir=${ROUTEVPN_WAL_ARCHIVE_DIR:-/archive/wal}
src="$dir/$name.zst"
[ -f "$src" ] || exit 1
if ! zstd -q -dc "$src" > "$dst.part"; then
  rm -f "$dst.part"
  echo "restore-wal: $src is corrupt or unreadable; recovery stops here" >&2
  exit 126
fi
mv "$dst.part" "$dst" || exit 126
