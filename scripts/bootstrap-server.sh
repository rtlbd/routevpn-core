#!/usr/bin/env bash
# One-time preparation of a production host for the CI deploy (ADR-0037,
# docs/operations/ci-deploy.md). Run as root from a checkout of the release
# you are about to deploy:
#
#   sudo scripts/bootstrap-server.sh --app-domain app.example.com \
#     --api-domain api.example.com --gateway nodegw.example.com --smtp-host smtp.example.com \
#     --smtp-from 'RouteVPN <no-reply@example.com>' \
#     --origin-key origin.key \
#     --pki-dir ./offline-pki --ci-pubkey routevpn-deploy.pub
#
# Missing values are asked for when a terminal is attached. Running it again
# is safe: it never overwrites a file it created before (.env, secrets,
# certificates, PKI, deploy.conf), it only adds what is missing. The one
# exception is the deploy command (/usr/local/bin/routevpn-deploy), which is
# replaced by the checkout's scripts/deploy-remote.sh so that rerunning the
# script from a newer release updates it.
#
# What it sets up:
#   /etc/routevpn/.env            production settings, random passwords
#   /etc/routevpn/deploy.conf     settings of the deploy command
#   /etc/routevpn/secrets/        jwt_private_key.pem, totp_encryption_key,
#                                 pki/{root/root.crt,issuing/*,nodegw/*}
#   /etc/routevpn/certs/          Cloudflare Origin Certificate (fullchain.pem,
#                                 privkey.pem) and origin-pull-ca.pem
#   /opt/routevpn/                releases/, current -> releases/<tag>-<time>,
#                                 shared/agent-release/, state/
#   /var/backups/routevpn/        pre-deploy backups
#   user "deploy" (--deploy-user) in the docker group, whose only SSH key runs
#   /usr/local/bin/routevpn-deploy and nothing else.
#
# Options (all optional on a terminal; required with --non-interactive):
#   --app-domain HOST        the dashboard and its whole API, the admin API
#                            included (APP_HOST), proxied by Cloudflare
#   --api-domain HOST        the external API: node setup, payment webhooks,
#                            customer and reseller API (API_HOST and
#                            PUBLIC_URL=https://HOST), proxied by Cloudflare
#   --gateway HOST[:PORT]    DNS-only name the Agents dial (NODE_SETUP_GATEWAY;
#                            port 9443 when left out)
#   --smtp-host, --smtp-port (587), --smtp-user, --smtp-from,
#   --smtp-tls starttls|tls (starttls)
#   --smtp-password-file F   the SMTP password; asked for when a terminal is
#                            attached and --smtp-user is set; never an argument
#   --email-link-base URL    client app for e-mail links (https://APP-DOMAIN)
#   --origin-cert F --origin-key F
#                            the Cloudflare Origin Certificate and its key
#                            (the certificate defaults to certs/fullchain.pem
#                            when that holds one, not the placeholder)
#   --pki-dir DIR            the node PKI made on an offline machine
#                            (docs/operations/pki.md#production-setup):
#                            DIR/root/root.crt, DIR/issuing/issuing.{crt,key},
#                            DIR/nodegw/server.{crt,key}
#   --generate-pki           make the PKI here instead (needs --image and a
#                            terminal); the root key is shown in a RAM
#                            directory for you to copy off, then erased
#   --gateway-ip IP[,IP]     extra addresses for the gateway certificate
#   --image REF              Core image for --generate-pki
#                            (ghcr.io/rtlbd/routevpn-core:vX.Y.Z; docker login
#                            ghcr.io first if the package is private)
#   --ci-pubkey FILE|KEY     public key of the CI deploy key
#   --generate-ci-key        make the CI key pair here and print the private
#                            key once (terminal only), for the GitHub secret
#   --ci-from CIDRS          only accept the CI key from these addresses
#                            (comma-separated; sshd from= syntax)
#   --deploy-user NAME       default deploy
#   --non-interactive        never prompt; fail on a missing required value
#
# For tests only: ROUTEVPN_ETC_DIR, ROUTEVPN_BASE_DIR, ROUTEVPN_BACKUP_DIR and
# ROUTEVPN_DEPLOY_BIN move the directories and the installed command.
set -euo pipefail
umask 022
export LC_ALL=C

cd "$(dirname "$0")/.."
checkout=$PWD

etc=${ROUTEVPN_ETC_DIR:-/etc/routevpn}
base=${ROUTEVPN_BASE_DIR:-/opt/routevpn}
backups=${ROUTEVPN_BACKUP_DIR:-/var/backups/routevpn}
deploy_bin=${ROUTEVPN_DEPLOY_BIN:-/usr/local/bin/routevpn-deploy}
# The UID/GID the Core containers run as (distroless nonroot) and the edge's
# nginx group.
app_uid=65532
nginx_gid=101

app_domain=''
api_domain=''
gateway=''
gateway_ip=''
smtp_host=''
smtp_port=587
smtp_user=''
smtp_from=''
smtp_tls=starttls
smtp_password_file=''
email_link_base=''
origin_cert=''
origin_key=''
pki_dir=''
generate_pki=''
image=''
ci_pubkey=''
generate_ci_key=''
ci_from=''
deploy_user=deploy
interactive=1
[ -t 0 ] || interactive=''

say() { printf 'bootstrap: %s\n' "$*"; }
warn() { printf 'bootstrap: WARNING: %s\n' "$*" >&2; }
die() { printf 'bootstrap: %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//'; exit "${1:-0}"; }

while [ $# -gt 0 ]; do
  opt=$1
  case $opt in
    -h | --help) usage 0 ;;
    --non-interactive) interactive= ; shift; continue ;;
    --generate-pki) generate_pki=1; shift; continue ;;
    --generate-ci-key) generate_ci_key=1; shift; continue ;;
  esac
  [ $# -ge 2 ] || die "$opt needs a value (--help)"
  val=$2
  case $opt in
    --app-domain) app_domain=$val ;;
    --api-domain) api_domain=$val ;;
    --gateway) gateway=$val ;;
    --gateway-ip) gateway_ip=$val ;;
    --smtp-host) smtp_host=$val ;;
    --smtp-port) smtp_port=$val ;;
    --smtp-user) smtp_user=$val ;;
    --smtp-from) smtp_from=$val ;;
    --smtp-tls) smtp_tls=$val ;;
    --smtp-password-file) smtp_password_file=$val ;;
    --email-link-base) email_link_base=$val ;;
    --origin-cert) origin_cert=$val ;;
    --origin-key) origin_key=$val ;;
    --pki-dir) pki_dir=$val ;;
    --image) image=$val ;;
    --ci-pubkey) ci_pubkey=$val ;;
    --ci-from) ci_from=$val ;;
    --deploy-user) deploy_user=$val ;;
    *) die "unknown option $opt (--help)" ;;
  esac
  shift 2
done

# ask VAR "question" [default]: prompt on a terminal when VAR is empty.
ask() {
  local __var=$1 __q=$2 __def=${3:-} __ans
  [ -n "${!__var}" ] && return 0
  if [ -z "$interactive" ]; then
    [ -n "$__def" ] && { printf -v "$__var" '%s' "$__def"; return 0; }
    return 0
  fi
  if [ -n "$__def" ]; then read -r -p "$__q [$__def]: " __ans; else read -r -p "$__q: " __ans; fi
  printf -v "$__var" '%s' "${__ans:-$__def}"
}
# A value written to .env: one line, and no single quote (values are
# single-quoted, which Compose takes literally).
env_safe() { case $2 in *$'\n'* | *\'* | *$'\r'*) die "$1 must be one line without single quotes" ;; esac; }

# --- Checks ------------------------------------------------------------------
[ "$(id -u)" -eq 0 ] || die "run as root (sudo)"
for c in docker openssl curl flock tar sha256sum useradd usermod getent install shred cmp; do
  command -v "$c" >/dev/null || die "$c is required"
done
docker compose version >/dev/null 2>&1 || die "the Docker Compose plugin is required (docker compose)"
getent group docker >/dev/null || die "the docker group is missing: install Docker first"
[ -f "$checkout/scripts/deploy-remote.sh" ] && [ -f "$checkout/certs/origin-pull-ca.pem" ] ||
  die "run this from a checkout of routevpn-core"
[[ $deploy_user =~ ^[a-z_][a-z0-9_-]{0,30}$ ]] || die "--deploy-user: not a valid user name"

# --- Questions ---------------------------------------------------------------
fresh_env=
[ -e "$etc/.env" ] || fresh_env=1
if [ -n "$fresh_env" ]; then
  host_re='^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$'
  ask app_domain "Dashboard hostname behind Cloudflare (e.g. app.example.com)"
  [[ $app_domain =~ $host_re ]] || die "--app-domain: a hostname is required (e.g. app.example.com)"
  ask api_domain "External API hostname behind Cloudflare (e.g. api.example.com)"
  [[ $api_domain =~ $host_re ]] || die "--api-domain: a hostname is required (e.g. api.example.com)"
  app_domain=${app_domain,,} api_domain=${api_domain,,}
  [ "$app_domain" != "$api_domain" ] || die "--app-domain and --api-domain must be different names"
  ask gateway "DNS-only hostname of the node gateway (not proxied by Cloudflare)"
  [ -n "$gateway" ] || die "--gateway is required: Agents cannot reach the gateway through Cloudflare (ADR-0036)"
  case $gateway in *:*) ;; *) gateway="$gateway:9443" ;; esac
  [[ $gateway =~ ^[A-Za-z0-9.-]+:[0-9]{1,5}$ ]] || die "--gateway: expected HOST[:PORT]"
  case ${gateway%:*} in
    "$app_domain" | "$api_domain") die "--gateway must not be a Cloudflare-proxied name (--app-domain, --api-domain)" ;;
  esac
  ask smtp_host "SMTP relay host"
  [ -n "$smtp_host" ] || die "--smtp-host is required (production refuses to start without a relay)"
  ask smtp_port "SMTP port" 587
  ask smtp_tls "SMTP TLS mode (starttls or tls)" starttls
  case $smtp_tls in starttls | tls) ;; *) die "--smtp-tls: starttls or tls (none is refused in production)" ;; esac
  ask smtp_user "SMTP user name (empty for none)"
  ask smtp_from "Sender address" "RouteVPN <no-reply@$app_domain>"
  ask email_link_base "Base URL for links in e-mails" "https://$app_domain"
  [[ $smtp_port =~ ^[0-9]{1,5}$ ]] || die "--smtp-port: a port number"
  case $email_link_base in https://*) ;; *) die "--email-link-base must be an https URL" ;; esac
  smtp_password=
  if [ -n "$smtp_password_file" ]; then
    smtp_password=$(cat -- "$smtp_password_file")
  elif [ -n "$smtp_user" ] && [ -n "$interactive" ]; then
    read -r -s -p "SMTP password (not shown): " smtp_password
    echo
  fi
  for v in app_domain api_domain gateway smtp_host smtp_user smtp_from smtp_password email_link_base; do env_safe "$v" "${!v}"; done
fi

# --- Deploy user ---------------------------------------------------------------
if id "$deploy_user" >/dev/null 2>&1; then
  say "user $deploy_user exists"
else
  useradd --system --create-home --home-dir "/var/lib/routevpn-$deploy_user" \
    --shell /bin/sh --comment "RouteVPN CI deploy" "$deploy_user"
  say "created user $deploy_user"
fi
# "*": no password, but not locked, so sshd accepts the key.
usermod -p '*' "$deploy_user"
usermod -aG docker "$deploy_user"
deploy_home=$(getent passwd "$deploy_user" | cut -d: -f6)
deploy_group=$(id -gn "$deploy_user")

# --- Directories ---------------------------------------------------------------
# dir PATH MODE OWNER:GROUP
dir() { install -d -m "$2" -o "${3%:*}" -g "${3#*:}" "$1"; }
dir "$etc" 0755 root:root
# The deploy user only needs to traverse the secrets directories (Compose
# checks the files exist); the files themselves are for the containers.
dir "$etc/secrets" 0710 "root:$deploy_group"
dir "$etc/secrets/pki" 0710 "root:$deploy_group"
for d in root issuing nodegw; do dir "$etc/secrets/pki/$d" 0710 "root:$deploy_group"; done
# The deploy command keeps origin-pull-ca.pem in step with the release.
dir "$etc/certs" 0775 "root:$deploy_group"
dir "$base" 0750 "$deploy_user:$deploy_group"
for d in releases shared shared/agent-release state; do dir "$base/$d" 0750 "$deploy_user:$deploy_group"; done
# The API reads the Agent release as UID 65532.
chmod 0755 "$base" "$base/shared" "$base/shared/agent-release"
dir "$backups" 0700 "$deploy_user:$deploy_group"

# --- Application secrets ---------------------------------------------------------
app_secret() { chown "$app_uid:$app_uid" "$1"; chmod 0400 "$1"; }
if [ -e "$etc/secrets/jwt_private_key.pem" ]; then
  say "jwt_private_key.pem exists; left unchanged"
else
  (umask 077 && openssl genpkey -algorithm ed25519 -out "$etc/secrets/jwt_private_key.pem")
  app_secret "$etc/secrets/jwt_private_key.pem"
  say "created the JWT signing key"
fi
if [ -e "$etc/secrets/totp_encryption_key" ]; then
  say "totp_encryption_key exists; left unchanged"
else
  (umask 077 && openssl rand -base64 32 >"$etc/secrets/totp_encryption_key")
  app_secret "$etc/secrets/totp_encryption_key"
  say "created the TOTP encryption key"
fi

# --- .env ----------------------------------------------------------------------
if [ -z "$fresh_env" ]; then
  say "$etc/.env exists; left unchanged"
else
  hex() { openssl rand -hex "$1"; }
  tmp_env=$(mktemp "$etc/.env.XXXXXX")
  {
    echo "# RouteVPN production settings, written by scripts/bootstrap-server.sh"
    echo "# on $(date -u +%Y-%m-%dT%H:%M:%SZ). Reference: docs/operations/configuration.md."
    echo "# The image digests are not here: the deploy command keeps them in"
    echo "# $base/state/images.env."
    echo "LOG_LEVEL=info"
    echo "POSTGRES_USER=routevpn"
    echo "POSTGRES_PASSWORD=$(hex 24)"
    echo "POSTGRES_DB=routevpn"
    echo "POSTGRES_APP_USER=routevpn_app_user"
    echo "POSTGRES_APP_PASSWORD=$(hex 24)"
    echo "# PostgreSQL is on the internal Docker network of this host."
    echo "DATABASE_SSLMODE=disable"
    echo "DATABASE_ALLOW_INSECURE=true"
    echo "VALKEY_PASSWORD=$(hex 24)"
    echo "# Used only with deployments/compose.ha.yaml."
    echo "POSTGRES_REPLICATION_PASSWORD=$(hex 24)"
    echo "VALKEY_REPLICATION_PASSWORD=$(hex 24)"
    echo "VALKEY_SENTINEL_PASSWORD=$(hex 24)"
    echo "VALKEY_SENTINEL_ADMIN_PASSWORD=$(hex 24)"
    echo "SECRETS_DIR=$etc/secrets"
    echo "TLS_CERT_DIR=$etc/certs"
    echo "AGENT_RELEASE_DIR=$base/shared/agent-release"
    echo "PUBLIC_BIND=0.0.0.0"
    echo "NODEGW_BIND=0.0.0.0"
    echo "NODEGW_PORT=${gateway##*:}"
    echo "# The edge's two names (ADR-0036): the dashboard with its whole API,"
    echo "# and the external API, which node setup and the probe use."
    echo "APP_HOST=$app_domain"
    echo "API_HOST=$api_domain"
    echo "PUBLIC_URL=https://$api_domain"
    echo "NODE_SETUP_GATEWAY=$gateway"
    echo "SMTP_HOST='$smtp_host'"
    echo "SMTP_PORT=$smtp_port"
    echo "SMTP_TLS_MODE=$smtp_tls"
    echo "SMTP_USERNAME='$smtp_user'"
    echo "SMTP_PASSWORD='$smtp_password'"
    echo "SMTP_FROM='$smtp_from'"
    echo "AUTH_EMAIL_LINK_BASE_URL=$email_link_base"
    echo "GRAFANA_ADMIN_USER=admin"
    echo "GRAFANA_ADMIN_PASSWORD=$(hex 16)"
  } >"$tmp_env"
  unset smtp_password
  chown "root:$deploy_group" "$tmp_env"
  chmod 0640 "$tmp_env"
  mv "$tmp_env" "$etc/.env"
  say "wrote $etc/.env (random passwords; readable by root and $deploy_user only)"
fi

if [ -e "$etc/deploy.conf" ]; then
  say "$etc/deploy.conf exists; left unchanged"
else
  cat >"$etc/deploy.conf" <<EOF
# Settings of $deploy_bin (docs/operations/ci-deploy.md).
# KEY=value lines; no shell syntax is evaluated.
# Releases kept in $base/releases (at least 2).
KEEP_RELEASES=5
# Compose profiles started with the stack (the bundled Prometheus and Grafana).
COMPOSE_PROFILES=observability
# Where the pre-deploy backup goes.
BACKUP_DIR=$backups
# Encrypt the pre-deploy backup with age to this recipient (recommended).
BACKUP_AGE_RECIPIENT=
# Seconds docker compose waits for the services to become healthy.
WAIT_TIMEOUT=300
# Where scripts/cloudflare-ips.sh reads Cloudflare's ranges (https://;
# empty: https://www.cloudflare.com/ips-v4 and ips-v6).
CLOUDFLARE_IPS_V4_URL=
CLOUDFLARE_IPS_V6_URL=
EOF
  chmod 0644 "$etc/deploy.conf"
  say "wrote $etc/deploy.conf"
fi

# --- Edge certificate (Cloudflare Origin Certificate) ---------------------------
install -m 0644 -o "$deploy_user" -g "$deploy_group" "$checkout/certs/origin-pull-ca.pem" "$etc/certs/origin-pull-ca.pem.new"
mv "$etc/certs/origin-pull-ca.pem.new" "$etc/certs/origin-pull-ca.pem"

# read_pem "what": paste a PEM block on the terminal, print it.
read_pem() {
  local line out=
  printf 'Paste the %s (PEM), it ends at its -----END line:\n' "$1" >&2
  while IFS= read -r line; do
    out+="$line"$'\n'
    case $line in -----END*) break ;; esac
  done
  printf '%s' "$out"
}
pubkey_of_cert() { openssl x509 -in "$1" -noout -pubkey 2>/dev/null; }
pubkey_of_key() { openssl pkey -in "$1" -pubout 2>/dev/null; }
if [ -e "$etc/certs/fullchain.pem" ] && [ -e "$etc/certs/privkey.pem" ]; then
  say "the Origin Certificate is in place; left unchanged"
else
  work=$(mktemp -d /dev/shm/routevpn-origin.XXXXXX 2>/dev/null || mktemp -d)
  trap 'rm -rf "$work"' EXIT
  # The certificate is public and may be committed in certs/fullchain.pem;
  # then only the key is needed here.
  if [ -z "$origin_cert" ] && grep -q -- '-----BEGIN CERTIFICATE-----' "$checkout/certs/fullchain.pem"; then
    origin_cert=$checkout/certs/fullchain.pem
    say "using the Origin Certificate committed in certs/fullchain.pem ($(openssl x509 -in "$origin_cert" -noout -ext subjectAltName 2>/dev/null | tail -n 1 | tr -d ' '))"
  fi
  if [ -z "$origin_cert" ] && [ -n "$interactive" ]; then
    read_pem "Cloudflare Origin Certificate" >"$work/cert.pem"
    origin_cert=$work/cert.pem
  fi
  if [ -z "$origin_key" ] && [ -n "$interactive" ]; then
    stty -echo 2>/dev/null || true
    (umask 077 && read_pem "private key of the Origin Certificate (not shown)" >"$work/key.pem")
    stty echo 2>/dev/null || true
    origin_key=$work/key.pem
  fi
  if [ -z "$origin_cert" ] || [ -z "$origin_key" ]; then
    warn "no Origin Certificate given: Nginx will not start until $etc/certs/fullchain.pem and privkey.pem exist (rerun with --origin-key, and --origin-cert unless certs/fullchain.pem holds it)"
  else
    grep -q '^# PLACEHOLDER - ' "$origin_cert" "$origin_key" && die "that is the repository's placeholder, not the Origin Certificate"
    pc=$(pubkey_of_cert "$origin_cert") || true
    pk=$(pubkey_of_key "$origin_key") || true
    [ -n "$pc" ] || die "the Origin Certificate is not a PEM certificate"
    [ -n "$pk" ] || die "the Origin Certificate key is not a PEM private key"
    [ "$pc" = "$pk" ] || die "the key does not belong to the Origin Certificate"
    openssl x509 -in "$origin_cert" -noout -checkend 0 >/dev/null || die "the Origin Certificate has expired"
    while IFS= read -r h; do
      openssl x509 -in "$origin_cert" -noout -checkhost "$h" 2>/dev/null | grep -q 'does match' ||
        die "the Origin Certificate does not cover $h"
    done < <(sed -n 's/^\(APP_HOST\|API_HOST\)=//p' "$etc/.env")
    install -m 0644 -o root -g root "$origin_cert" "$etc/certs/fullchain.pem"
    install -m 0640 -o root -g "$nginx_gid" "$origin_key" "$etc/certs/privkey.pem"
    say "installed the Origin Certificate ($(openssl x509 -in "$origin_cert" -noout -enddate))"
  fi
  rm -rf "$work"
  trap - EXIT
fi

# --- Node PKI --------------------------------------------------------------------
pki_files="root/root.crt issuing/issuing.crt issuing/issuing.key nodegw/server.crt nodegw/server.key"
pki_complete() { local f; for f in $pki_files; do [ -e "$etc/secrets/pki/$f" ] || return 1; done; }
# check_pki DIR: the files chain to the root and each key fits its certificate.
check_pki() {
  local d=$1 f
  for f in $pki_files; do [ -f "$d/$f" ] || die "$d/$f is missing"; done
  openssl verify -CAfile "$d/root/root.crt" "$d/issuing/issuing.crt" >/dev/null ||
    die "issuing.crt does not chain to root.crt"
  openssl verify -CAfile "$d/root/root.crt" -untrusted "$d/issuing/issuing.crt" "$d/nodegw/server.crt" >/dev/null ||
    die "server.crt does not chain to the issuing CA"
  [ "$(pubkey_of_cert "$d/issuing/issuing.crt")" = "$(pubkey_of_key "$d/issuing/issuing.key")" ] ||
    die "issuing.key does not belong to issuing.crt"
  [ "$(pubkey_of_cert "$d/nodegw/server.crt")" = "$(pubkey_of_key "$d/nodegw/server.key")" ] ||
    die "server.key does not belong to server.crt"
}
install_pki() {
  local d=$1 f
  for f in root/root.crt issuing/issuing.crt nodegw/server.crt; do
    install -m 0444 -o root -g root "$d/$f" "$etc/secrets/pki/$f"
  done
  for f in issuing/issuing.key nodegw/server.key; do
    install -m 0400 -o "$app_uid" -g "$app_uid" "$d/$f" "$etc/secrets/pki/$f"
  done
}
if pki_complete; then
  say "the node PKI is in place; left unchanged"
elif [ -n "$pki_dir" ]; then
  [ -e "$pki_dir/root/root.key" ] &&
    warn "$pki_dir/root/root.key exists: it is NOT copied; keep it offline and remove it from this host"
  check_pki "$pki_dir"
  install_pki "$pki_dir"
  say "installed the node PKI from $pki_dir"
elif [ -n "$generate_pki" ]; then
  [ -n "$interactive" ] || die "--generate-pki needs a terminal: the root key must be copied off by hand"
  [ -n "$image" ] || die "--generate-pki needs --image (the Core image, which carries the admin CLI)"
  gw_host=$gateway
  [ -n "$gw_host" ] || gw_host=$(sed -n 's/^NODE_SETUP_GATEWAY=//p' "$etc/.env" | tr -d "'")
  gw_host=${gw_host%:*}
  [ -n "$gw_host" ] || die "--generate-pki needs --gateway"
  [ -d /dev/shm ] || die "/dev/shm is needed so the root key never touches the disk"
  work=$(mktemp -d /dev/shm/routevpn-pki.XXXXXX)
  trap 'find "$work" -type f -exec shred -u {} + 2>/dev/null; rm -rf "$work"' EXIT
  admin() { docker run --rm --network none --user 0:0 -v "$work:/pki" "$image" /app/admin pki "$@"; }
  admin init-root --out /pki/root --name "RouteVPN Root CA"
  admin issue-intermediate --root-dir /pki/root --out /pki/issuing --name "RouteVPN Node Issuing CA $(date -u +%Y)"
  ips=()
  [ -n "$gateway_ip" ] && ips=(--ip "$gateway_ip")
  admin issue-server --ca-dir /pki/issuing --out /pki/nodegw --dns "$gw_host" "${ips[@]}"
  check_pki "$work"
  echo
  echo "  The root CA key is in RAM only: $work/root/root.key"
  echo "  Copy it to offline storage now (encrypted, two copies), e.g. from your machine:"
  echo "    scp root@<this host>:$work/root/root.key ./routevpn-root.key"
  echo "  It is needed again only to issue the next issuing CA (docs/operations/pki.md)."
  echo "  The PKI is installed only after you confirm; if this stops first, it is"
  echo "  all erased and nothing is installed."
  ans=''
  while [ "$ans" != moved ]; do
    read -r -p "  Type \"moved\" once it is copied off (it is erased then): " ans ||
      die "stopped before the root key was copied off: the new PKI was erased and not installed"
  done
  install_pki "$work"
  find "$work" -type f -exec shred -u {} +
  rm -rf "$work"
  trap - EXIT
  say "installed the node PKI (gateway certificate for $gw_host)"
  say "erased the root key from this host"
else
  warn "no node PKI: nodegw will not start until $etc/secrets/pki holds it (rerun with --pki-dir, see docs/operations/pki.md#production-setup)"
fi

# --- Deploy command and the CI key -------------------------------------------------
if [ -e "$deploy_bin" ] && cmp -s "$checkout/scripts/deploy-remote.sh" "$deploy_bin"; then
  say "$deploy_bin is up to date"
else
  install -D -m 0755 -o root -g root "$checkout/scripts/deploy-remote.sh" "$deploy_bin"
  say "installed $deploy_bin"
fi

if [ -n "$generate_ci_key" ]; then
  [ -n "$interactive" ] || die "--generate-ci-key needs a terminal (the private key is printed once)"
  [ -z "$ci_pubkey" ] || die "give either --ci-pubkey or --generate-ci-key"
  command -v ssh-keygen >/dev/null || die "ssh-keygen is required"
  kd=$(mktemp -d /dev/shm/routevpn-ci.XXXXXX 2>/dev/null || mktemp -d)
  ssh-keygen -q -t ed25519 -N '' -C "routevpn-ci-deploy" -f "$kd/key"
  ci_pubkey=$(cat "$kd/key.pub")
  echo
  echo "  Store this private key as the GitHub Environment secret DEPLOY_SSH_KEY"
  echo "  (environment \"production\"). It is not kept on this host."
  echo
  cat "$kd/key"
  echo
  shred -u "$kd/key" 2>/dev/null || rm -f "$kd/key"
  rm -rf "$kd"
fi
if [ -n "$ci_pubkey" ]; then
  [ -f "$ci_pubkey" ] && ci_pubkey=$(head -n 1 -- "$ci_pubkey")
  [[ $ci_pubkey =~ ^(ssh-ed25519|ecdsa-sha2-nistp256|ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|ssh-rsa)\ [A-Za-z0-9+/=]+(\ [^\"]*)?$ ]] ||
    die "--ci-pubkey: not an OpenSSH public key"
  [[ -z $ci_from || $ci_from =~ ^[0-9A-Fa-f.:/,*?]+$ ]] || die "--ci-from: addresses or CIDRs, comma-separated"
  cmd=$deploy_bin
  # Tests move the directories; the forced command must then move with them
  # (sshd passes no client environment).
  for v in ROUTEVPN_ETC_DIR ROUTEVPN_BASE_DIR; do
    if [ -n "${!v:-}" ]; then
      [[ ${!v} =~ ^/[A-Za-z0-9._/-]+$ ]] || die "$v: a plain absolute path"
      cmd="$v=${!v} $cmd"
    fi
  done
  opts="restrict,command=\"$cmd\""
  [ -n "$ci_from" ] && opts="$opts,from=\"$ci_from\""
  keybody=$(awk '{print $1" "$2}' <<<"$ci_pubkey")
  dir "$deploy_home/.ssh" 0755 root:root
  ak=$deploy_home/.ssh/authorized_keys
  touch "$ak"
  chown root:root "$ak"
  chmod 0644 "$ak"
  if grep -qF -- "$keybody" "$ak"; then
    say "the CI key is already authorised"
  else
    printf '%s %s\n' "$opts" "$ci_pubkey" >>"$ak"
    say "authorised the CI key for $deploy_user (it can only run $deploy_bin)"
  fi
else
  [ -s "$deploy_home/.ssh/authorized_keys" ] ||
    warn "no CI key: rerun with --ci-pubkey FILE or --generate-ci-key"
fi

# --- What is left -----------------------------------------------------------------
host_key="<this host's SSH host key: ssh-keyscan it from a trusted network>"
for k in /etc/ssh/ssh_host_ed25519_key.pub /etc/ssh/ssh_host_ecdsa_key.pub; do
  [ -r "$k" ] && { host_key=$(awk '{print $1" "$2}' "$k"); break; }
done
public_url=$(sed -n 's/^PUBLIC_URL=//p' "$etc/.env")
app_host=$(sed -n 's/^APP_HOST=//p' "$etc/.env")
api_host=$(sed -n 's/^API_HOST=//p' "$etc/.env")
cat <<EOF

Done. Still to do (docs/operations/ci-deploy.md):
  1. GitHub, repository settings:
     - Environment "production": deployment tags v*, secret DEPLOY_SSH_KEY,
       variables DEPLOY_HOST (this host's address), DEPLOY_PORT (if not 22),
       DEPLOY_USER=$deploy_user, PUBLIC_URL=$public_url,
       APP_URL=https://$app_host and
       DEPLOY_KNOWN_HOSTS:
         <DEPLOY_HOST> $host_key
       (write it as [host]:port when the port is not 22)
     - repository variable DEPLOY_ENABLED=true
  2. Firewall: 80/443 from Cloudflare only, SSH from the CI runners and admin
     networks, the gateway port from the VPN nodes (docs/operations/deployment.md).
  3. Cloudflare: proxied records for $app_host and $api_host, Full
     (strict), Authenticated Origin Pulls; DNS-only record for the gateway.
  4. Agent release for new nodes, as $deploy_user:
       AGENT_RELEASE_DIR=$base/shared/agent-release scripts/fetch-agent-release.sh vX.Y.Z
  5. Push a vX.Y.Z tag on main. After the first deploy, create the first
     administrator (docs/operations/installation.md#first-administrator).
EOF
