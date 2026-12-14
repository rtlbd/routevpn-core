#!/usr/bin/env bash
# The production edge serves only Cloudflare (ADR-0036): the real Nginx
# image with the production site configuration, in Docker, checked from a
# peer inside "Cloudflare's" ranges and from one outside them, on the two
# names (app: the dashboard and its whole API; api: the external API
# without the admin API and the cookie sign-in) and on any other name.
#
#   make test-edge [EDGE_IMAGE=routevpn-web:dev]
#
# Throwaway test PKI: a server certificate, and a test CA standing in for
# Cloudflare's origin-pull CA with one client certificate. The Cloudflare
# lists are written by scripts/cloudflare-ips.sh from local files that put
# the "Cloudflare" peer's address in range. A stub answers for the API.
# Nothing here uses the repository's certs/.
set -euo pipefail

cd "$(dirname "$0")/../.."
root=$PWD
EDGE_IMAGE=${EDGE_IMAGE:-routevpn-web:dev}
CURL_IMAGE=curlimages/curl:8.17.0
STUB_IMAGE=python:3.13-alpine
p=rv-edge-$$
net=$p-net
work=$(mktemp -d)
fail=0
results=0

# shellcheck disable=SC2329 # called by the EXIT trap
cleanup() {
  docker rm -f "$p-edge" "$p-api" "$p-cf" "$p-out" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

check() { # description, command...
  local what=$1
  shift
  results=$((results + 1))
  if "$@"; then echo "  ok   $what"; else echo "  FAIL $what"; fail=1; fi
}

# --- PKI ----------------------------------------------------------------------
mkdir -p "$work/certs" "$work/client" "$work/nginx" "$work/api" "$work/ips"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj /CN=edge \
  -addext subjectAltName=DNS:app.example.test,DNS:api.example.test,DNS:other.example.test -keyout "$work/certs/privkey.pem" -out "$work/certs/fullchain.pem" 2>/dev/null
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj "/CN=test origin-pull CA" \
  -keyout "$work/ca.key" -out "$work/certs/origin-pull-ca.pem" 2>/dev/null
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=test origin pull" \
  -keyout "$work/client/client.key" -out "$work/client.csr" 2>/dev/null
openssl x509 -req -in "$work/client.csr" -CA "$work/certs/origin-pull-ca.pem" -CAkey "$work/ca.key" -CAcreateserial \
  -days 2 -out "$work/client/client.crt" 2>/dev/null
cp "$work/certs/fullchain.pem" "$work/client/server-ca.pem"
chmod 0755 "$work/certs" "$work/client"
chmod 0644 "$work/certs/"* "$work/client/"*

# --- containers ---------------------------------------------------------------
docker network create "$net" >/dev/null
for c in cf out; do
  docker run -d --name "$p-$c" --network "$net" -v "$work/client:/c:ro" --entrypoint sleep "$CURL_IMAGE" 900 >/dev/null
done
cf_ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$p-cf")
out_ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$p-out")

# "Cloudflare's" lists: the cf peer, documentation ranges, and nothing that
# holds the outsider. Like Cloudflare's, they end without a final newline.
printf '%s/32\n192.0.2.0/24\n198.51.100.0/24\n203.0.113.0/25\n100.64.0.0/29' "$cf_ip" > "$work/ips/v4"
printf '2001:db8::/48\n2001:db8:1::/48\n2001:db8:2::/48' > "$work/ips/v6"
for f in nginx.conf site-https.conf site-https.conf.template proxy.conf locations.conf api-locations.conf \
  web-headers.conf cloudflare-realip.conf cloudflare-geo.conf; do
  cp "configs/nginx/$f" "$work/nginx/$f"
done
chmod 0755 "$work/nginx" && chmod 0644 "$work/nginx/"*

# The API stub answers /healthz (the container's healthcheck goes through
# it) and two API paths.
echo ok > "$work/api/healthz"
mkdir -p "$work/api/api/v1/admin" "$work/api/api/v1/auth"
echo '{"data":[]}' > "$work/api/api/v1/admin/nodes"
echo '{"data":{}}' > "$work/api/api/v1/auth/refresh"
chmod -R a+rX "$work/api"
docker run -d --name "$p-api" --network "$net" --network-alias api -v "$work/api:/www:ro" \
  "$STUB_IMAGE" python -m http.server 8080 -d /www >/dev/null

start_edge() { # the production nginx service's mounts (deployments/compose.production.yaml)
  docker rm -f "$p-edge" >/dev/null 2>&1 || true
  docker run -d --name "$p-edge" --network "$net" -u 101:101 --read-only --tmpfs /tmp --tmpfs /var/cache/nginx \
    --network-alias app.example.test --network-alias api.example.test --network-alias other.example.test \
    -e ROUTEVPN_APP_HOST=app.example.test -e ROUTEVPN_API_HOST=api.example.test -e NGINX_ENVSUBST_OUTPUT_DIR=/tmp \
    --cap-drop ALL -v "$work/nginx/nginx.conf:/etc/nginx/nginx.conf:ro" \
    -v "$work/nginx/site-https.conf:/etc/nginx/conf.d/default.conf:ro" \
    -v "$work/nginx/site-https.conf.template:/etc/nginx/templates/routevpn-site.conf.template:ro" \
    -v "$work/nginx/proxy.conf:/etc/nginx/snippets/routevpn-proxy.conf:ro" \
    -v "$work/nginx/locations.conf:/etc/nginx/snippets/routevpn-locations.conf:ro" \
    -v "$work/nginx/api-locations.conf:/etc/nginx/snippets/routevpn-api-locations.conf:ro" \
    -v "$work/nginx/web-headers.conf:/etc/nginx/snippets/routevpn-web-headers.conf:ro" \
    -v "$work/nginx/cloudflare-realip.conf:/etc/nginx/snippets/cloudflare-realip.conf:ro" \
    -v "$work/nginx/cloudflare-geo.conf:/etc/nginx/snippets/cloudflare-geo.conf:ro" \
    -v "$1:/etc/nginx/certs:ro" "$EDGE_IMAGE" >/dev/null
  for _ in $(seq 1 30); do
    docker exec "$p-edge" sh -c 'wget -q -O /dev/null http://127.0.0.1:8080/healthz' 2>/dev/null && return 0
    [ "$(docker inspect -f '{{.State.Running}}' "$p-edge")" = true ] || return 1
    sleep 0.5
  done
  return 1
}

# from <peer> <curl args...>: prints "<curl exit> <http code>"
from() {
  local peer=$1
  shift
  local code rc=0
  code=$(docker exec "$p-$peer" curl -s -o /dev/null -w '%{http_code}' --max-time 5 --cacert /c/server-ca.pem "$@") || rc=$?
  echo "$rc $code"
}
# shellcheck disable=SC2329 # called through check
is() { [ "$1" = "$2" ] || { echo "       got \"$1\", want \"$2\"" >&2; return 1; }; }
# Closed without a response (444): an empty reply on HTTP/1.1 (curl 52), a
# reset stream on HTTP/2 (curl 92).
# shellcheck disable=SC2329 # called through check
closed() { case "$1" in "52 000" | "92 000") return 0 ;; esac; echo "       got \"$1\", want a closed connection" >&2; return 1; }
# A TLS handshake the edge rejects (ssl_reject_handshake): curl 35.
# shellcheck disable=SC2329 # called through check
rejected() { case "$1" in "35 000") return 0 ;; esac; echo "       got \"$1\", want a rejected handshake" >&2; return 1; }
# body <peer> <curl args...>: the response body
body() {
  local peer=$1
  shift
  docker exec "$p-$peer" curl -s --max-time 5 --cacert /c/server-ca.pem "$@" || true
}
# shellcheck disable=SC2329 # called through check
has() { grep -q -- "$2" <<< "$1" || { echo "       \"$2\" not in: ${1:0:200}" >&2; return 1; }; }
client_cert=(--cert /c/client.crt --key /c/client.key)

echo "== with the Cloudflare lists as committed (no range): everything is refused"
start_edge "$work/certs" || { docker logs "$p-edge" 2>&1 | tail -20; echo "the edge did not start" >&2; exit 1; }
check "the container's own healthcheck (127.0.0.1:8080/healthz) passes" true
check "HTTPS from the \"Cloudflare\" peer, with the client certificate: closed" \
  closed "$(from cf "${client_cert[@]}" https://app.example.test:8443/)"

echo "== with Cloudflare's ranges written by scripts/cloudflare-ips.sh"
CLOUDFLARE_IPS_V4_URL="file://$work/ips/v4" CLOUDFLARE_IPS_V6_URL="file://$work/ips/v6" \
  scripts/cloudflare-ips.sh "$work/nginx"
chmod 0644 "$work/nginx/"*
start_edge "$work/certs" || { docker logs "$p-edge" 2>&1 | tail -20; echo "the edge did not start" >&2; exit 1; }
app=https://app.example.test:8443
api=https://api.example.test:8443
check "app: the dashboard through Cloudflare with the origin-pull certificate: 200" \
  is "$(from cf "${client_cert[@]}" $app/)" "0 200"
check "app: the dashboard's HTML" has "$(body cf "${client_cert[@]}" $app/admin)" '<div id="root">'
check "app: /healthz 200" is "$(from cf "${client_cert[@]}" $app/healthz)" "0 200"
check "app: the admin API is proxied" is "$(from cf "${client_cert[@]}" $app/api/v1/admin/nodes)" "0 200"
check "app: cookie sign-in (X-Token-Transport) is proxied" \
  is "$(from cf "${client_cert[@]}" -H 'X-Token-Transport: cookie' $app/api/v1/auth/refresh)" "0 200"
check "api: /healthz 200" is "$(from cf "${client_cert[@]}" $api/healthz)" "0 200"
check "api: the API is proxied" is "$(from cf "${client_cert[@]}" $api/api/v1/auth/refresh)" "0 200"
check "api: no dashboard (/ is a JSON 404)" has "$(body cf "${client_cert[@]}" -i $api/)" '"code":"not_found"'
check "api: no dashboard (/admin is 404)" is "$(from cf "${client_cert[@]}" $api/admin)" "0 404"
check "api: no dashboard assets" is "$(from cf "${client_cert[@]}" $api/assets/x.js)" "0 404"
check "api: no admin API (/api/v1/admin/nodes 404)" \
  is "$(from cf "${client_cert[@]}" $api/api/v1/admin/nodes)" "0 404"
check "api: no admin API (/api/v1/admin 404)" is "$(from cf "${client_cert[@]}" $api/api/v1/admin)" "0 404"
check "api: no admin API through an encoded path" \
  is "$(from cf "${client_cert[@]}" --path-as-is $api/api/v1/%61dmin/nodes)" "0 404"
check "api: no admin API through a dot segment" \
  is "$(from cf "${client_cert[@]}" --path-as-is $api/api/v1/x/../admin/nodes)" "0 404"
check "api: cookie sign-in (X-Token-Transport) refused: 400" \
  is "$(from cf "${client_cert[@]}" -H 'X-Token-Transport: cookie' $api/api/v1/auth/refresh)" "0 400"
check "api: the refusal is the API's error envelope" \
  has "$(body cf "${client_cert[@]}" -H 'X-Token-Transport: cookie' $api/api/v1/auth/refresh)" '"code":"invalid_request"'
check "api: HSTS" has "$(body cf "${client_cert[@]}" -o /dev/null -D - $api/healthz)" 'strict-transport-security: max-age=63072000'
# Nginx refuses a Host other than the TLS server name (SNI) when it checks
# client certificates: the admin API cannot be reached over the api name's
# connection.
check "Host app.example.test over the api name's TLS connection: 421" \
  is "$(from cf "${client_cert[@]}" -H 'Host: app.example.test' $api/api/v1/admin/nodes)" "0 421"
check "another name (SNI other.example.test): handshake rejected" \
  rejected "$(from cf "${client_cert[@]}" https://other.example.test:8443/)"
check "no SNI (by address): handshake rejected" \
  rejected "$(from cf "${client_cert[@]}" -k "https://$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$p-edge"):8443/")"
check "another Host over a known name's TLS connection: 421" \
  is "$(from cf "${client_cert[@]}" -H 'Host: other.example.test' $app/)" "0 421"
check "HTTPS from Cloudflare without the origin-pull certificate: 400" \
  is "$(from cf $app/)" "0 400"
check "HTTPS from outside Cloudflare, with the certificate: connection closed" \
  closed "$(from out "${client_cert[@]}" $app/)"
check "HTTPS from outside Cloudflare with a forged CF-Connecting-IP: connection closed" \
  closed "$(from out "${client_cert[@]}" -H "CF-Connecting-IP: $cf_ip" $api/healthz)"
check "HTTP from Cloudflare, app: 308 to HTTPS" is "$(from cf http://app.example.test:8080/)" "0 308"
check "HTTP from Cloudflare, api: 308 to HTTPS" is "$(from cf http://api.example.test:8080/healthz)" "0 308"
check "HTTP from Cloudflare, another name: closed" closed "$(from cf http://other.example.test:8080/)"
check "HTTP from outside Cloudflare: connection closed" closed "$(from out http://app.example.test:8080/)"
check "HTTP /healthz from Cloudflare (not the container), another name: 403" \
  is "$(from cf http://other.example.test:8080/healthz)" "0 403"

# The client address the edge logs and forwards is CF-Connecting-IP.
from cf "${client_cert[@]}" -H "CF-Connecting-IP: 198.18.7.9" https://api.example.test:8443/api/v1/real-ip-probe >/dev/null
sleep 1
logs=$(docker logs "$p-edge" 2>&1)
check "the client's address is CF-Connecting-IP (access log)" grep -q '"remote_addr":"198.18.7.9","method":"GET","uri":"/api/v1/real-ip-probe"' <<< "$logs"
# shellcheck disable=SC2016 # $1 and $2 belong to the inner shell
check "every request of the outsider ($out_ip) was closed (444)" bash -c \
  'grep "\"remote_addr\":\"$1\"" <<< "$2" | grep -q . && ! grep "\"remote_addr\":\"$1\"" <<< "$2" | grep -vq "\"status\":444,"' _ "$out_ip" "$logs"

echo "== with the committed certs/ (the key is a placeholder)"
mkdir -p "$work/placeholder"
cp "$root/certs/fullchain.pem" "$root/certs/privkey.pem" "$root/certs/origin-pull-ca.pem" "$work/placeholder/"
chmod 0755 "$work/placeholder" && chmod 0644 "$work/placeholder/"*
if start_edge "$work/placeholder" 2>/dev/null; then
  echo "  FAIL Nginx started without the real key"; fail=1
else
  echo "  ok   Nginx does not start without the real key"
fi
results=$((results + 1))

[ "$fail" = 0 ] && echo "test-edge: all $results checks passed" || echo "test-edge: failures" >&2
exit "$fail"
