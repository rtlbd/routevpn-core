#!/usr/bin/env bash
# The CI deploy (ADR-0037), end to end on one Docker host:
# scripts/bootstrap-server.sh prepares a stand-in server (a container with
# sshd that drives this host's Docker), and requests built the way the
# release workflow's deploy job builds them go over SSH to the forced
# command, scripts/deploy-remote.sh. Images come from a local registry.
#
#   make test-deploy [DEPLOY_TEST_CORE=routevpn-core:dev DEPLOY_TEST_WEB=routevpn-web:dev]
#
# Checks: the bootstrap's files and modes, a rerun changes nothing, the key
# runs nothing but the deploy command, bad requests change nothing, a first
# deploy and an upgrade (with its backup), the lock, a broken release rolls
# back, old releases are pruned, and the registry token is never written or
# printed. It runs the production stack (project "routevpn", host ports 80,
# 443 and 9443) and refuses to start if that project or its volumes exist.
#
# DEPLOY_TEST_SERVER_IMAGE: use this image instead of building
# tests/deploy/server.Dockerfile. REGISTRY_IMAGE, CURL_IMAGE: images used.
set -euo pipefail

cd "$(dirname "$0")/../.."
repo=$PWD
core_src=${DEPLOY_TEST_CORE:-routevpn-core:dev}
web_src=${DEPLOY_TEST_WEB:-routevpn-web:dev}
REGISTRY_IMAGE=${REGISTRY_IMAGE:-registry:2}
CURL_IMAGE=${CURL_IMAGE:-curlimages/curl:8.17.0}
p=rvdt-$$
srv=$p-server
reg=$p-registry
fail=0
results=0

if [ -n "$(docker ps -aq --filter label=com.docker.compose.project=routevpn)" ] ||
  docker volume inspect routevpn_pgdata >/dev/null 2>&1; then
  echo "deploy-test: the compose project \"routevpn\" or its volumes exist on this Docker host; refusing to touch them" >&2
  exit 1
fi
for i in "$core_src" "$web_src"; do
  docker image inspect "$i" >/dev/null 2>&1 || { echo "deploy-test: image $i is missing (make docker-build)" >&2; exit 1; }
done

work=$(mktemp -d "${TMPDIR:-/tmp}/routevpn-deploy-test.XXXXXX")
chmod 0755 "$work"
etc=$work/etc
base=$work/opt
backups=$work/backups
token=test-registry-token-$$-$RANDOM

# shellcheck disable=SC2329 # called by the EXIT trap
cleanup() {
  docker compose -p routevpn down -v --remove-orphans >/dev/null 2>&1 || true
  # Files the server created belong to its users: remove them from inside.
  docker exec "$srv" rm -rf "$work" >/dev/null 2>&1 || true
  docker rm -f "$srv" "$reg" >/dev/null 2>&1 || true
  rm -rf "$work" 2>/dev/null || true
}
trap cleanup EXIT

check() { # description, command...
  local what=$1
  shift
  results=$((results + 1))
  if "$@"; then echo "  ok   $what"; else echo "  FAIL $what"; fail=1; fi
}
on_srv() { docker exec "$srv" "$@"; }

# --- Registry and releases ----------------------------------------------------
echo "deploy-test: registry and test releases"
docker run -d --name "$reg" -p 127.0.0.1:5000:5000 "$REGISTRY_IMAGE" >/dev/null
for _ in $(seq 1 30); do curl -fsS http://127.0.0.1:5000/v2/ >/dev/null 2>&1 && break; sleep 1; done
repo_core=localhost:5000/routevpn-core
# push SOURCE TARGET: prints TARGET's repository@digest.
push() {
  docker tag "$1" "$2" >/dev/null
  docker push -q "$2" >/dev/null
  docker image inspect "$2" --format '{{join .RepoDigests "\n"}}' | grep "^${2%:*}@" | head -n 1
}
derive() { # SOURCE TAG [Dockerfile lines]: an image that differs from SOURCE
  local d
  d=$(mktemp -d "$work/build.XXXXXX")
  printf 'FROM %s AS src\nFROM %s\nLABEL org.routevpn.test=%s\n%s\n' "$1" "$1" "$2" "${3:-}" >"$d/Dockerfile"
  docker build -q -t "rvdt-$2:$$" "$d" >/dev/null
  echo "rvdt-$2:$$"
}
core1=$(push "$core_src" "$repo_core:v0.0.1")
web1=$(push "$web_src" "$repo_core-web:v0.0.1")
core2=$(push "$(derive "$core_src" core2)" "$repo_core:v0.0.2")
web2=$(push "$(derive "$web_src" web2)" "$repo_core-web:v0.0.2")
# v0.0.3's API is not the API: it exits at once, so it never becomes healthy.
core3=$(push "$(derive "$core_src" core3 'COPY --from=src /app/migrate /app/api')" "$repo_core:v0.0.3")

# --- Inputs the operator brings ----------------------------------------------
echo "deploy-test: PKI, Origin Certificate, CI key"
mkdir -p "$work/pki" "$work/cf"
docker run --rm --network none --user 0:0 -v "$work/pki:/pki" "$core_src" /app/admin pki init-root --out /pki/root --name "Test Root" >/dev/null
docker run --rm --network none --user 0:0 -v "$work/pki:/pki" "$core_src" /app/admin pki issue-intermediate --root-dir /pki/root --out /pki/issuing --name "Test Issuing" >/dev/null
docker run --rm --network none --user 0:0 -v "$work/pki:/pki" "$core_src" /app/admin pki issue-server --ca-dir /pki/issuing --out /pki/nodegw --dns nodegw.example.test >/dev/null
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj /CN=app.example.test \
  -addext subjectAltName=DNS:app.example.test,DNS:api.example.test -keyout "$work/origin.key" -out "$work/origin.crt" 2>/dev/null
# "Cloudflare's" ranges: documentation ranges and the private ranges Docker
# networks use, so a peer on the edge network counts as Cloudflare.
printf '%s\n' 192.0.2.0/24 198.51.100.0/24 203.0.113.0/24 172.16.0.0/12 10.0.0.0/8 192.168.0.0/16 >"$work/cf/ips-v4"
printf '%s\n' 2001:db8::/48 2001:db8:1::/48 2001:db8:2::/48 >"$work/cf/ips-v6"

server_image=${DEPLOY_TEST_SERVER_IMAGE:-}
if [ -z "$server_image" ]; then
  server_image=rvdt-server:$$
  docker build -q -t "$server_image" -f tests/deploy/server.Dockerfile tests/deploy >/dev/null
fi
compose_plugin=$(docker info --format '{{range .ClientInfo.Plugins}}{{if eq .Name "compose"}}{{.Path}}{{end}}{{end}}')
[ -n "$compose_plugin" ] || { echo "deploy-test: no docker compose plugin" >&2; exit 1; }
# Copies under $work, not this machine's paths: when this script runs in a
# container that uses the host's Docker (CI), bind mounts resolve on the host,
# which shares only $work (TMPDIR) and the checkout.
mkdir -p "$work/bin"
cp "$(command -v docker)" "$work/bin/docker"
cp "$compose_plugin" "$work/bin/docker-compose"
docker run -d --name "$srv" \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$work/bin/docker:/usr/bin/docker:ro" \
  -v "$work/bin/docker-compose:/usr/libexec/docker/cli-plugins/docker-compose:ro" \
  -v "$work:$work" -v "$repo:/src:ro" "$server_image" >/dev/null
# The socket's group as the server sees it: the host's socket, which this
# machine may not have (CI reaches the host's Docker without it).
sock_gid=$(on_srv stat -c %g /var/run/docker.sock)
on_srv groupadd -g "$sock_gid" docker 2>/dev/null ||
  on_srv groupmod -g "$sock_gid" docker
on_srv ssh-keygen -q -t ed25519 -N '' -C test-ci -f "$work/ci_key"
on_srv sh -c "echo \"127.0.0.1 \$(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)\" > $work/known_hosts"

# --- Bootstrap ----------------------------------------------------------------
echo "deploy-test: bootstrap"
bootstrap() {
  docker exec -e ROUTEVPN_ETC_DIR="$etc" -e ROUTEVPN_BASE_DIR="$base" -e ROUTEVPN_BACKUP_DIR="$backups" "$srv" \
    /src/scripts/bootstrap-server.sh --non-interactive --app-domain app.example.test \
    --api-domain api.example.test --gateway nodegw.example.test \
    --smtp-host smtp.example.test --smtp-from 'RouteVPN <no-reply@example.test>' \
    --origin-cert "$work/origin.crt" --origin-key "$work/origin.key" --pki-dir "$work/pki" \
    --ci-pubkey "$work/ci_key.pub"
}
bootstrap >"$work/bootstrap1.log" 2>&1 || { cat "$work/bootstrap1.log"; exit 1; }
mode() { on_srv stat -c '%a %U:%G' "$1"; }
check ".env is 0640 root:deploy" [ "$(mode "$etc/.env")" = "640 root:deploy" ]
check ".env names the two hosts; PUBLIC_URL is the API's" bash -c \
  "docker exec $srv grep -c -x -e APP_HOST=app.example.test -e API_HOST=api.example.test -e PUBLIC_URL=https://api.example.test $etc/.env | grep -qx 3"
check "the JWT key is 0400 for the container user" [ "$(on_srv stat -c '%a %u' "$etc/secrets/jwt_private_key.pem")" = "400 65532" ]
check "the issuing CA key is 0400 for the container user" [ "$(on_srv stat -c '%a %u' "$etc/secrets/pki/issuing/issuing.key")" = "400 65532" ]
check "the Origin key is 0640, group 101" [ "$(on_srv stat -c '%a %g' "$etc/certs/privkey.pem")" = "640 101" ]
check "the root CA key was not copied" bash -c "! docker exec $srv find $etc -name root.key | grep -q ."
check "the bootstrap warned about the root key next to the PKI" grep -q 'root.key exists: it is NOT copied' "$work/bootstrap1.log"
check ".env holds no placeholder" bash -c "! docker exec $srv grep -q change-me $etc/.env"
check "the CI key may run only the deploy command" on_srv grep -q '^restrict,command="ROUTEVPN_BASE_DIR=.* ROUTEVPN_ETC_DIR=.*/usr/local/bin/routevpn-deploy" ssh-ed25519 ' /var/lib/routevpn-deploy/.ssh/authorized_keys
sum_before=$(on_srv sha256sum "$etc/.env" "$etc/secrets/jwt_private_key.pem" "$etc/deploy.conf")
bootstrap >"$work/bootstrap2.log" 2>&1 || { cat "$work/bootstrap2.log"; exit 1; }
check "a second bootstrap changes nothing" [ "$sum_before" = "$(on_srv sha256sum "$etc/.env" "$etc/secrets/jwt_private_key.pem" "$etc/deploy.conf")" ]
check "a second bootstrap adds no second key line" [ "$(on_srv grep -c ssh-ed25519 /var/lib/routevpn-deploy/.ssh/authorized_keys)" = 1 ]
# The test registry, "Cloudflare's" lists, a short stack (no observability
# profile) and room for two releases.
on_srv sed -i -e "s|^COMPOSE_PROFILES=.*|COMPOSE_PROFILES=|" -e "s|^KEEP_RELEASES=.*|KEEP_RELEASES=2|" \
  -e "s|^CLOUDFLARE_IPS_V4_URL=.*|CLOUDFLARE_IPS_V4_URL=file://$work/cf/ips-v4|" \
  -e "s|^CLOUDFLARE_IPS_V6_URL=.*|CLOUDFLARE_IPS_V6_URL=file://$work/cf/ips-v6|" "$etc/deploy.conf"
on_srv sh -c "echo IMAGE_REPO=$repo_core >> $etc/deploy.conf"

# --- Requests -----------------------------------------------------------------
# The bundle, as the deploy job's git archive builds it (from the working
# tree here, so uncommitted changes are tested).
git ls-files -co --exclude-standard -- compose.yaml deployments configs scripts certs |
  tar -czf "$work/bundle.tgz" --owner=0 --group=0 -T -
ssh_srv() { # [command]: ssh to the server as the CI does
  docker exec -i "$srv" ssh -T -p 22 -i "$work/ci_key" -o IdentitiesOnly=yes -o BatchMode=yes \
    -o StrictHostKeyChecking=yes -o UserKnownHostsFile="$work/known_hosts" deploy@127.0.0.1 "$@"
}
# request TAG CORE WEB [BUNDLE] [TOKEN] [SHA]
request() {
  local bundle=${4:-$work/bundle.tgz} tok=${5:--} sha
  sha=${6:-$(sha256sum "$bundle" | cut -d' ' -f1)}
  printf 'routevpn-deploy 1\ntag %s\ncore %s\nweb %s\nregistry-user %s\nregistry-token %s\nbundle %s %s\n' \
    "$1" "$2" "$3" test "$tok" "$(stat -c %s "$bundle")" "$sha"
  cat "$bundle"
}
deploy() { # LOG TAG CORE WEB [BUNDLE] [TOKEN] [SHA]
  local log=$work/$1.log
  shift
  request "$@" | ssh_srv deploy >"$log" 2>&1
}
releases() { on_srv find "$base/releases" -mindepth 1 -maxdepth 1 -name 'v*' | wc -l; }
# shellcheck disable=SC2329 # used through check
running() { # SERVICE: the image its container runs
  docker inspect -f '{{.Config.Image}}' "$(docker compose -p routevpn ps -q "$1")"
}
# shellcheck disable=SC2329 # used through check
stack_runs() { # CORE WEB
  [ "$(running api)" = "$1" ] && [ "$(running worker)" = "$1" ] && [ "$(running nodegw)" = "$1" ] && [ "$(running nginx)" = "$2" ]
}

# The checks below run some steps in "bash -c".
export -f deploy request ssh_srv
export work srv

echo "deploy-test: forced command"
check "another command is refused" bash -c "! ssh_out=\$(docker exec $srv ssh -T -i $work/ci_key -o BatchMode=yes -o UserKnownHostsFile=$work/known_hosts deploy@127.0.0.1 id 2>&1) && grep -q 'may only deploy' <<<\"\$ssh_out\""
check "status before the first deploy" bash -c "[ \"\$(docker exec $srv ssh -T -i $work/ci_key -o BatchMode=yes -o UserKnownHostsFile=$work/known_hosts deploy@127.0.0.1 status)\" = 'nothing deployed yet' ]"
check "no port forwarding" bash -c "! fwd=\$(docker exec $srv ssh -i $work/ci_key -o BatchMode=yes -o UserKnownHostsFile=$work/known_hosts -W 127.0.0.1:22 deploy@127.0.0.1 </dev/null 2>&1) && grep -qi 'prohibited' <<<\"\$fwd\""

echo "deploy-test: bad requests change nothing"
zeros=$(printf '0%.0s' $(seq 1 64))
zero=sha256:$zeros
check "another repository is refused" bash -c "! deploy bad-repo v0.0.1 ghcr.io/someone/else@$zero $web1 && grep -q 'core: not' $work/bad-repo.log"
check "a tag reference is refused" bash -c "! deploy bad-ref v0.0.1 $repo_core:v0.0.1 $web1 && grep -q 'core: not' $work/bad-ref.log"
check "a bad tag is refused" bash -c "! deploy bad-tag 'v1;id' $core1 $web1 && grep -q 'bad tag' $work/bad-tag.log"
check "a checksum mismatch is refused" bash -c "! deploy bad-sum v0.0.1 $core1 $web1 $work/bundle.tgz - $zeros && grep -q 'checksum mismatch' $work/bad-sum.log"
mkdir -p "$work/evil/configs"
ln -s /etc/passwd "$work/evil/configs/link"
tar -czf "$work/evil-link.tgz" -C "$work/evil" configs
check "a bundle with a link is refused" bash -c "! deploy bad-link v0.0.1 $core1 $web1 $work/evil-link.tgz && grep -q 'links or special files' $work/bad-link.log"
rm "$work/evil/configs/link"
echo x >"$work/evil/evil.txt"
tar -czf "$work/evil-path.tgz" -C "$work/evil" configs evil.txt
check "a bundle with other paths is refused" bash -c "! deploy bad-path v0.0.1 $core1 $web1 $work/evil-path.tgz && grep -q 'unexpected path' $work/bad-path.log"
check "nothing was unpacked" [ "$(releases)" = 0 ]
check "nothing is running" [ -z "$(docker ps -q --filter label=com.docker.compose.project=routevpn)" ]

echo "deploy-test: first deploy (v0.0.1)"
if deploy first v0.0.1 "$core1" "$web1" "$work/bundle.tgz" "$token"; then
  check "v0.0.1 deployed" true
else
  check "v0.0.1 deployed" false
  cat "$work/first.log"
fi
check "the stack runs v0.0.1's images" stack_runs "$core1" "$web1"
check "status reports v0.0.1" bash -c "ssh_srv status </dev/null | grep -qx 'tag v0.0.1'"
check "current points at the release" on_srv test -f "$base/current/compose.yaml"
check "the release has Cloudflare's ranges" on_srv grep -q '^set_real_ip_from 172.16.0.0/12;' "$base/current/configs/nginx/cloudflare-realip.conf"
edge_get() { # Host header: prints "<curl exit> <http code>"
  local code rc=0
  code=$(docker run --rm --network routevpn_edge "$CURL_IMAGE" -s -o /dev/null -w '%{http_code}' -H "Host: $1" http://nginx:8080/) || rc=$?
  echo "$rc $code"
}
check "the edge answers a Cloudflare peer for the app host" [ "$(edge_get app.example.test)" = "0 308" ]
check "the edge answers a Cloudflare peer for the api host" [ "$(edge_get api.example.test)" = "0 308" ]
check "the edge closes another name" [ "$(edge_get other.example.test)" = "52 000" ]
check "first deploy: no backup" bash -c "[ -z \"\$(docker exec $srv find $backups -name '*.dump')\" ]"

echo "deploy-test: upgrade (v0.0.2)"
deploy second v0.0.2 "$core2" "$web2" || cat "$work/second.log"
check "the stack runs v0.0.2's images" stack_runs "$core2" "$web2"
check "the upgrade made a backup" bash -c "docker exec $srv find $backups -name '*.dump' | grep -q ."

echo "deploy-test: lock"
docker exec -d "$srv" flock "$base/state/deploy.lock" sleep 60
sleep 1
check "a second deploy waits for nobody" bash -c "! deploy locked v0.0.2 $core2 $web2 && grep -q 'another deploy is running' $work/locked.log"
on_srv pkill -f 'sleep 60' || true

echo "deploy-test: a broken release rolls back (v0.0.3)"
check "the deploy of v0.0.3 fails" bash -c "! deploy broken v0.0.3 $core3 $web2"
check "it reports the rollback" grep -q 'v0.0.2 is running again' "$work/broken.log"
check "the stack runs v0.0.2 again" stack_runs "$core2" "$web2"
check "status still reports v0.0.2" bash -c "ssh_srv status </dev/null | grep -qx 'tag v0.0.2'"
check "the log records it" on_srv grep -q ' v0.0.3 rolled-back ' "$base/state/deploys.log"

echo "deploy-test: redeploy and pruning"
deploy again v0.0.2 "$core2" "$web2" || cat "$work/again.log"
check "the redeploy works" grep -q 'deployed v0.0.2' "$work/again.log"
check "two releases are kept" [ "$(releases)" = 2 ]

echo "deploy-test: the registry token"
check "the token is in no output" bash -c "! grep -rqF -- '$token' $work/*.log"
check "the token is in no file of the server" bash -c "! docker exec $srv grep -rqsF -- '$token' $etc $base $backups /var/lib/routevpn-deploy /root"

echo "deploy-test: $results checks, $([ "$fail" = 0 ] && echo all passed || echo FAILED)"
exit "$fail"
