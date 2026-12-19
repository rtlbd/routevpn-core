#!/usr/bin/env bash
# The deploy command on a production host (ADR-0037,
# docs/operations/ci-deploy.md). scripts/bootstrap-server.sh installs it as
# /usr/local/bin/routevpn-deploy and makes it the only command the CI key may
# run (authorized_keys: restrict,command="/usr/local/bin/routevpn-deploy").
#
#   ssh deploy@host            < request    deploy a release (the default)
#   ssh deploy@host status                  print what is deployed
#
# Any other command is refused. The request on stdin:
#
#   routevpn-deploy 1
#   tag vX.Y.Z
#   core <IMAGE_REPO>@sha256:<64 hex>
#   web <IMAGE_REPO>-web@sha256:<64 hex>
#   registry-user <name>                (or -)
#   registry-token <token>              (or - when the images are public)
#   bundle <bytes> <sha256 hex>
#   <bytes of a gzip tar: compose.yaml deployments/ configs/ scripts/ certs/>
#
# What it does, holding a lock so two deploys never overlap:
#   1. checks the request: tag, both image references (this repository, by
#      digest), the bundle's size, checksum and paths (regular files and
#      directories only, nothing outside the release directory)
#   2. unpacks the bundle into /opt/routevpn/releases/<tag>-<UTC time>, writes
#      Cloudflare's current ranges into it (scripts/cloudflare-ips.sh; the
#      previous release's ranges when Cloudflare cannot be reached), and keeps
#      /etc/routevpn/certs/origin-pull-ca.pem in step with it
#   3. pulls both images by digest with a registry login that lives only in a
#      temporary directory, removed right after the pull
#   4. after the first deploy: backs up the database (scripts/backup.sh, into
#      BACKUP_DIR, encrypted when a recipient is set); a failed backup stops
#      the deploy before anything changed
#   5. migrate up, then docker compose up -d --no-build --wait, then checks
#      that api, worker, nodegw and nginx run the requested images
#   6. on success records the images (/opt/routevpn/state/images.env), points
#      /opt/routevpn/current at the release and removes old releases; on a
#      failure in step 5 it starts the previous release's images again
#      (migrations are expand/contract, so the previous release works with
#      the newer schema) and exits non-zero.
#
# It refuses to start when the node gateway's certificate has expired (nodegw
# would not start, and neither would the rollback), and when Alertmanager is
# to mail the alerts as a relay user and has no copy of the password (it
# would not start either). It ends with a WARNING line for each thing that
# is not protected: backups without a recipient or without off-host copies,
# alerts that nobody evaluates or receives.
#
# The registry token is never printed or written to disk outside the
# temporary Docker configuration. Settings: /etc/routevpn/deploy.conf
# (KEY=value; read, never executed). The age recipient of the backups is
# taken from /etc/routevpn/backup.env when deploy.conf names none, so it is
# set in one place for the scheduled backups and this one.
#
# For tests only: ROUTEVPN_ETC_DIR, ROUTEVPN_BASE_DIR. sshd does not pass a
# client's environment to the forced command.
set -euo pipefail
# Containers read the release's configuration files as other users.
umask 022
export LC_ALL=C
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

etc=${ROUTEVPN_ETC_DIR:-/etc/routevpn}
base=${ROUTEVPN_BASE_DIR:-/opt/routevpn}
state=$base/state
releases=$base/releases

log() { printf 'deploy: %s\n' "$*"; }
die() { printf 'deploy: error: %s\n' "$*" >&2; exit 1; }

# --- Settings ------------------------------------------------------------------
IMAGE_REPO=ghcr.io/rtlbd/routevpn-core
KEEP_RELEASES=5
COMPOSE_PROFILES=
BACKUP_DIR=/var/backups/routevpn
BACKUP_AGE_RECIPIENT=
WAIT_TIMEOUT=300
# shellcheck disable=SC2034 # exported below for cloudflare-ips.sh
CLOUDFLARE_IPS_V4_URL='' CLOUDFLARE_IPS_V6_URL=''
if [ -f "$etc/deploy.conf" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    case $line in '' | '#'*) continue ;; esac
    key=${line%%=*}
    val=${line#*=}
    case $key in
      IMAGE_REPO | KEEP_RELEASES | COMPOSE_PROFILES | BACKUP_DIR | BACKUP_AGE_RECIPIENT | WAIT_TIMEOUT | \
        CLOUDFLARE_IPS_V4_URL | CLOUDFLARE_IPS_V6_URL)
        printf -v "$key" '%s' "$val" ;;
      *) die "$etc/deploy.conf: unknown setting $key" ;;
    esac
  done <"$etc/deploy.conf"
fi
[[ $IMAGE_REPO =~ ^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$ ]] || die "deploy.conf: IMAGE_REPO is not an image repository"
[[ $KEEP_RELEASES =~ ^[0-9]+$ ]] && [ "$KEEP_RELEASES" -ge 2 ] || die "deploy.conf: KEEP_RELEASES must be 2 or more"
[[ $WAIT_TIMEOUT =~ ^[0-9]+$ ]] || die "deploy.conf: WAIT_TIMEOUT must be a number of seconds"
[[ $COMPOSE_PROFILES =~ ^[a-z0-9,_-]*$ ]] || die "deploy.conf: COMPOSE_PROFILES must be a list of profile names"
export COMPOSE_PROFILES
# The recipient of the scheduled backups (written by bootstrap-server.sh),
# unless deploy.conf names its own. Read as text, like deploy.conf.
if [ -z "$BACKUP_AGE_RECIPIENT" ] && [ -r "$etc/backup.env" ]; then
  BACKUP_AGE_RECIPIENT=$(sed -n 's/^BACKUP_AGE_RECIPIENT=//p' "$etc/backup.env" | tail -n 1 | tr -d "'\"")
fi
# Empty: cloudflare-ips.sh uses Cloudflare's own lists.
for v in CLOUDFLARE_IPS_V4_URL CLOUDFLARE_IPS_V6_URL; do
  if [ -n "${!v}" ]; then export "${v?}"; else unset "$v"; fi
done

# read_state FILE: TAG, CORE, WEB and RELEASE of a recorded deployment.
read_state() {
  TAG='' CORE='' WEB='' RELEASE=''
  [ -f "$1" ] || return 1
  local line
  while IFS= read -r line; do
    case $line in
      TAG=*) TAG=${line#TAG=} ;;
      ROUTEVPN_IMAGE=*) CORE=${line#ROUTEVPN_IMAGE=} ;;
      ROUTEVPN_WEB_IMAGE=*) WEB=${line#ROUTEVPN_WEB_IMAGE=} ;;
      RELEASE=*) RELEASE=${line#RELEASE=} ;;
    esac
  done <"$1"
  [ -n "$CORE" ] && [ -n "$WEB" ] && [ -n "$RELEASE" ]
}

# --- Commands ------------------------------------------------------------------
case ${SSH_ORIGINAL_COMMAND:-deploy} in
  deploy) ;;
  status)
    if read_state "$state/images.env"; then
      printf 'tag %s\ncore %s\nweb %s\nrelease %s\n' "$TAG" "$CORE" "$WEB" "$RELEASE"
    else
      echo "nothing deployed yet"
    fi
    exit 0
    ;;
  *) die "this key may only deploy (commands: deploy, status)" ;;
esac

[ -d "$releases" ] && [ -d "$state" ] && [ -f "$etc/.env" ] ||
  die "the host is not prepared: run scripts/bootstrap-server.sh"
# The edge's two names (configs/nginx/site-https.conf.template, ADR-0036).
env_value() { sed -n "s/^$1=//p" "$etc/.env" | tail -n 1 | tr -d "'\""; }
host_re='^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$'
app_host=$(env_value APP_HOST)
api_host=$(env_value API_HOST)
[[ $app_host =~ $host_re && $api_host =~ $host_re ]] ||
  die "$etc/.env needs APP_HOST (the dashboard) and API_HOST (the external API): see docs/operations/ci-deploy.md"
[ "${app_host,,}" != "${api_host,,}" ] || die "APP_HOST and API_HOST must be different names"
exec 9>"$state/deploy.lock"
flock -n 9 || die "another deploy is running"

# The node gateway does not start with an expired certificate, and the
# rollback would fail the same way: stop before anything changes. (When the
# file cannot be read here, nodegw says what is wrong when it starts.)
secrets_dir=$(env_value SECRETS_DIR)
gw_crt=${secrets_dir:-$etc/secrets}/pki/nodegw/server.crt
if gw_end=$(openssl x509 -in "$gw_crt" -noout -enddate 2>/dev/null); then
  gw_end=${gw_end#notAfter=}
  renew="sudo $base/current/scripts/bootstrap-server.sh --renew-gateway-cert (docs/operations/pki.md#renewing-the-gateway-certificate)"
  openssl x509 -in "$gw_crt" -noout -checkend 0 >/dev/null ||
    die "the node gateway certificate expired on $gw_end; nothing was changed. Renew it first: $renew"
  openssl x509 -in "$gw_crt" -noout -checkend $((30 * 86400)) >/dev/null ||
    log "WARNING: the node gateway certificate expires on $gw_end. Renew it: $renew"
fi

# Alertmanager (observability profile) does not start when it is to mail the
# alerts as a relay user and has no copy of the password
# (configs/alertmanager/entrypoint.sh). "up --wait" would fail on it after
# the migration and roll back: stop before anything changes. The file is for
# Alertmanager's user only; whether it is there and not empty can be seen.
observability=''
case ",$COMPOSE_PROFILES," in *,observability,*) observability=1 ;; esac
alert_to=$(env_value ALERT_EMAIL_TO)
alert_to=${alert_to//[[:space:]]/}
smtp_user=$(env_value SMTP_USERNAME)
alert_dir=${secrets_dir:-$etc/secrets}/alertmanager
if [ -n "$observability" ] && [ -n "$alert_to" ] && [ -n "${smtp_user//[[:space:]]/}" ] &&
  [ ! -s "$alert_dir/smtp_password" ]; then
  die "Alertmanager would not start: $etc/.env sets SMTP_USERNAME and ALERT_EMAIL_TO, but the relay's password is not in $alert_dir/smtp_password; nothing was changed. As root: install -m 0400 -o 65534 -g 65534 /dev/stdin $alert_dir/smtp_password (paste the password, Enter, Ctrl-D). For no alert e-mail instead: ALERT_EMAIL_TO= in $etc/.env (docs/operations/monitoring.md#configuring-the-receiver)"
fi

# --- Request -------------------------------------------------------------------
field() { # field NAME: the value of the next header line, which must be NAME
  local line
  IFS= read -r -t 60 line || die "the request ended early (expected $1)"
  [[ $line == "$1 "* ]] || die "bad request: expected \"$1\""
  printf '%s' "${line#"$1 "}"
}
IFS= read -r -t 60 magic || die "no request on stdin"
[ "$magic" = "routevpn-deploy 1" ] || die "bad request: unknown protocol"
tag=$(field tag)
core=$(field core)
web=$(field web)
registry_user=$(field registry-user)
registry_token=$(field registry-token)
bundle_spec=$(field bundle)

[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "bad tag"
[[ $core =~ ^${IMAGE_REPO//./\\.}@sha256:[0-9a-f]{64}$ ]] || die "core: not $IMAGE_REPO@sha256:<digest>"
[[ $web =~ ^${IMAGE_REPO//./\\.}-web@sha256:[0-9a-f]{64}$ ]] || die "web: not $IMAGE_REPO-web@sha256:<digest>"
[[ $registry_user =~ ^[A-Za-z0-9_.-]+$ ]] || die "bad registry-user"
[[ $registry_token =~ ^[A-Za-z0-9_.-]+$ ]] || die "bad registry-token"
read -r bundle_size bundle_sha extra <<<"$bundle_spec"
[ -z "${extra:-}" ] && [[ $bundle_size =~ ^[0-9]{1,9}$ ]] && [[ $bundle_sha =~ ^[0-9a-f]{64}$ ]] || die "bad bundle line"
[ "$bundle_size" -le 52428800 ] || die "bundle larger than 50 MiB"
log "request: $tag, core ${core#*@}, web ${web#*@}"

# --- Bundle --------------------------------------------------------------------
stamp=$(date -u +%Y%m%dT%H%M%SZ)
rel=$releases/$tag-$stamp
incoming=$(mktemp -d "$releases/.incoming.XXXXXX")
cleanup() {
  rm -rf "$incoming"
  if [ -n "${DOCKER_CONFIG:-}" ]; then rm -rf "$DOCKER_CONFIG"; fi
}
trap cleanup EXIT
head -c "$bundle_size" >"$incoming/bundle.tgz"
[ "$(stat -c %s "$incoming/bundle.tgz")" = "$bundle_size" ] || die "the bundle is shorter than announced"
[ "$(sha256sum "$incoming/bundle.tgz" | cut -d' ' -f1)" = "$bundle_sha" ] || die "bundle checksum mismatch"

# Only regular files and directories, under the expected top-level names.
tar -tvzf "$incoming/bundle.tgz" >"$incoming/list" || die "the bundle is not a gzip tar"
tar -tzf "$incoming/bundle.tgz" >"$incoming/names"
# (One command, no pipe: under pipefail a writer that grep -q leaves behind
# would turn a match into a failure of the pipeline.)
if grep -qv '^[-d]' "$incoming/list"; then die "the bundle holds links or special files"; fi
while IFS= read -r name; do
  name=${name%/}
  case /$name/ in */../* | *//*) die "bad path in the bundle: $name" ;; esac
  case $name in
    /* | .* | *$'\r'*) die "bad path in the bundle: $name" ;;
    compose.yaml | deployments | deployments/* | configs | configs/* | scripts | scripts/* | certs | certs/*) ;;
    *) die "unexpected path in the bundle: $name" ;;
  esac
done <"$incoming/names"
mkdir "$incoming/tree"
tar -xzf "$incoming/bundle.tgz" -C "$incoming/tree" --no-same-owner --no-same-permissions
for f in compose.yaml deployments/compose.production.yaml configs/nginx/site-https.conf \
  configs/nginx/site-https.conf.template configs/nginx/api-locations.conf \
  scripts/backup.sh scripts/cloudflare-ips.sh certs/origin-pull-ca.pem; do
  [ -f "$incoming/tree/$f" ] || die "the bundle lacks $f"
done

previous=
if read_state "$state/images.env"; then
  previous=1
  prev_tag=$TAG prev_core=$CORE prev_web=$WEB prev_release=$RELEASE
fi

# Cloudflare's ranges: fresh, else the previous release's (Nginx refuses
# every connection with empty lists, ADR-0036).
if bash "$incoming/tree/scripts/cloudflare-ips.sh" "$incoming/tree/configs/nginx" >"$incoming/cf.log" 2>&1; then
  log "Cloudflare ranges fetched"
elif [ -n "$previous" ] && grep -q '^set_real_ip_from ' "$prev_release/configs/nginx/cloudflare-realip.conf" 2>/dev/null; then
  cp "$prev_release/configs/nginx/cloudflare-realip.conf" "$prev_release/configs/nginx/cloudflare-geo.conf" "$incoming/tree/configs/nginx/"
  log "could not fetch Cloudflare's ranges ($(tail -n 1 "$incoming/cf.log")); kept the previous release's"
else
  cat "$incoming/cf.log" >&2
  die "could not fetch Cloudflare's ranges, and there are none to keep"
fi

mv "$incoming/tree" "$rel"
chmod 0755 "$rel"

ca=$etc/certs/origin-pull-ca.pem
if ! cmp -s "$rel/certs/origin-pull-ca.pem" "$ca"; then
  cp "$rel/certs/origin-pull-ca.pem" "$ca.new"
  chmod 0644 "$ca.new"
  mv "$ca.new" "$ca"
  log "updated $ca from the release"
fi

# --- Images --------------------------------------------------------------------
DOCKER_CONFIG=$(mktemp -d "$incoming/docker.XXXXXX")
export DOCKER_CONFIG
if [ "$registry_token" != - ]; then
  printf '%s' "$registry_token" | docker login "${IMAGE_REPO%%/*}" -u "$registry_user" --password-stdin >/dev/null ||
    die "registry login failed"
fi
unset registry_token
pull_ok=1
docker pull -q "$core" >/dev/null || pull_ok=
[ -z "$pull_ok" ] || docker pull -q "$web" >/dev/null || pull_ok=
docker logout "${IMAGE_REPO%%/*}" >/dev/null 2>&1 || true
rm -rf "$DOCKER_CONFIG"
unset DOCKER_CONFIG
[ -n "$pull_ok" ] || { rm -rf "$rel"; die "could not pull the images"; }
log "pulled both images"

# --- Roll out ------------------------------------------------------------------
# compose RELEASE_DIR ARGS...: the production stack of one release.
compose() {
  local dir=$1
  shift
  docker compose --project-directory "$dir" --env-file "$etc/.env" \
    -f "$dir/compose.yaml" -f "$dir/deployments/compose.production.yaml" "$@"
}
record() { # result
  printf '%s %s %s %s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$tag" "$1" "$core" "$web" >>"$state/deploys.log"
}
running_images_ok() { # RELEASE_DIR CORE WEB
  local svc cid img want
  for svc in api worker nodegw nginx; do
    want=$2
    [ "$svc" = nginx ] && want=$3
    cid=$(compose "$1" ps -q --status running "$svc") || return 1
    [ -n "$cid" ] || { log "$svc is not running"; return 1; }
    for c in $cid; do
      img=$(docker inspect -f '{{.Config.Image}}' "$c") || return 1
      [ "$img" = "$want" ] || { log "$svc runs $img, not $want"; return 1; }
    done
  done
}
rollback() {
  if [ -z "$previous" ]; then
    record failed
    die "$1; this was the first deploy, so there is nothing to roll back to (logs: docker compose logs)"
  fi
  log "$1; rolling back to $prev_tag"
  export ROUTEVPN_IMAGE=$prev_core ROUTEVPN_WEB_IMAGE=$prev_web
  if compose "$prev_release" up -d --no-build --wait --wait-timeout "$WAIT_TIMEOUT" &&
    running_images_ok "$prev_release" "$prev_core" "$prev_web"; then
    record rolled-back
    die "deploy of $tag failed; $prev_tag is running again"
  fi
  record rollback-failed
  die "deploy of $tag failed and the rollback to $prev_tag failed too: check docker compose ps and logs now"
}

export ROUTEVPN_IMAGE=$core ROUTEVPN_WEB_IMAGE=$web
compose "$rel" config -q || { rm -rf "$rel"; die "the release's Compose configuration does not render with $etc/.env"; }

if [ -n "$previous" ]; then
  log "backing up the database"
  (
    cd "$rel"
    export COMPOSE_FILES="--project-directory $rel --env-file $etc/.env -f $rel/compose.yaml -f $rel/deployments/compose.production.yaml"
    export BACKUP_AGE_RECIPIENT
    bash scripts/backup.sh "$BACKUP_DIR"
  ) || { rm -rf "$rel"; record failed; die "the pre-deploy backup failed; nothing was changed"; }
else
  log "first deploy: no backup"
fi

log "migrate up"
if ! compose "$rel" run --rm -T migrate /app/migrate up; then
  # The release directory stays: Compose was run against it, and PostgreSQL
  # may already have been started again with this release's configs/postgres
  # (its WAL archive command lives there). Pruning removes it later.
  record failed
  die "migrate up failed; api, worker, nodegw and nginx were not changed (the release is kept in $rel)"
fi

log "starting $tag"
if ! compose "$rel" up -d --no-build --wait --wait-timeout "$WAIT_TIMEOUT"; then
  compose "$rel" ps -a >&2 || true
  rollback "the services did not become healthy"
fi
running_images_ok "$rel" "$core" "$web" || rollback "the running containers do not use the requested images"
# Grafana has had a profile of its own since ADR-0047, and up leaves the
# container an earlier release started. Without the grafana profile remove
# it; its volume, and so its data, stays.
case ",$COMPOSE_PROFILES," in
  *,grafana,*) ;;
  *) compose "$rel" rm -sf grafana >/dev/null 2>&1 || log "WARNING: could not remove Grafana's container (docker compose rm -sf grafana)" ;;
esac

# --- Record ----------------------------------------------------------------------
{
  echo "TAG=$tag"
  echo "ROUTEVPN_IMAGE=$core"
  echo "ROUTEVPN_WEB_IMAGE=$web"
  echo "RELEASE=$rel"
} >"$state/images.env.new"
chmod 0640 "$state/images.env.new"
mv "$state/images.env.new" "$state/images.env"
ln -sfn "$rel" "$base/.current.new"
mv -T "$base/.current.new" "$base/current"
record ok

# Old releases, newest first: keep KEEP_RELEASES in all, always the current
# and the previous one.
keep=2
while IFS= read -r d; do
  [ -n "$d" ] || continue
  if [ "$d" = "$rel" ] || [ "$d" = "${prev_release:-}" ]; then continue; fi
  keep=$((keep + 1))
  [ "$keep" -le "$KEEP_RELEASES" ] || rm -rf -- "$d"
done < <(find "$releases" -mindepth 1 -maxdepth 1 -type d -name 'v*' -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)

log "deployed $tag"
if [ -z "$previous" ]; then
  log "first deploy: create the first administrator (docs/operations/installation.md#first-administrator)"
  log "first deploy: the first base backup is taken at 02:30 by its timer; to take it now, as root: systemctl start routevpn-pitr-full.service"
fi
# Said at every deploy until it is done (docs/operations/ci-deploy.md#backups).
[ -n "$BACKUP_AGE_RECIPIENT" ] ||
  log "WARNING: the backups are not encrypted and cannot leave this host: set BACKUP_AGE_RECIPIENT in $etc/backup.env"
[ -e "$etc/offsite.env" ] ||
  log "WARNING: no off-host copies of the backups ($etc/offsite.env is missing): if this host is lost, so is the database"
# The same for the alerts (docs/operations/monitoring.md#alert-delivery).
if [ -z "$observability" ]; then
  log "WARNING: no alert rule is evaluated and nobody is told about a failure: the observability profile is not in COMPOSE_PROFILES ($etc/deploy.conf)"
elif [ -z "$alert_to" ] && [ ! -s "$alert_dir/webhook_url" ]; then
  log "WARNING: no alert receiver is configured: every alert is dropped. Set ALERT_EMAIL_TO in $etc/.env or put a URL in $alert_dir/webhook_url (docs/operations/monitoring.md#configuring-the-receiver)"
fi
