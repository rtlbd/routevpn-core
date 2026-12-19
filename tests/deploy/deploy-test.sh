#!/usr/bin/env bash
# The CI deploy (ADR-0037), end to end on one Docker host:
# scripts/bootstrap-server.sh prepares a stand-in server (a container with
# sshd that drives this host's Docker), and requests built the way the
# release workflow's deploy job builds them go over SSH to the forced
# command, scripts/deploy-remote.sh. Images come from a local registry.
#
#   make test-deploy [DEPLOY_TEST_CORE=routevpn-core:dev DEPLOY_TEST_WEB=routevpn-web:dev]
#
# Checks: the bootstrap's files and modes, the backup units with their
# drop-ins and backup.env, a rerun changes nothing, a first installation
# enables the timers when systemd runs and a rerun leaves a disabled one
# disabled, what the closing list says about a .env of an earlier release,
# about older dumps and about an open offsite.env, a refused alert address,
# the key runs nothing but the deploy command, bad requests change nothing,
# a first deploy and an upgrade (with its encrypted backup), the
# backup jobs and what a restore starts with backup.env, the gateway
# certificate's renewal and an expired one, Alertmanager without the relay's
# password, the lock, a broken release rolls back, a failed migration, old
# releases are pruned, and the registry token is never written or printed.
# It runs the production stack
# (project "routevpn", host ports 80, 443 and 9443) and refuses to start if
# that project or its volumes exist.
#
# systemd is not PID 1 in the stand-in server: the units are checked as
# files, their commands are run the way systemd would start them, and a
# stand-in systemctl records what the bootstrap asks for. That the timers
# fire is not tested here.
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
sysd=$work/systemd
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
# v0.0.4's migrate is not migrate: the admin CLI knows no "up" and fails.
core4=$(push "$(derive "$core_src" core4 'COPY --from=src /app/admin /app/migrate')" "$repo_core:v0.0.4")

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
# The recipient of the backups. Its key, made here for this run, plays the
# one an operator keeps off the host.
on_srv age-keygen -o "$work/age.key" 2>/dev/null
recipient=$(on_srv age-keygen -y "$work/age.key")

# --- Bootstrap ----------------------------------------------------------------
echo "deploy-test: bootstrap"
bootstrap() {
  docker exec -e ROUTEVPN_ETC_DIR="$etc" -e ROUTEVPN_BASE_DIR="$base" -e ROUTEVPN_BACKUP_DIR="$backups" \
    -e ROUTEVPN_SYSTEMD_DIR="$sysd" "$srv" \
    /src/scripts/bootstrap-server.sh --non-interactive --app-domain app.example.test \
    --api-domain api.example.test --gateway nodegw.example.test \
    --smtp-host smtp.example.test --smtp-from 'RouteVPN <no-reply@example.test>' \
    --alert-email alerts@example.test --backup-recipient "$recipient" \
    --origin-cert "$work/origin.crt" --origin-key "$work/origin.key" --pki-dir "$work/pki" \
    --ci-pubkey "$work/ci_key.pub" "$@"
}
# A value that Alertmanager's entrypoint would refuse at the first deploy
# (configs/alertmanager/entrypoint.sh) is refused before anything is written.
if bootstrap --alert-email 'a{{b@example.test' >"$work/bootstrap0.log" 2>&1; then refused=0; else refused=1; fi
check "an alert address with {{ is refused" [ "$refused" = 1 ]
check "with the reason" grep -qF -- '--alert-email must not contain {{' "$work/bootstrap0.log"
check "and nothing is written" on_srv test ! -e "$etc"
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
check ".env keeps a saved configuration for 720h" on_srv grep -qx 'VPN_PEER_IDLE_TTL=720h' "$etc/.env"
check ".env names who receives the alerts" on_srv grep -qxF "ALERT_EMAIL_TO='alerts@example.test'" "$etc/.env"

# The scheduled backups (docs/operations/backup-restore.md).
# shellcheck disable=SC2329 # used through check
units_installed() { # the units of deployments/systemd, byte for byte
  local u n=0
  for u in deployments/systemd/routevpn-*.service deployments/systemd/routevpn-*.timer; do
    on_srv cmp -s "/src/$u" "$sysd/${u##*/}" || return 1
    n=$((n + 1))
  done
  [ "$n" = 14 ]
}
# shellcheck disable=SC2329 # used through check
dropins_installed() { # each job runs in the running release, once there is one
  local u d n=0
  for u in deployments/systemd/routevpn-*.service; do
    d=$sysd/${u##*/}.d/10-routevpn-release.conf
    on_srv grep -qx "WorkingDirectory=$base/current" "$d" || return 1
    on_srv grep -qx "ConditionPathExists=$base/current/compose.yaml" "$d" || return 1
    n=$((n + 1))
  done
  [ "$n" = 7 ]
}
compose_args="--env-file $etc/.env --env-file $base/state/images.env -f compose.yaml -f deployments/compose.production.yaml"
check "/etc/routevpn is 0755 root:root" [ "$(mode "$etc")" = "755 root:root" ]
check "backup.env is 0644 root:root" [ "$(mode "$etc/backup.env")" = "644 root:root" ]
check "backup.env carries the deploy's Compose arguments" on_srv grep -qxF "COMPOSE_FILES=\"$compose_args\"" "$etc/backup.env"
check "backup.env names the recipient" on_srv grep -qxF "BACKUP_AGE_RECIPIENT=\"$recipient\"" "$etc/backup.env"
check "backup.env keeps the dumps for 14 days" on_srv grep -qx 'BACKUP_KEEP_DAYS=14' "$etc/backup.env"
check "the dump directory is 0700 deploy:deploy" [ "$(mode "$backups")" = "700 deploy:deploy" ]
check "the fourteen backup units are installed as the release has them" units_installed
check "each job's drop-in points it at the running release" dropins_installed
check "without systemd: nothing is scheduled, and the command that does it" grep -q \
  'no backup is scheduled; on a host with systemd: systemctl daemon-reload && systemctl enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer routevpn-backup.timer routevpn-backup-runner.timer$' "$work/bootstrap1.log"
check "the closing list: nothing leaves the host yet" grep -q 'NOTHING IS COPIED OFF THIS HOST YET' "$work/bootstrap1.log"
check "the closing list: the copy of the secrets" grep -q 'sudo scripts/secrets-backup.sh --out ' "$work/bootstrap1.log"
gw_crt=$etc/secrets/pki/nodegw/server.crt
gw_key=$etc/secrets/pki/nodegw/server.key
gw_until() { # the certificate file's last moment, as openssl prints it
  local end
  end=$(on_srv openssl x509 -in "$gw_crt" -noout -enddate) || return 1
  echo "${end#notAfter=}"
}
gw_day=$(on_srv date -u -d "$(gw_until)" +%Y-%m-%d)
check "the closing list: the gateway certificate's last day" grep -q "gateway certificate ends on $gw_day " "$work/bootstrap1.log"
check "the closing list: the command that renews it" grep -qF -- "sudo $base/current/scripts/bootstrap-server.sh --renew-gateway-cert" "$work/bootstrap1.log"
# shellcheck disable=SC2329 # used through check
delivery_test_cmd() { # the three lines of the command, with the deploy's Compose arguments
  grep -qF -- "cd -P $base/current && COMPOSE_PROFILES=observability docker compose \\" "$work/bootstrap1.log" &&
    grep -qF -- "$compose_args \\" "$work/bootstrap1.log" &&
    grep -qF -- 'exec alertmanager sh /etc/alertmanager/test-delivery.sh' "$work/bootstrap1.log"
}
check "the closing list: the command that tests the alert delivery" delivery_test_cmd
check "the closing list: where that mail must arrive" grep -q 'must be in the mailbox of alerts@example.test$' "$work/bootstrap1.log"
check "the closing list: the heartbeat is not set up" grep -qF "/dev/stdin $etc/secrets/alertmanager/heartbeat_url" "$work/bootstrap1.log"

sums() { # what a rerun must leave alone
  on_srv sh -c "sha256sum $etc/.env $etc/secrets/jwt_private_key.pem $etc/deploy.conf $etc/backup.env \$(find $sysd -type f | sort)"
}
sum_before=$(sums)
bootstrap >"$work/bootstrap2.log" 2>&1 || { cat "$work/bootstrap2.log"; exit 1; }
check "a second bootstrap changes nothing" [ "$sum_before" = "$(sums)" ]
check "a second bootstrap adds no second key line" [ "$(on_srv grep -c ssh-ed25519 /var/lib/routevpn-deploy/.ssh/authorized_keys)" = 1 ]
# With systemd running, the run that installs a timer's unit file enables
# it; a later run changes no timer and lists their state. A stand-in
# systemctl records what it is asked to do (is-enabled is answered, not
# recorded): it reports the pruning timer as disabled while $work/prune-off
# exists, every other timer as enabled.
docker exec -i "$srv" sh -c 'cat >/usr/local/bin/systemctl && chmod 0755 /usr/local/bin/systemctl && mkdir -p /run/systemd/system' <<EOF
#!/bin/sh
if [ "\$1" = is-enabled ]; then
  if [ "\$2" = routevpn-pitr-prune.timer ] && [ -e $work/prune-off ]; then echo disabled; exit 1; fi
  echo enabled
  exit 0
fi
echo "\$*" >>$work/systemctl.log
EOF
# A first installation: the timer files are not there yet. backup.env is
# new too, on a dump directory that holds a dump of an earlier release.
on_srv sh -c "rm -f $sysd/routevpn-*.timer && mv $etc/backup.env $work/backup.env.keep && touch $backups/routevpn-20200101T000000Z.dump.age"
bootstrap >"$work/bootstrap3.log" 2>&1 || { cat "$work/bootstrap3.log"; exit 1; }
on_srv rm -f "$backups/routevpn-20200101T000000Z.dump.age" "$work/backup.env.keep"
check "first installation with systemd: it reloads the units and enables the four local timers and the runner's" [ "$(on_srv cat "$work/systemctl.log")" = "daemon-reload
-q enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer routevpn-backup.timer routevpn-backup-runner.timer" ]
check "first installation with systemd: the closing list says the backups run by themselves" grep -q 'Backups run by themselves once the first deploy is done' "$work/bootstrap3.log"
check "a new backup.env over older dumps: the closing list says they are removed after 14 days" grep -q 'DUMPS OLDER THAN 14 DAYS ARE REMOVED FROM NOW ON' "$work/bootstrap3.log"
check "that bootstrap changed nothing either" [ "$sum_before" = "$(sums)" ]
# A host that v0.2.4 to v0.2.10 prepared has the runner's unit that systemd
# refused (ExecStart=scripts/backup-runner.sh; scripts/lib/units.sh): a rerun
# replaces it, reloads systemd and starts the runner's (enabled) timer.
on_srv sh -c "rm -f $work/systemctl.log && sed -i 's|^ExecStart=/bin/bash scripts/backup-runner.sh\$|ExecStart=scripts/backup-runner.sh|' $sysd/routevpn-backup-runner.service"
check "the runner's unit of v0.2.4 to v0.2.10 is in place" on_srv grep -qx 'ExecStart=scripts/backup-runner.sh' "$sysd/routevpn-backup-runner.service"
bootstrap >"$work/bootstrap3a.log" 2>&1 || { cat "$work/bootstrap3a.log"; exit 1; }
check "the old runner unit: replaced, and said" grep -q "replaced $sysd/routevpn-backup-runner.service of an earlier release" "$work/bootstrap3a.log"
check "the old runner unit: systemd reloads and starts the runner's timer" [ "$(on_srv cat "$work/systemctl.log")" = "daemon-reload
start routevpn-backup-runner.timer" ]
check "that bootstrap left the units as the release has them" [ "$sum_before" = "$(sums)" ]
# A rerun after the operator turned the pruning timer off, with an
# offsite.env that others can read: no timer is touched, the closing list
# says which one is off, how to enable it, and that offsite.env is open.
on_srv sh -c "rm -f $work/systemctl.log && touch $work/prune-off && install -m 0644 /dev/null $etc/offsite.env"
bootstrap >"$work/bootstrap3b.log" 2>&1 || { cat "$work/bootstrap3b.log"; exit 1; }
on_srv sh -c "rm -f /usr/local/bin/systemctl $work/prune-off $etc/offsite.env && rmdir /run/systemd/system"
check "a rerun enables no timer" on_srv test ! -s "$work/systemctl.log"
check "a rerun: the closing list shows the disabled timer" grep -q 'routevpn-pitr-prune\.timer  *disabled$' "$work/bootstrap3b.log"
check "a rerun: and the command that enables it" grep -q 'sudo systemctl enable --now routevpn-pitr-prune\.timer$' "$work/bootstrap3b.log"
check "a rerun: no claim that every backup runs" bash -c "! grep -q 'Backups run by themselves' $work/bootstrap3b.log"
check "an offsite.env that others can read: the closing list says so" grep -q 'offsite.env CAN BE READ BY OTHER USERS OF THIS HOST (644 root:root)' "$work/bootstrap3b.log"
check "that bootstrap changed nothing either" [ "$sum_before" = "$(sums)" ]
# A host that an earlier release prepared, with a relay that wants a
# password: its .env has no VPN_PEER_IDLE_TTL line, and Alertmanager has no
# copy of the password. The closing list says both; .env stays the operator's.
# (The changed .env is written into the file that is there, so its owner and
# mode stay.)
on_srv cp -p "$etc/.env" "$work/env.keep"
on_srv sh -c "sed -e '/^VPN_PEER_IDLE_TTL=/d' -e \"s/^SMTP_USERNAME=.*/SMTP_USERNAME='relay'/\" $work/env.keep >$etc/.env"
older_env=$(on_srv sha256sum "$etc/.env")
bootstrap >"$work/bootstrap4.log" 2>&1 || { cat "$work/bootstrap4.log"; exit 1; }
check "an older .env: the closing list says that the 24h default applies" grep -q 'has no VPN_PEER_IDLE_TTL line' "$work/bootstrap4.log"
check "a relay user: the closing list has the command for Alertmanager's password" grep -qF "install -m 0400 -o 65534 -g 65534 /dev/stdin $etc/secrets/alertmanager/smtp_password" "$work/bootstrap4.log"
check "the bootstrap left that .env alone" [ "$older_env" = "$(on_srv sha256sum "$etc/.env")" ]
check "and made no password file itself" on_srv test ! -e "$etc/secrets/alertmanager/smtp_password"
on_srv sh -c "cat $work/env.keep >$etc/.env"
check "nothing else changed" [ "$sum_before" = "$(sums)" ]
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

# shellcheck disable=SC2329 # used through check
stack_ids() { # the containers of the services that keep running
  local s
  for s in postgres valkey api worker nodegw nginx; do docker compose -p routevpn ps -q "$s" || return 1; done
}
# as_job SNIPPET: run a shell snippet the way systemd starts the backup jobs:
# as root, in the working directory of the units' drop-in (systemd sets no
# PWD), with backup.env.
# shellcheck disable=SC2329 # used through check
as_job() {
  # shellcheck disable=SC2016 # a script for the server's shell
  on_srv bash -c '
    set -euo pipefail
    wd=$(sed -n "s/^WorkingDirectory=//p" "$1/routevpn-backup.service.d/10-routevpn-release.conf")
    set -a
    . "$2"
    set +a
    cd "$wd"
    unset PWD OLDPWD
    mkdir -p /run/lock
    eval "$3"' -- "$sysd" "$etc/backup.env" "$1"
}
# shellcheck disable=SC2329 # used through check
job() { # NAME SNIPPET: as_job; the output goes to $work/job-NAME.log
  [ -n "$2" ] || return 1
  as_job "$2" >"$work/job-$1.log" 2>&1 || { cat "$work/job-$1.log"; return 1; }
}
unit_cmd() { on_srv sed -n 's/^ExecStart=//p' "$sysd/$1.service"; } # what the unit runs
# shellcheck disable=SC2329 # used through check
job_images() { # CORE WEB: backup.env's Compose arguments name the deployed images
  local imgs
  # shellcheck disable=SC2016 # expanded by the job's shell
  imgs=$(as_job 'docker compose $COMPOSE_FILES config --images') || return 1
  grep -qxF "$1" <<<"$imgs" && grep -qxF "$2" <<<"$imgs"
}
# shellcheck disable=SC2329 # used through check
same_containers() { # IDS: the stack's containers are still these
  [ -n "$1" ] && [ "$1" = "$(stack_ids)" ] || { cat "$work/job-up.log"; return 1; }
}
# shellcheck disable=SC2329 # used through check
dump_ok() { # DIR: an encrypted dump is there, and the test's key opens it
  local f
  f=$(on_srv find "$1" -name 'routevpn-*.dump.age' | head -n 1)
  [ -n "$f" ] && on_srv grep -q '"encrypted": true' "${f%.dump.age}.json" &&
    on_srv sh -c "age -d -i $work/age.key $f 2>/dev/null | head -c 5 | grep -q PGDMP"
}
# shellcheck disable=SC2329 # used through check
gw_valid_397() { # the gateway certificate ends after 396 days and before 398
  on_srv openssl x509 -in "$gw_crt" -noout -checkend $((396 * 86400)) >/dev/null &&
    ! on_srv openssl x509 -in "$gw_crt" -noout -checkend $((398 * 86400)) >/dev/null
}
# shellcheck disable=SC2329 # used through check
gw_pair_ok() { # it is for the gateway's name, chains to the root, fits its key
  local pki=$etc/secrets/pki
  on_srv openssl x509 -in "$gw_crt" -noout -checkhost nodegw.example.test | grep -q 'does match' &&
    on_srv openssl verify -CAfile "$pki/root/root.crt" -untrusted "$pki/issuing/issuing.crt" "$gw_crt" >/dev/null &&
    [ "$(on_srv openssl x509 -in "$gw_crt" -noout -pubkey)" = "$(on_srv openssl pkey -in "$gw_key" -pubout)" ]
}
nodegw_id() { docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(docker compose -p routevpn ps -q nodegw)"; }
# The last moment of the certificate nodegw presents: a second container in
# nodegw's network namespace asks it, with the command the documentation
# gives the operator.
gw_served_until() {
  docker run --rm --network "container:$(docker compose -p routevpn ps -q nodegw)" "$server_image" sh -c \
    'openssl s_client -connect 127.0.0.1:9443 </dev/null 2>/dev/null | openssl x509 -noout -enddate 2>/dev/null' |
    sed 's/^notAfter=//' || true
}
# shellcheck disable=SC2329 # used through check
pg_conf_present() { # the directory PostgreSQL mounts its configuration from still holds it
  local src
  src=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/etc/routevpn/postgres"}}{{.Source}}{{end}}{{end}}' \
    "$(docker compose -p routevpn ps -q postgres)") || return 1
  [ -n "$src" ] && on_srv test -f "$src/archive-wal.sh"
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
check "first deploy: no backup" bash -c "[ -z \"\$(docker exec $srv find $backups -name 'routevpn-*')\" ]"
check "the deploy says that nothing is copied off the host" grep -q 'WARNING: no off-host copies of the backups' "$work/first.log"
check "it finds the recipient in backup.env" bash -c "! grep -q 'the backups are not encrypted' $work/first.log"
check "the deploy says that nothing evaluates the alerts (this stack has no observability profile)" grep -q 'WARNING: no alert rule is evaluated and nobody is told about a failure' "$work/first.log"
check "/etc/routevpn is still 0755 root:root" [ "$(mode "$etc")" = "755 root:root" ]

echo "deploy-test: upgrade (v0.0.2)"
deploy second v0.0.2 "$core2" "$web2" || cat "$work/second.log"
check "the stack runs v0.0.2's images" stack_runs "$core2" "$web2"
check "the upgrade made a backup, encrypted to backup.env's recipient" dump_ok "$backups"
check "no dump was written unencrypted" bash -c "[ -z \"\$(docker exec $srv find $backups -name '*.dump')\" ]"

echo "deploy-test: the backup jobs, and what a restore starts, with backup.env"
ids_before=$(stack_ids) || true
check "backup.env names the deployed images" job_images "$core2" "$web2"
# The three commands scripts/restore.sh ends with. No restore is run here.
# shellcheck disable=SC2016 # expanded by the job's shell
check "migrate runs with it" job migrate 'docker compose $COMPOSE_FILES run --rm -T migrate'
# shellcheck disable=SC2016 # expanded by the job's shell
check "up runs with it" job up 'docker compose $COMPOSE_FILES up -d --wait'
check "and finds the deployed stack up to date: no container was made again" same_containers "$ids_before"
# shellcheck disable=SC2016 # expanded by the job's shell
check "the admin CLI runs with it" job audit 'docker compose $COMPOSE_FILES run --rm -T admin audit-verify'
check "it finds the audit log intact" grep -q 'audit log intact' "$work/job-audit.log"
# The units' own commands.
check "the dump job runs" job dump "$(unit_cmd routevpn-backup)"
check "it wrote an encrypted dump" dump_ok /var/backups/routevpn
check "the nightly base backup job runs" job base "$(unit_cmd routevpn-pitr-incremental)"
check "with no backup to build on, it takes a full one" grep -q 'no previous backup to build on; taking a full backup instead' "$work/job-base.log"
check "the full backup is complete" grep -q 'pitr-backup: wrote /archive/base/[0-9TZ]*-full ' "$work/job-base.log"
check "the prune job runs" job prune "$(unit_cmd routevpn-pitr-prune)"
check "/etc/routevpn is still 0755 root:root" [ "$(mode "$etc")" = "755 root:root" ]

echo "deploy-test: renewing the gateway certificate"
gw_files=$(on_srv stat -c '%i %a %u:%g' "$gw_crt" "$gw_key") || true
gw_serial=$(on_srv openssl x509 -in "$gw_crt" -noout -serial) || true
nodegw_before=$(nodegw_id) || true
if docker exec -e ROUTEVPN_ETC_DIR="$etc" -e ROUTEVPN_BASE_DIR="$base" "$srv" \
  "$base/current/scripts/bootstrap-server.sh" --renew-gateway-cert >"$work/renew.log" 2>&1; then
  check "the renewal runs from the running release" true
else
  check "the renewal runs from the running release" false
  cat "$work/renew.log"
fi
check "the certificate is a new one" [ "$gw_serial" != "$(on_srv openssl x509 -in "$gw_crt" -noout -serial)" ]
check "it is valid for 397 days" gw_valid_397
check "it is for the gateway's name, chains to the root and fits its key" gw_pair_ok
check "both files were written in place (same inodes, modes, owners)" [ "$gw_files" = "$(on_srv stat -c '%i %a %u:%g' "$gw_crt" "$gw_key")" ]
check "nothing else is left beside them" [ "$(on_srv ls -A "$etc/secrets/pki/nodegw" | tr '\n' ' ')" = "server.crt server.key " ]
# nodegw looks at the files when a client connects, at most every 30 s.
gw_want=$(gw_until) || true
gw_served=''
for _ in $(seq 1 20); do
  gw_served=$(gw_served_until)
  [ "$gw_served" != "$gw_want" ] || break
  sleep 2
done
check "nodegw serves the new certificate" [ "$gw_served" = "$gw_want" ]
check "nodegw was not restarted for it" [ "$nodegw_before" = "$(nodegw_id)" ]

echo "deploy-test: an expired gateway certificate stops the deploy"
releases_before=$(releases)
# A certificate that ended in 2020 ("openssl req" makes none in the past),
# written into the file that is there, as the renewal does.
docker exec -i "$srv" bash -euo pipefail -s <<EOF || { echo "deploy-test: could not put an expired certificate in place" >&2; exit 1; }
d=$work/gwtest
mkdir "\$d"
cd "\$d"
printf '%s\n' '[ca]' 'default_ca=c' '[c]' "database=\$d/index" "new_certs_dir=\$d" 'default_md=sha256' \
  'policy=p' 'serial=serial' '[p]' 'commonName=supplied' >ca.cnf
: >index
echo 01 >serial
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=expired -keyout k.pem -out csr.pem 2>/dev/null
openssl ca -batch -selfsign -notext -config ca.cnf -keyfile k.pem -in csr.pem -out expired.crt \
  -startdate 20200101000000Z -enddate 20200102000000Z 2>/dev/null
cp -p $gw_crt good.crt
cat expired.crt >$gw_crt
EOF
check "the deploy is refused" bash -c "! deploy expired v0.0.2 $core2 $web2 && grep -q 'the node gateway certificate expired on .* 2020 GMT; nothing was changed' $work/expired.log"
on_srv sh -c "cat $work/gwtest/good.crt >$gw_crt"
check "nothing was unpacked for it" [ "$(releases)" = "$releases_before" ]
check "the stack still runs v0.0.2" stack_runs "$core2" "$web2"

echo "deploy-test: Alertmanager without the relay's password stops the deploy"
# With the observability profile, an address for the alerts and a relay
# user, Alertmanager needs its copy of the password to start. This test's
# stack runs without the profile, so both are set for one request only.
on_srv cp -p "$etc/deploy.conf" "$work/deploy.conf.keep"
on_srv sh -c "sed \"s/^SMTP_USERNAME=.*/SMTP_USERNAME='relay'/\" $work/env.keep >$etc/.env"
on_srv sh -c "sed 's/^COMPOSE_PROFILES=.*/COMPOSE_PROFILES=observability/' $work/deploy.conf.keep >$etc/deploy.conf"
check "the deploy is refused" bash -c "! deploy nopass v0.0.2 $core2 $web2 && grep -q 'Alertmanager would not start: .*/alertmanager/smtp_password; nothing was changed' $work/nopass.log"
on_srv sh -c "cat $work/env.keep >$etc/.env && cat $work/deploy.conf.keep >$etc/deploy.conf && rm -f $work/env.keep $work/deploy.conf.keep"
check "nothing was unpacked for it" [ "$(releases)" = "$releases_before" ]
check "the stack still runs v0.0.2" stack_runs "$core2" "$web2"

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

echo "deploy-test: a failed migration changes no service (v0.0.4)"
check "the deploy of v0.0.4 stops at migrate" bash -c "! deploy nomigrate v0.0.4 $core4 $web2 && grep -q 'migrate up failed; api, worker, nodegw and nginx were not changed' $work/nomigrate.log"
check "the stack still runs v0.0.2" stack_runs "$core2" "$web2"
check "status still reports v0.0.2" bash -c "ssh_srv status </dev/null | grep -qx 'tag v0.0.2'"
check "the log records it" on_srv grep -q ' v0.0.4 failed ' "$base/state/deploys.log"
check "the release PostgreSQL was started from is still there" pg_conf_present

echo "deploy-test: redeploy and pruning"
deploy again v0.0.2 "$core2" "$web2" || cat "$work/again.log"
check "the redeploy works" grep -q 'deployed v0.0.2' "$work/again.log"
check "two releases are kept" [ "$(releases)" = 2 ]

echo "deploy-test: the registry token"
check "the token is in no output" bash -c "! grep -rqF -- '$token' $work/*.log"
check "the token is in no file of the server" bash -c "! docker exec $srv grep -rqsF -- '$token' $etc $base $backups $sysd /var/backups /var/lib/routevpn-deploy /root"

echo "deploy-test: $results checks, $([ "$fail" = 0 ] && echo all passed || echo FAILED)"
exit "$fail"
