#!/bin/sh
# PostgreSQL restore_command for point-in-time recovery and standbys:
#
#   restore_command = '/etc/routevpn/postgres/restore-wal.sh %f %p'
#
# A missing file is not an error: it ends archive recovery (or makes a
# standby switch to streaming), which PostgreSQL detects from the non-zero
# exit status. A corrupt file is reported and also returns non-zero.
set -eu
name=$1
dst=$2
dir=${ROUTEVPN_WAL_ARCHIVE_DIR:-/archive/wal}
src="$dir/$name.zst"
[ -f "$src" ] || exit 1
zstd -q -dc "$src" > "$dst.part"
mv "$dst.part" "$dst"
