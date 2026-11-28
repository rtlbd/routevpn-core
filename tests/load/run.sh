#!/usr/bin/env bash
# Runs the RouteVPN load test against a running compose stack
# (docs/testing/load-testing.md). Test tooling: never run it against
# production — it creates customers, nodes and a superadmin's 2FA.
#
#   LOAD_TEST_NOT_PRODUCTION=yes LOAD_ADMIN_EMAIL=... LOAD_ADMIN_PASSWORD=... tests/load/run.sh [out-dir]
#
# The access tokens prepared in setup last 15 minutes: keep DURATION at 12m or
# less.
#
# Environment:
#   COMPOSE_PROJECT_NAME   the stack's project (default routevpn)
#   ROUTEVPN_IMAGE         image to run the harness in (default routevpn-core:dev)
#   LOAD_USERS, LOAD_NODES customers and nodes to prepare (200, 4)
#   DURATION, READ_RATE, AUTH_RATE   k6 settings (3m, 40/s, 3/s)
#   LOAD_NODEGW_ADDR       gateway address for the agents (default nodegw:9443;
#                          nodegw-lb:9443 with compose.ha.yaml)
#   K6_IMAGE               default grafana/k6:1.4.2 (pinned by digest)
set -euo pipefail

cd "$(dirname "$0")/../.."
project=${COMPOSE_PROJECT_NAME:-routevpn}
image=${ROUTEVPN_IMAGE:-routevpn-core:dev}
k6_image=${K6_IMAGE:-grafana/k6:1.4.2@sha256:3656673de3f30424e8ebcfa46acd9558d83b6a43612d0f668ffeac953950c6c7}
out=$(realpath "${1:-$(mktemp -d)}")
umask 077
mkdir -p "$out"
: "${LOAD_TEST_NOT_PRODUCTION:?set LOAD_TEST_NOT_PRODUCTION=yes to confirm the target is a disposable test stack}"
: "${LOAD_ADMIN_EMAIL:?set LOAD_ADMIN_EMAIL (a superadmin created with the admin CLI)}"
: "${LOAD_ADMIN_PASSWORD:?set LOAD_ADMIN_PASSWORD}"
# The containers run as the invoking user, so the output directory stays
# private to it, and the harness binary lives in a separate directory that
# is mounted read-only.
uid="$(id -u):$(id -g)"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
echo "load: building the harness"
CGO_ENABLED=0 go build -o "$bin/harness" ./tests/load/harness
chmod 755 "$bin" "$bin/harness"
cp secrets/pki/root/root.crt "$out/ca.crt"

# run_harness NAME NETWORK... -- ARGS: one container on several networks.
run_harness() {
  local name=$1; shift
  local nets=()
  while [ "$1" != "--" ]; do nets+=("$1"); shift; done
  shift
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker create --name "$name" --user "$uid" --network "${project}_${nets[0]}" -v "$out:/load" -v "$bin:/bin-load:ro" \
    -e LOAD_TEST_NOT_PRODUCTION -e LOAD_ADMIN_EMAIL -e LOAD_ADMIN_PASSWORD -e LOAD_NODE_CA_FILE=/load/ca.crt -e LOAD_NODEGW_ADDR \
    --entrypoint /bin-load/harness "$image" "$@" >/dev/null
  for n in "${nets[@]:1}"; do docker network connect "${project}_${n}" "$name"; done
}

echo "load: preparing ${LOAD_USERS:-200} customers and ${LOAD_NODES:-4} nodes"
run_harness rv-load-prepare edge egress -- prepare -state /load/state.json -users "${LOAD_USERS:-200}" -nodes "${LOAD_NODES:-4}"
docker start -a rv-load-prepare
docker rm rv-load-prepare >/dev/null

echo "load: starting the node agents"
run_harness rv-load-agents edge agents -- agents -state /load/state.json -usage-interval 10s
docker start rv-load-agents >/dev/null
trap 'docker stop -t 10 rv-load-agents >/dev/null 2>&1 || true; docker logs rv-load-agents > "$out/agents.log" 2>&1 || true; docker rm -f rv-load-agents >/dev/null 2>&1 || true; rm -rf "$bin"' EXIT
for _ in $(seq 1 60); do
  grep -q "agents connected and enabled" <(docker logs rv-load-agents 2>&1) && break
  sleep 1
done
grep -q "agents connected and enabled" <(docker logs rv-load-agents 2>&1) || { docker logs rv-load-agents; exit 1; }
sleep 6 # one heartbeat after enabling, so every node is eligible

echo "load: running k6 (results in $out)"
start=$(date -u +%s)
status=0
# Same uid as the harness: state.json is private to it (mode 600).
docker run --rm --user "$uid" --network "${project}_edge" -v "$out:/load" -v "$PWD/tests/load:/scripts:ro" \
  -e STATE=/load/state.json -e API=http://api:8080 -e DURATION -e READ_RATE -e AUTH_RATE \
  "$k6_image" run --summary-export /load/summary.json /scripts/scenarios.js > "$out/k6.txt" 2>&1 || status=$?
end=$(date -u +%s)
echo "$start $end" > "$out/window"
tail -n 60 "$out/k6.txt"
echo "load: k6 exit status $status (window $start-$end)"
exit "$status"
