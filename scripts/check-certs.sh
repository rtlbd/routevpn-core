#!/usr/bin/env bash
# Check that certs/ holds only what may be committed (ADR-0036,
# certs/README.md): the two placeholders and Cloudflare's public
# origin-pull CA. Fails if a real certificate or key replaced a placeholder,
# so it can never be merged.
#
#   scripts/check-certs.sh        (make certs-check; CI: lint workflow)
set -euo pipefail

cd "$(dirname "$0")/.."
export LC_ALL=C
fail=0
bad() { echo "certs-check: $*" >&2; fail=1; }

# The SHA-256 fingerprint of Cloudflare's origin-pull CA as committed.
ORIGIN_PULL_CA_SHA256=9A:1A:C2:B4:BE:15:F9:F2:7E:EE:20:A7:34:CB:A4:E9:89:8F:61:00:1B:3B:D7:C8:4B:69:B5:6A:3E:25:A2:B9

for f in certs/fullchain.pem certs/privkey.pem; do
  if [ ! -f "$f" ]; then
    bad "$f is missing (it must stay the committed placeholder)"
  elif ! head -n 1 "$f" | grep -q '^# PLACEHOLDER - '; then
    bad "$f is not the placeholder: never commit a real certificate or key (certs/README.md)"
  elif grep -q -- '-----BEGIN' "$f"; then
    bad "$f contains PEM data: never commit a real certificate or key (certs/README.md)"
  fi
done

ca=certs/origin-pull-ca.pem
if [ ! -f "$ca" ]; then
  bad "$ca is missing"
elif [ "$(grep -c -- '-----BEGIN' "$ca")" != 1 ] || ! grep -q -- '-----BEGIN CERTIFICATE-----' "$ca"; then
  bad "$ca must hold exactly one certificate and nothing else"
else
  got=$(openssl x509 -in "$ca" -noout -fingerprint -sha256 | sed 's/^.*=//')
  [ "$got" = "$ORIGIN_PULL_CA_SHA256" ] ||
    bad "$ca is not Cloudflare's origin-pull CA (SHA-256 $got); update ORIGIN_PULL_CA_SHA256 here together with certs/README.md if it was replaced on purpose"
fi

[ "$fail" = 0 ] && echo "certs-check: certs/ holds the placeholders and the public origin-pull CA only"
exit "$fail"
