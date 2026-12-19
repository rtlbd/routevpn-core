#!/usr/bin/env bash
# `make up` and `make agent-release` with a stand-in `docker` (no Docker, no
# network): the ghcr.io login from GHCR_USER and GHCR_TOKEN in the env file
# (the token on stdin only, never in an argument or in make's output), its
# order before the pull, and the Agent release from AGENT_RELEASE_IMAGE
# (checked against SHA256SUMS, updated in place, before the migration).
#
#   make test-make-up
set -euo pipefail

cd "$(dirname "$0")/../.."
repo=$PWD
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
fail=0

check() { # description, command...
  local what=$1
  shift
  if "$@"; then echo "  ok   $what"; else echo "  FAIL $what"; fail=1; fi
}

# Not a GitHub token's shape, so secret scanners have nothing to flag.
token='test-only-registry-token-0123456789'
img=ghcr.io/rtlbd/routevpn-agent-release:v0.1.2

# --- the stand-in docker --------------------------------------------------
mkdir -p "$work/bin" "$work/fixture"
cat >"$work/bin/docker" <<'SHIM'
#!/usr/bin/env bash
# Records every call (arguments only) in $SHIM_LOG; stdin of `login` in
# $SHIM_LOGIN. The image's /agent-release is $SHIM_FIXTURE.
printf '%s\n' "$*" >>"$SHIM_LOG"
case $1 in
  login) cat >"$SHIM_LOGIN"; [ "${SHIM_LOGIN_FAIL:-0}" = 1 ] && exit 1; exit 0 ;;
  compose)
    for a in "$@"; do last=$a; done
    case "$*" in
      *"config --images"*) printf '%s\n' ghcr.io/rtlbd/routevpn-core:v9 ghcr.io/rtlbd/routevpn-core-web:v9 ;;
    esac
    exit 0 ;;
  image) exit 0 ;;
  pull) exit 0 ;;
  create) echo cid0; exit 0 ;;
  cp) src=${2#cid0:}; [ "$src" = /agent-release/. ] || exit 1; cp -R "$SHIM_FIXTURE/." "$3"; exit 0 ;;
  rm) exit 0 ;;
esac
exit 0
SHIM
chmod +x "$work/bin/docker"

release() { # version: a release-files image's content
  printf '#!/bin/sh\necho install %s\n' "$1" >"$work/fixture/install.sh"
  printf '[Unit]\nDescription=agent %s\n' "$1" >"$work/fixture/routevpn-agent.service"
  printf 'amd64 %s' "$1" >"$work/fixture/routevpn-agent-linux-amd64"
  printf 'arm64 %s' "$1" >"$work/fixture/routevpn-agent-linux-arm64"
  (cd "$work/fixture" && sha256sum routevpn-agent-linux-amd64 routevpn-agent-linux-arm64 install.sh routevpn-agent.service >SHA256SUMS)
  printf '%s\n' "$1" >"$work/fixture/VERSION"
}

# A host deployed by CI: PROD_DIR is the release link (here: this checkout's
# scripts), and its pull policy is "missing". Elsewhere PROD_DIR is the checkout.
run() { # target, env file, extra make args...
  local target=$1 envf=$2
  shift 2
  : >"$work/docker.log"
  rm -f "$work/login.stdin"
  PATH="$work/bin:$PATH" SHIM_LOG="$work/docker.log" SHIM_LOGIN="$work/login.stdin" SHIM_FIXTURE="$work/fixture" \
    make -s --no-print-directory -C "$repo" "$target" PROD_ENV_FILE="$envf" \
    PROD_RELEASE_LINK="$work/no-release" PROD_IMAGES_FILE="$work/no-images" "$@" >"$work/out" 2>&1
}
line() { grep -n -m1 -- "$1" "$work/docker.log" | cut -d: -f1; }

ar=$work/agent-release
release v0.1.2

echo "== token and user in the env file (quoted, as people write them)"
cat >"$work/env1" <<EOF
APP_ENV=production
GHCR_USER=someone
GHCR_TOKEN="$token"
AGENT_RELEASE_IMAGE=$img
AGENT_RELEASE_DIR=$ar
EOF
run up "$work/env1" && rc=0 || rc=$?
check "make up succeeds" [ "$rc" = 0 ]
check "docker login ghcr.io -u someone --password-stdin" grep -qx 'login ghcr.io -u someone --password-stdin' "$work/docker.log"
check "the token reaches docker login on stdin, unquoted and whole" [ "$(cat "$work/login.stdin")" = "$token" ]
check "the token is in no docker argument" bash -c "! grep -q '$token' '$work/docker.log'"
check "the token is not in make's output" bash -c "! grep -q '$token' '$work/out'"
check "the token is not in make -n" bash -c "! make -n -C '$repo' up PROD_ENV_FILE='$work/env1' PROD_RELEASE_LINK='$work/no-release' 2>&1 | grep -q '$token'"
check "login before the pull" [ "$(line '^login')" -lt "$(line 'compose.* pull --policy always')" ]
check "the Agent release image is pulled" grep -qx "pull -q $img" "$work/docker.log"
check "the Agent release before the migration" [ "$(line "^create $img")" -lt "$(line 'compose.* run --rm --pull never migrate')" ]
check "the migration before up" [ "$(line 'compose.* run --rm --pull never migrate')" -lt "$(line 'compose.* up -d --no-build')" ]
check "without the grafana profile, Grafana's container is removed after up (ADR-0047)" \
  [ "$(line 'compose.* up -d --no-build')" -lt "$(line 'compose.* rm -sf grafana$')" ]
for f in SHA256SUMS VERSION install.sh routevpn-agent.service routevpn-agent-linux-amd64 routevpn-agent-linux-arm64; do
  check "agent-release/$f is the image's" cmp -s "$work/fixture/$f" "$ar/$f"
done
check "files are 0644" [ "$(stat -c %a "$ar/install.sh")" = 644 ]
check "no temporary files left" bash -c "[ -z \"\$(ls -A '$ar' | grep '^\\.')\" ] && ! ls -d '$work'/.agent-release.* 2>/dev/null"
check "says which release" grep -q "agent-release: Agent v0.1.2 from $img is in $ar" "$work/out"

echo "== a new release: updated in place (the API's bind mount keeps the folder)"
inode=$(stat -c %i "$ar")
release v0.1.3
run agent-release "$work/env1" && rc=0 || rc=$?
check "make agent-release succeeds" [ "$rc" = 0 ]
check "the folder is the same one" [ "$(stat -c %i "$ar")" = "$inode" ]
check "VERSION is v0.1.3" [ "$(cat "$ar/VERSION")" = v0.1.3 ]
check "the binaries are the new ones" cmp -s "$work/fixture/routevpn-agent-linux-amd64" "$ar/routevpn-agent-linux-amd64"
check "make agent-release starts nothing" bash -c "! grep -qE 'compose.* (up|run|pull)' '$work/docker.log'"
run agent-release "$work/env1"
check "unchanged: says so" grep -q "already that of $img" "$work/out"

echo "== a file that does not match SHA256SUMS: nothing changes, nothing starts"
cp "$ar/install.sh" "$work/install.before"
echo tampered >>"$work/fixture/install.sh"
run up "$work/env1" && rc=0 || rc=$?
check "make up fails" [ "$rc" != 0 ]
check "names the mismatch" grep -q "do not match its SHA256SUMS" "$work/out"
check "agent-release/install.sh is unchanged" cmp -s "$work/install.before" "$ar/install.sh"
check "no migration, no up" bash -c "! grep -qE 'compose.* (run|up) ' '$work/docker.log'"
release v0.1.3

echo "== GHCR_TOKEN without GHCR_USER"
grep -v '^GHCR_USER=' "$work/env1" >"$work/env2"
run up "$work/env2" && rc=0 || rc=$?
check "make up fails" [ "$rc" != 0 ]
check "asks for GHCR_USER" grep -q "set GHCR_USER too" "$work/out"
check "no login, no pull" bash -c "! grep -qE '^(login|pull)|compose.* pull' '$work/docker.log'"

echo "== the login fails"
SHIM_LOGIN_FAIL=1 run up "$work/env1" && rc=0 || rc=$?
check "make up fails" [ "$rc" != 0 ]
check "says the login failed, without the token" bash -c "grep -q 'docker login ghcr.io failed for someone' '$work/out' && ! grep -q '$token' '$work/out'"
check "no pull" bash -c "! grep -q 'compose.* pull' '$work/docker.log'"

echo "== the token in a file (GHCR_TOKEN_FILE)"
printf '%s\n' "$token" >"$work/ghcr_token"
chmod 0400 "$work/ghcr_token"
grep -v '^GHCR_TOKEN=' "$work/env1" >"$work/env3"
echo "GHCR_TOKEN_FILE=$work/ghcr_token" >>"$work/env3"
run up "$work/env3" && rc=0 || rc=$?
check "make up succeeds" [ "$rc" = 0 ]
check "the file's token reaches docker login, without the newline" [ "$(cat "$work/login.stdin")" = "$token" ]

echo "== no token: the host's own docker login, and no AGENT_RELEASE_IMAGE"
printf 'APP_ENV=production\nAGENT_RELEASE_DIR=%s\n' "$work/other" >"$work/env4"
run up "$work/env4" && rc=0 || rc=$?
check "make up succeeds" [ "$rc" = 0 ]
check "no docker login" bash -c "! grep -q '^login' '$work/docker.log'"
check "says AGENT_RELEASE_IMAGE is not set" grep -q "AGENT_RELEASE_IMAGE is not set" "$work/out"
check "AGENT_RELEASE_DIR is left alone" [ ! -e "$work/other" ]

echo "== the grafana profile: Grafana is kept"
printf 'APP_ENV=production\nCOMPOSE_PROFILES=observability,grafana\nAGENT_RELEASE_DIR=%s\n' "$work/other" >"$work/env7"
run up "$work/env7" && rc=0 || rc=$?
check "make up succeeds" [ "$rc" = 0 ]
check "Grafana's container is not removed" bash -c "! grep -q 'rm -sf grafana' '$work/docker.log'"

echo "== a CI-deployed host: PROD_DIR is the release link, the pull policy is missing"
mkdir -p "$work/release"
ln -s "$repo/scripts" "$work/release/scripts"
printf 'APP_ENV=production\nAGENT_RELEASE_IMAGE=%s\nAGENT_RELEASE_DIR=./shared-agent\n' "$img" >"$work/env5"
: >"$work/docker.log"
PATH="$work/bin:$PATH" SHIM_LOG="$work/docker.log" SHIM_LOGIN="$work/login.stdin" SHIM_FIXTURE="$work/fixture" \
  make -s --no-print-directory -C "$repo" agent-release PROD_ENV_FILE="$work/env5" \
  PROD_RELEASE_LINK="$work/release" PROD_IMAGES_FILE="$work/no-images" >"$work/out" 2>&1 && rc=0 || rc=$?
check "make agent-release succeeds" [ "$rc" = 0 ]
check "a relative AGENT_RELEASE_DIR is under the release link" [ -f "$work/release/shared-agent/VERSION" ]
check "the image is on the host: not pulled again" bash -c "! grep -q '^pull' '$work/docker.log'"

echo "== a value that is not an image reference"
printf 'APP_ENV=production\nAGENT_RELEASE_IMAGE=--help\nAGENT_RELEASE_DIR=%s\n' "$ar" >"$work/env6"
run agent-release "$work/env6" && rc=0 || rc=$?
check "refused" bash -c "[ $rc != 0 ] && grep -q 'is not an image reference' '$work/out'"
check "nothing is pulled or created" bash -c "! grep -qE '^(pull|create)' '$work/docker.log'"

if [ "$fail" != 0 ]; then
  echo "test-make-up: FAILED"
  sed 's/^/  out: /' "$work/out"
  exit 1
fi
echo "test-make-up: ok"
