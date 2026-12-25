#!/usr/bin/env bash
# Rebuild the country list built into the Core (ADR-0058):
#
#   internal/ipcountry/countries.bin.gz    DB-IP IP to Country Lite, compact
#   internal/ipcountry/countries.LICENSE   its licence (CC BY 4.0)
#
#   scripts/ip-countries.sh        (make ip-countries)
#
# The source is the npm package @ip-location-db/dbip-country at the version
# and integrity hash pinned below. A download with another hash is refused
# and nothing is written. To take a newer list, set both from
# https://registry.npmjs.org/@ip-location-db/dbip-country/latest (`version`
# and `dist.integrity`), run this and commit the result.
set -euo pipefail

VERSION=2.3.2026060120
INTEGRITY=sha512-WpBx8o5zluatlYg6eX6lauO0NQUopfPcPulGmQ1lZCJimr5LKTX2VUitl6kuRPvbQ4HYvjw+qsWpFyglVKr5SA==

cd "$(dirname "$0")/.."
die() { echo "ip-countries: $*" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsS --proto '=https' --max-time 300 -o "$tmp/list.tgz" \
  "https://registry.npmjs.org/@ip-location-db/dbip-country/-/dbip-country-$VERSION.tgz"
got="sha512-$(openssl dgst -sha512 -binary "$tmp/list.tgz" | base64 -w0)"
[ "$got" = "$INTEGRITY" ] || die "the download's hash is $got, not the pinned one"

tar -xzf "$tmp/list.tgz" -C "$tmp" \
  package/dbip-country-ipv4.csv package/dbip-country-ipv6.csv package/DBIP-LICENSE

out=internal/ipcountry
"${GO:-go}" run ./internal/ipcountry/build "$VERSION" \
  "$tmp/package/dbip-country-ipv4.csv" "$tmp/package/dbip-country-ipv6.csv" "$tmp/countries.bin.gz"
{ cat "$tmp/package/DBIP-LICENSE"; echo; } >"$tmp/LICENSE"
cp "$tmp/countries.bin.gz" "$out/countries.bin.gz"
cp "$tmp/LICENSE" "$out/countries.LICENSE"
echo "ip-countries: wrote $out/countries.bin.gz ($VERSION, $(stat -c %s "$out/countries.bin.gz") bytes)"
