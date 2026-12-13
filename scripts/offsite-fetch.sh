#!/usr/bin/env bash
# Bring the off-host copies (scripts/offsite-copy.sh) back to this host, for
# a restore after the loss of the original one
# (docs/operations/backup-restore.md#off-host-copies).
#
#   scripts/offsite-fetch.sh list
#       the logical dumps and base backups on the remote
#   scripts/offsite-fetch.sh logical routevpn-<UTC> [out-dir]
#       downloads one dump and its metadata (default out-dir
#       /var/backups/routevpn) and checks its SHA-256; then
#       scripts/restore.sh restores it
#   scripts/offsite-fetch.sh pitr
#       decrypts every base backup and WAL file the archive volume does not
#       hold yet into it; then scripts/pitr-restore.sh recovers from it.
#       PostgreSQL need not be running.
#
# The remote is the one scripts/offsite-copy.sh writes (OFFSITE_S3_*, see
# scripts/lib/offsite.sh). "pitr" needs AGE_IDENTITY_FILE, the age identity
# for BACKUP_AGE_RECIPIENT, and room for the encrypted copies under
# OFFSITE_FETCH_DIR (default /var/tmp). COMPOSE_PROJECT_NAME, COMPOSE_FILES
# and POSTGRES_SERVICE (default postgres) select the archive volume.
#
# Integrity, not authenticity: the checksums detect corruption, but whoever
# can write to the bucket can replace an object and its checksum together.
# Use object lock and keep write access away from this host's day-to-day
# credentials.
set -euo pipefail

# -P: the real path, also when started through /opt/routevpn/current, so that
# Compose sees the project directory the deploy used (docs/operations/ci-deploy.md).
cd -P "$(dirname "$0")/.."
export LC_ALL=C
offsite_name=offsite-fetch
umask 077
cmd=${1:-}
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
dc() { docker compose ${COMPOSE_FILES:-} "$@"; }
# shellcheck source=scripts/lib/offsite.sh
. scripts/lib/offsite.sh
usage() { echo "usage: scripts/offsite-fetch.sh list | logical routevpn-<UTC> [out-dir] | pitr" >&2; exit 2; }
case $cmd in list | logical | pitr) ;; *) usage ;; esac
offsite_init

base_re='^[0-9]{8}T[0-9]{6}Z-(full|incremental)$'
wal_re='^[0-9A-F]{8}[0-9A-Fa-z.]*\.zst$'
logical_re='^routevpn-[0-9]{8}T[0-9]{6}Z$'

case $cmd in
list)
  echo "logical dumps (scripts/offsite-fetch.sh logical <name>):"
  rc_ls logical | sed -n 's/\.json$//p' | grep -E "$logical_re" | sed 's/^/  /' || true
  echo "base backups (complete copies):"
  rc_ls pitr/base | sed -n 's/\.json$//p' | grep -E "$base_re" | sed 's/^/  /' || true
  echo "WAL files: $(rc_ls pitr/wal | grep -c '\.age$' || true)"
  ;;

logical)
  name=${2:-}
  [[ $name =~ $logical_re ]] || usage
  out=${3:-/var/backups/routevpn}
  mkdir -p "$out"
  for f in "$name.json" "$name.dump.age"; do
    [ ! -e "$out/$f" ] || offsite_fail "$out/$f already exists"
  done
  # rclone writes into a directory this script did not make (on a host made
  # by scripts/bootstrap-server.sh the default one belongs to the deploy
  # user, mode 0700): root keeps the capability for that
  # (scripts/lib/offsite.sh).
  rc "${offsite_as_root[@]}" -v "$(cd "$out" && pwd):/dst" -- copyto "$offsite_dest/logical/$name.json" "/dst/$name.json"
  file=$(sed -n 's/.*"file": *"\([^"]*\)".*/\1/p' "$out/$name.json")
  [ "$file" = "$name.dump.age" ] || offsite_fail "$name.json names '$file', not $name.dump.age"
  rc "${offsite_as_root[@]}" -v "$(cd "$out" && pwd):/dst" -- copyto "$offsite_dest/logical/$file" "/dst/$file"
  want=$(sed -n 's/.*"sha256": *"\([0-9a-f]\{64\}\)".*/\1/p' "$out/$name.json")
  got=$(sha256sum "$out/$file" | cut -d' ' -f1)
  if [ "$want" != "$got" ]; then
    rm -f "$out/$file" "$out/$name.json"
    offsite_fail "$file does not match its checksum; removed"
  fi
  echo "$offsite_name: $out/$file verified. Restore it with:"
  echo "  AGE_IDENTITY_FILE=<key> scripts/restore.sh $out/$file"
  ;;

pitr)
  [ -n "${AGE_IDENTITY_FILE:-}" ] && [ -r "$AGE_IDENTITY_FILE" ] || offsite_fail "AGE_IDENTITY_FILE must name a readable age identity"
  pgsvc=${POSTGRES_SERVICE:-postgres}
  # A one-off container of the PostgreSQL service with its volumes, as root:
  # it works whether PostgreSQL runs or not, and on a fresh, empty volume.
  archive() {
    local script=$1; shift
    dc run --rm --no-deps -T --entrypoint sh "$pgsvc" -c "
      set -eu
      install -d -o postgres -g postgres -m 700 /archive /archive/wal /archive/base
      $script" -- "$@"
  }
  # shellcheck disable=SC2016 # expanded in the container
  have_base=$(archive 'cd /archive/base && ls -1' | sort)
  # shellcheck disable=SC2016
  have_wal=$(archive 'cd /archive/wal && ls -1' | sort)
  remote_base=$(rc_ls pitr/base | sed -n 's/\.json$//p' | { grep -E "$base_re" || true; } | sort)
  remote_wal=$(rc_ls pitr/wal | sed -n 's/\.age$//p' | { grep -E "$wal_re" || true; } | sort)
  need_base=$(comm -23 <(printf '%s\n' "$remote_base" | sed '/^$/d') <(printf '%s\n' "$have_base" | sed '/^$/d'))
  need_wal=$(comm -23 <(printf '%s\n' "$remote_wal" | sed '/^$/d') <(printf '%s\n' "$have_wal" | sed '/^$/d'))
  [ -n "$remote_base" ] || offsite_fail "no complete base backup on the remote"

  stage=$(mktemp -d "${OFFSITE_FETCH_DIR:-/var/tmp}/routevpn-fetch.XXXXXX")
  trap 'rm -rf "$stage"' EXIT
  mkdir -m 700 "$stage/enc" "$stage/wal"
  # fetch LIST downloads the objects LIST names, relative to pitr/.
  fetch() {
    [ -s "$1" ] || return 0
    rc -v "$stage/enc:/dst" -v "$1:/list:ro" -- \
      copy --no-traverse --files-from-raw /list "$offsite_dest/pitr" /dst
  }
  # The metadata first: it names the archive. That is <id>.tar.age, or
  # <id>.<n>.tar.age when offsite-copy.sh found the archive of an interrupted
  # copy under the names before it; such an archive has no metadata and is
  # never fetched.
  : > "$stage/metas"
  for id in $need_base; do printf 'base/%s.json\n' "$id" >> "$stage/metas"; done
  fetch "$stage/metas"
  # archive_of ID prints the name of the archive of base backup ID.
  archive_of() {
    local a
    [ -s "$stage/enc/base/$1.json" ] || offsite_fail "base $1: its metadata could not be fetched"
    a=$(sed -n 's/.*"archive": *"\([^"]*\)".*/\1/p' "$stage/enc/base/$1.json")
    a=${a:-$1.tar.age} # written before the archive was named in the metadata
    [[ $a =~ ^$1(\.[0-9]+)?\.tar\.age$ ]] || offsite_fail "base $1: its metadata names an unexpected archive '$a'"
    printf '%s\n' "$a"
  }
  : > "$stage/list"
  for id in $need_base; do
    a=$(archive_of "$id")
    printf 'base/%s\n' "$a" >> "$stage/list"
  done
  for w in $need_wal; do printf 'wal/%s.age\n' "$w" >> "$stage/list"; done
  fetch "$stage/list"

  for id in $need_base; do
    a=$stage/enc/base/$(archive_of "$id")
    [ -s "$a" ] || offsite_fail "base $id: its archive could not be fetched"
    want=$(sed -n 's/.*"archive_sha256": *"\([0-9a-f]\{64\}\)".*/\1/p' "$stage/enc/base/$id.json")
    got=$(sha256sum "$a" | cut -d' ' -f1)
    [ -n "$want" ] && [ "$want" = "$got" ] || offsite_fail "base $id does not match its checksum"
    # Only the backup's own directory and metadata may be in the archive.
    members=$(age -d -i "$AGE_IDENTITY_FILE" < "$a" | tar -tf -)
    bad=$( { grep -vxE "$id(/.*)?|$id\.json" <<<"$members"; grep -E '(^|/)\.\.(/|$)' <<<"$members"; } || true)
    [ -z "$bad" ] || offsite_fail "base $id holds unexpected paths: $(head -n 3 <<<"$bad")"
    # Nor links, which could point extraction outside it.
    types=$(age -d -i "$AGE_IDENTITY_FILE" < "$a" | tar -tvf - | cut -c1)
    if grep -q '[lh]' <<<"$types"; then
      offsite_fail "base $id holds links; refused"
    fi
    # shellcheck disable=SC2016 # expanded in the container
    age -d -i "$AGE_IDENTITY_FILE" < "$a" |
      archive 'cd /archive/base && tar -xf - && chown -R postgres:postgres "$1" "$1.json"' "$id"
    echo "$offsite_name: base: restored $id"
  done

  n=0
  for w in $need_wal; do
    age -d -i "$AGE_IDENTITY_FILE" -o "$stage/wal/$w" "$stage/enc/wal/$w.age"
    rm -f "$stage/enc/wal/$w.age"
    n=$((n + 1))
  done
  if [ "$n" -gt 0 ]; then
    # shellcheck disable=SC2016
    tar -C "$stage/wal" -cf - . |
      archive 'cd /archive/wal && tar -xf - && chown -R postgres:postgres . && chmod 600 ./*.zst'
  fi
  echo "$offsite_name: WAL: restored $n files"
  echo "$offsite_name: done. Recover with scripts/pitr-restore.sh --latest (or --target-time)."
  ;;
esac
