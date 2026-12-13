#!/usr/bin/env bash
# An encrypted copy of what a restored database needs and no database backup
# holds (docs/operations/disaster-recovery.md#secrets): the whole of
# /etc/routevpn on a host made by scripts/bootstrap-server.sh, that is
#   .env, deploy.conf, backup.env, offsite.env   settings and passwords
#   secrets/                                      the JWT and TOTP keys, the node
#                                                 PKI (issuing CA, gateway
#                                                 certificate), alert delivery
#   certs/                                        the Origin Certificate and its key
#
#   sudo scripts/secrets-backup.sh --out FILE [--recipient AGE1...] [PATH...]
#   ssh root@HOST /opt/routevpn/current/scripts/secrets-backup.sh > FILE
#
# tar writes straight into age: nothing is written to disk unencrypted, and
# the script refuses to run without a recipient. It prints the names of what
# it packed, never a content, to standard error. Run it as root (the files
# belong to root and to the containers' users), from a checkout or from
# /opt/routevpn/current; it changes nothing on the host.
#
# Options:
#   --recipient AGE1...  encrypt to this age recipient (the public key that
#                        age-keygen prints); may be repeated. Without it:
#                        SECRETS_AGE_RECIPIENT, else BACKUP_AGE_RECIPIENT, from
#                        the environment or from /etc/routevpn/backup.env.
#   --out FILE           write FILE (mode 0600; an existing file is never
#                        overwritten). Without it the copy goes to standard
#                        output, which must not be a terminal.
#   PATH...              pack these files and directories instead (absolute
#                        paths). For a host that was not made by the bootstrap:
#                        its .env, secrets directory and certs directory.
#
# Keep the identity (the private key) of the recipient off this host. Store
# the copy away from this host and, better, away from the database backups.
# Make a new one after every change: a rotated key, a renewed certificate, an
# edited .env.
#
# It stops, writing nothing, when a key it is made for is or lies under a
# symbolic link: tar would pack the link, not the key.
#
# Record the SHA-256 it prints at the end away from the copy: age does not
# sign, and the recipient is public. To restore, as root on the new host and
# before scripts/bootstrap-server.sh, after comparing that sum:
#   age -d -i IDENTITY FILE | tar -xpf - --numeric-owner -C /
#
# For tests only: ROUTEVPN_ETC_DIR moves /etc/routevpn.
set -euo pipefail
umask 077
export LC_ALL=C

etc=${ROUTEVPN_ETC_DIR:-/etc/routevpn}
say() { printf 'secrets-backup: %s\n' "$*" >&2; }
die() { printf 'secrets-backup: %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//'; exit "${1:-0}"; }

recipients=()
out=''
paths=()
while [ $# -gt 0 ]; do
  case $1 in
    -h | --help) usage 0 ;;
    --recipient) [ $# -ge 2 ] || die "--recipient needs a value"; recipients+=("$2"); shift 2 ;;
    --out) [ $# -ge 2 ] || die "--out needs a value"; out=$2; shift 2 ;;
    -*) die "unknown option $1 (--help)" ;;
    *) paths+=("$1"); shift ;;
  esac
done

for c in age tar sha256sum realpath; do
  command -v "$c" >/dev/null || die "$c is required"
done
case $(tar --version 2>/dev/null) in *"GNU tar"*) ;; *) die "GNU tar is required" ;; esac

# --- Recipient -------------------------------------------------------------------
# From a KEY=value file, as text: nothing in it is executed.
file_value() {
  [ -r "$2" ] || return 0
  sed -n "s/^$1=//p" "$2" | tail -n 1 | tr -d "'\""
}
source_of=''
secrets_dir='' certs_dir=''
if [ ${#recipients[@]} -eq 0 ]; then
  r=${SECRETS_AGE_RECIPIENT:-${BACKUP_AGE_RECIPIENT:-}}
  source_of='the environment'
  if [ -z "$r" ]; then
    r=$(file_value BACKUP_AGE_RECIPIENT "$etc/backup.env")
    source_of=$etc/backup.env
  fi
  [ -n "$r" ] ||
    die "no recipient: give --recipient AGE1... (the public key age-keygen prints on another machine). Nothing is written unencrypted."
  recipients=("$r")
fi
age_args=()
for r in "${recipients[@]}"; do
  age -r "$r" </dev/null >/dev/null 2>&1 || die "not an age recipient: $r"
  age_args+=(-r "$r")
done

# --- What to pack ----------------------------------------------------------------
if [ ${#paths[@]} -eq 0 ]; then
  [ -f "$etc/.env" ] || die "$etc/.env is missing: is this a host made by scripts/bootstrap-server.sh? (otherwise name the paths to pack)"
  secrets_dir=$(file_value SECRETS_DIR "$etc/.env")
  certs_dir=$(file_value TLS_CERT_DIR "$etc/.env")
  secrets_dir=${secrets_dir:-$etc/secrets}
  certs_dir=${certs_dir:-$etc/certs}
  paths=("$etc")
  # Only when .env keeps them somewhere else.
  for d in "$secrets_dir" "$certs_dir"; do
    case $d in "$etc"/*) ;; *) paths+=("$d") ;; esac
  done
  # A copy without these would give false comfort.
  for f in "$secrets_dir/jwt_private_key.pem" "$secrets_dir/totp_encryption_key"; do
    [ -s "$f" ] || die "$f is missing or empty: not making an incomplete copy"
  done
  for f in "$secrets_dir/pki/root/root.crt" "$secrets_dir/pki/issuing/issuing.key" \
    "$secrets_dir/pki/nodegw/server.key" "$certs_dir/privkey.pem"; do
    [ -s "$f" ] || say "WARNING: $f is not there; the copy will not hold it"
  done
  [ ! -e "$secrets_dir/pki/root/root.key" ] ||
    say "WARNING: the root CA key is on this host ($secrets_dir/pki/root/root.key). It is packed, but it belongs offline (docs/operations/pki.md)."
fi
members=()
for p in "${paths[@]}"; do
  case $p in /*) ;; *) die "$p: give an absolute path" ;; esac
  [ -e "$p" ] || die "$p does not exist"
  p=${p%/}
  members+=("${p#/}")
done
# tar packs a symbolic link, not what it points at. under_link FILE: true when
# FILE, or a directory between the packed path that holds it and FILE, is a
# link, so that the copy would not hold FILE: its real path is not the one
# that the packed path's real parent gives.
under_link() {
  local f p m='' parent
  f=$(realpath -s -m -- "$1")
  for p in "${paths[@]}"; do
    p=$(realpath -s -m -- "$p")
    case $f in "$p" | "$p"/*) m=$p ;; esac
  done
  [ -n "$m" ] || return 1
  parent=$(realpath -e -- "$(dirname -- "$m")") || return 0
  [ "$(realpath -e -- "$f" 2>/dev/null)" != "${parent%/}/$(basename -- "$m")${f#"$m"}" ]
}
if [ -n "$secrets_dir" ]; then
  # The files the copy is made for, and those it should hold when they are
  # here: through a link they would be missing from it, which is found out
  # only at a restore.
  for f in "$secrets_dir/jwt_private_key.pem" "$secrets_dir/totp_encryption_key" \
    "$secrets_dir/pki/root/root.crt" "$secrets_dir/pki/issuing/issuing.key" \
    "$secrets_dir/pki/nodegw/server.key" "$certs_dir/privkey.pem"; do
    [ -e "$f" ] || continue
    ! under_link "$f" ||
      die "$f is, or lies under, a symbolic link ($(realpath -e -- "$f" 2>/dev/null || echo 'no target')): the copy would not hold it. Replace the link by the directory it points at, or name what to pack yourself (PATH..., the real directory included; a restore then needs the link made again). Nothing was written."
  done
fi
# Other links: packed as links.
while IFS= read -r l; do
  say "WARNING: $l is a symbolic link; the file it points at is not in the copy"
done < <(find "${paths[@]}" -type l 2>/dev/null)
[ "$(id -u)" -eq 0 ] || say "WARNING: not running as root; a file this user cannot read stops the copy"

# --- Pack and encrypt ---------------------------------------------------------------
created=''
cleanup() { if [ -n "$created" ]; then rm -f -- "$out"; fi; }
trap cleanup EXIT
if [ -n "$out" ] && [ "$out" != - ]; then
  # noclobber: an existing copy is never overwritten.
  if ! (set -C && : >"$out") 2>/dev/null; then die "$out already exists (or cannot be created)"; fi
  created=1
  exec 4>"$out"
else
  [ ! -t 1 ] || die "the copy is binary: give --out FILE, or redirect standard output"
  out=-
  exec 4>&1
fi
say "encrypting to ${recipients[*]}${source_of:+ (from $source_of)}"
say "packing (names only):"
# The archive goes to standard output, so tar lists the names on standard
# error. --numeric-owner: the owners are the containers' numeric users.
status=0
tar --numeric-owner -C / -cvf - -- "${members[@]}" | age "${age_args[@]}" >&4 || status=$?
exec 4>&-
if [ "$status" -ne 0 ]; then
  [ "$out" != - ] || die "failed (see above; as root?): what went to standard output is incomplete, discard it"
  die "failed (see above; as root?): no copy was written"
fi
if [ "$out" = - ]; then
  say "done: the encrypted copy went to standard output"
else
  [ "$(head -c 21 "$out")" = "age-encryption.org/v1" ] || die "$out is not an age file: no copy was written"
  created=''
  say "done: $out ($(stat -c %s "$out") bytes, SHA-256 $(sha256sum "$out" | cut -d' ' -f1))"
fi
say "check it where the identity is: age -d -i IDENTITY FILE | tar -tvf -"
say "then store it away from this host and from the database backups"
