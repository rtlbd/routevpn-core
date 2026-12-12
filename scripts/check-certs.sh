#!/usr/bin/env bash
# Check that certs/ holds only what may be committed (ADR-0036,
# certs/README.md): fullchain.pem as the placeholder or the public Cloudflare
# Origin Certificate (certificates only), privkey.pem as the placeholder, and
# Cloudflare's public origin-pull CA. Fails if a private key, or anything but
# a certificate, is committed, so it can never be merged.
#
#   scripts/check-certs.sh        (make certs-check; CI: lint workflow)
set -euo pipefail

cd "$(dirname "$0")/.."
export LC_ALL=C
fail=0
bad() { echo "certs-check: $*" >&2; fail=1; }

# The SHA-256 fingerprint of Cloudflare's origin-pull CA as committed.
ORIGIN_PULL_CA_SHA256=9A:1A:C2:B4:BE:15:F9:F2:7E:EE:20:A7:34:CB:A4:E9:89:8F:61:00:1B:3B:D7:C8:4B:69:B5:6A:3E:25:A2:B9

is_placeholder() { head -n 1 "$1" | grep -q '^# PLACEHOLDER - ' && ! grep -q -- '-----BEGIN' "$1"; }

# privkey.pem: always the placeholder. A private key is never committed.
f=certs/privkey.pem
if [ ! -f "$f" ]; then
  bad "$f is missing (it must stay the committed placeholder)"
elif ! is_placeholder "$f"; then
  bad "$f is not the placeholder: never commit the private key (certs/README.md)"
fi

# fullchain.pem: the placeholder, or certificates and nothing else (a
# certificate is public). Every line is inside a CERTIFICATE block, and each
# block parses.
f=certs/fullchain.pem
if [ ! -f "$f" ]; then
  bad "$f is missing (the placeholder or the Origin Certificate)"
elif ! is_placeholder "$f"; then
  if grep -qi 'PRIVATE KEY' "$f"; then
    bad "$f contains a private key: never commit it (certs/README.md)"
  elif ! awk '
      /^-----BEGIN CERTIFICATE-----$/ { if (inside) { bad = 1; exit } inside = 1; n++; next }
      /^-----END CERTIFICATE-----$/ { if (!inside) { bad = 1; exit } inside = 0; next }
      /^[[:space:]]*$/ { next }
      inside && /^[A-Za-z0-9+\/=]+$/ { next }
      { bad = 1; exit }
      END { exit (bad || inside || n == 0) }' "$f"; then
    bad "$f must be the placeholder or PEM certificates only"
  else
    tmp=$(mktemp -d)
    awk -v d="$tmp" '/^-----BEGIN CERTIFICATE-----$/ { n++ } n { print > (d "/" n ".pem") }' "$f"
    for c in "$tmp"/*.pem; do
      openssl x509 -in "$c" -noout 2>/dev/null || bad "$f: a block is not a valid certificate"
    done
    rm -rf "$tmp"
  fi
fi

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

[ "$fail" = 0 ] && echo "certs-check: certs/ holds no private key: the key placeholder, $(is_placeholder certs/fullchain.pem && echo 'the certificate placeholder' || echo 'the public Origin Certificate') and the origin-pull CA"
exit "$fail"
