#!/usr/bin/env bash
# scripts/cloudflare-ips.sh on lists shaped like Cloudflare's, without Docker
# or network: local files through its file:// test hook.
#
#   make test-cloudflare-ips
#
# Cloudflare's published lists end without a newline after the last range;
# that must not join the last IPv4 range to the first IPv6 one.
set -euo pipefail

cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail=0

check() { # description, command...
  local what=$1
  shift
  if "$@"; then echo "  ok   $what"; else echo "  FAIL $what"; fail=1; fi
}

run() { # v4 file, v6 file, out dir
  mkdir -p "$3"
  CLOUDFLARE_IPS_V4_URL="file://$1" CLOUDFLARE_IPS_V6_URL="file://$2" scripts/cloudflare-ips.sh "$3"
}

v4='173.245.48.0/20\n103.21.244.0/22\n103.22.200.0/22\n103.31.4.0/22\n141.101.64.0/18\n131.0.72.0/22'
v6='2400:cb00::/32\n2606:4700::/32\n2803:f800::/32\n2a06:98c0::/29'

echo "== lists without a final newline (as Cloudflare publishes them)"
printf '%b' "$v4" > "$work/v4"
printf '%b' "$v6" > "$work/v6"
run "$work/v4" "$work/v6" "$work/a" > "$work/a.out"
check "every IPv4 range is written" [ "$(grep -c '^set_real_ip_from [0-9.]*/[0-9]*;$' "$work/a/cloudflare-realip.conf")" = 6 ]
check "every IPv6 range is written" [ "$(grep -c '^set_real_ip_from [0-9a-f:]*/[0-9]*;$' "$work/a/cloudflare-realip.conf")" = 4 ]
check "the last IPv4 and the first IPv6 range are separate lines" \
  grep -qx 'set_real_ip_from 131.0.72.0/22;' "$work/a/cloudflare-realip.conf"
check "realip: every line after the comments is one set_real_ip_from" \
  bash -c "! grep -v '^#' '$work/a/cloudflare-realip.conf' | grep -vqx 'set_real_ip_from [0-9a-f.:]*/[0-9]*;'"
check "geo: every line after the comments is one range" \
  bash -c "! grep -v '^#' '$work/a/cloudflare-geo.conf' | grep -vqx '[0-9a-f.:]*/[0-9]* 1;'"
check "the counts it reports are right" grep -q '6 IPv4 and 4 IPv6 ranges written' "$work/a.out"

echo "== lists with a final newline, blank lines and CRLF"
{ printf '%b\n\n' "$v4" | sed 's/$/\r/'; } > "$work/v4b"
printf '%b\n' "$v6" > "$work/v6b"
run "$work/v4b" "$work/v6b" "$work/b" > "$work/b.out"
check "the same files as without the final newline" \
  diff <(grep -v '^#' "$work/a/cloudflare-realip.conf") <(grep -v '^#' "$work/b/cloudflare-realip.conf")

echo "== a line that is not a CIDR: nothing is written"
printf '%b\nnot-a-range' "$v4" > "$work/v4c"
mkdir -p "$work/c"
echo keep > "$work/c/cloudflare-realip.conf"
if run "$work/v4c" "$work/v6" "$work/c" 2> "$work/c.err"; then r=0; else r=$?; fi
check "refused" [ "$r" != 0 ]
check "the old file stays" grep -qx keep "$work/c/cloudflare-realip.conf"

[ "$fail" = 0 ] || { echo "cloudflare-ips-test: FAILED" >&2; exit 1; }
echo "cloudflare-ips-test: all checks passed"
