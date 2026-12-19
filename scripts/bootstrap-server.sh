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
# certificates, PKI, deploy.conf, backup.env, the systemd units and their
# drop-ins), it only adds what is missing. The one exception is the deploy
# command (/usr/local/bin/routevpn-deploy), which is replaced by the
# checkout's scripts/deploy-remote.sh so that rerunning the script from a
# newer release updates it.
#
# What it sets up:
#   /etc/routevpn/.env            production settings, random passwords
#   /etc/routevpn/deploy.conf     settings of the deploy command
#   /etc/routevpn/backup.env      settings of the scheduled backups
#   /etc/routevpn/secrets/        jwt_private_key.pem, totp_encryption_key,
#                                 pki/{root/root.crt,issuing/*,nodegw/*},
#                                 alertmanager/ (smtp_password when the relay
#                                 has one)
#   /etc/routevpn/certs/          Cloudflare Origin Certificate (fullchain.pem,
#                                 privkey.pem) and origin-pull-ca.pem
#   /opt/routevpn/                releases/, current -> releases/<tag>-<time>,
#                                 shared/agent-release/, state/
#   /var/backups/routevpn/        logical dumps: the daily one and the one the
#                                 deploy command takes before an upgrade
#   /etc/systemd/system/          routevpn-*.service and .timer from
#                                 deployments/systemd (the backups), with a
#                                 drop-in each that points the job at
#                                 /opt/routevpn/current; a timer is enabled
#                                 by the run that installs its unit file; a
#                                 unit exactly as an earlier release had it,
#                                 corrected since, is replaced
#                                 (scripts/lib/units.sh,
#                                 docs/operations/backup-restore.md)
#   user "deploy" (--deploy-user) in the docker group, whose only SSH key runs
#   /usr/local/bin/routevpn-deploy and nothing else.
# /etc/routevpn stays mode 0755: the deploy user reads .env and deploy.conf
# there. What is secret in it is protected file by file.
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
#   --alert-email ADDRESS    who receives the alerts by e-mail, through the
#                            same relay (ALERT_EMAIL_TO; several: commas).
#                            Without it no alert is mailed, and the closing
#                            list says so.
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
#                            directory for you to copy off, then erased. The
#                            gateway certificate is made for 397 days, the
#                            longest the admin CLI issues.
#   --gateway-ip IP[,IP]     extra addresses for the gateway certificate
#   --image REF              Core image for --generate-pki and
#                            --renew-gateway-cert
#                            (ghcr.io/rtlbd/routevpn-core:vX.Y.Z; docker login
#                            ghcr.io first if the package is private)
#   --backup-recipient AGE1...
#                            age recipient the backups are encrypted to: the
#                            public key that age-keygen prints on another
#                            machine, where the private key stays. Written to
#                            backup.env when that file is new; without it the
#                            dumps are not encrypted and nothing can be copied
#                            off the host.
#   --ci-pubkey FILE|KEY     public key of the CI deploy key
#   --generate-ci-key        make the CI key pair here and print the private
#                            key once (terminal only), for the GitHub secret
#   --ci-from CIDRS          only accept the CI key from these addresses
#                            (comma-separated; sshd from= syntax)
#   --deploy-user NAME       default deploy
#   --non-interactive        never prompt; fail on a missing required value
#
# One more mode, which does nothing of the above:
#   --renew-gateway-cert     issue a new certificate for the node gateway (397
#                            days) from the issuing CA on this host, for the
#                            names of the current one (or --gateway and
#                            --gateway-ip), and put it in place. nodegw picks
#                            it up without a restart. The image is --image,
#                            else the deployed one. Run it from
#                            /opt/routevpn/current before the certificate
#                            expires (docs/operations/pki.md).
#
# For tests only: ROUTEVPN_ETC_DIR, ROUTEVPN_BASE_DIR, ROUTEVPN_BACKUP_DIR,
# ROUTEVPN_DEPLOY_BIN and ROUTEVPN_SYSTEMD_DIR move the directories and the
# installed command.
set -euo pipefail
umask 022
export LC_ALL=C

cd "$(dirname "$0")/.."
checkout=$PWD

etc=${ROUTEVPN_ETC_DIR:-/etc/routevpn}
base=${ROUTEVPN_BASE_DIR:-/opt/routevpn}
backups=${ROUTEVPN_BACKUP_DIR:-/var/backups/routevpn}
deploy_bin=${ROUTEVPN_DEPLOY_BIN:-/usr/local/bin/routevpn-deploy}
systemd_dir=${ROUTEVPN_SYSTEMD_DIR:-/etc/systemd/system}
# The UID/GID the Core containers run as (distroless nonroot) and the edge's
# nginx group.
app_uid=65532
nginx_gid=101
# The UID Alertmanager runs as (prom/alertmanager: nobody); it reads the
# files in secrets/alertmanager (configs/alertmanager/entrypoint.sh).
alert_uid=65534
# Days the gateway certificate is issued for: the most "admin pki
# issue-server --days" accepts (cmd/admin/pki.go). Nothing renews it by
# itself, so it is made to last.
gw_cert_days=397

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
alert_email=''
origin_cert=''
origin_key=''
pki_dir=''
generate_pki=''
image=''
ci_pubkey=''
generate_ci_key=''
ci_from=''
backup_recipient=''
renew_gateway_cert=''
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
    --renew-gateway-cert) renew_gateway_cert=1; shift; continue ;;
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
    --alert-email) alert_email=$val ;;
    --origin-cert) origin_cert=$val ;;
    --origin-key) origin_key=$val ;;
    --pki-dir) pki_dir=$val ;;
    --image) image=$val ;;
    --ci-pubkey) ci_pubkey=$val ;;
    --ci-from) ci_from=$val ;;
    --backup-recipient) backup_recipient=$val ;;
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

# A value that Alertmanager's configuration is made from (configs/alertmanager/
# entrypoint.sh refuses the same, and then the first deploy would fail after
# the migration): no control character, a TAB included, and no "{{", which
# Alertmanager would read as a template.
am_safe() {
  [ "$(printf '%s' "$2" | tr -d '\001-\037\177')" = "$2" ] || die "$1 must be one line without control characters (a TAB is one)"
  case $2 in *'{{'*) die "$1 must not contain {{" ;; esac
}

# --- Checks ------------------------------------------------------------------
[ "$(id -u)" -eq 0 ] || die "run as root (sudo)"
for c in docker openssl curl flock tar sha256sum useradd usermod getent install shred cmp; do
  command -v "$c" >/dev/null || die "$c is required"
done
# age encrypts the backups, their off-host copies and the copy of the secrets
# (scripts/backup.sh, offsite-copy.sh, secrets-backup.sh).
# Renewing the gateway certificate uses none of them.
[ -n "$renew_gateway_cert" ] || command -v age >/dev/null ||
  die "age is required (for example: apt-get install age): the backups and the copy of the secrets are encrypted with it"
docker compose version >/dev/null 2>&1 || die "the Docker Compose plugin is required (docker compose)"
getent group docker >/dev/null || die "the docker group is missing: install Docker first"
[ -f "$checkout/scripts/deploy-remote.sh" ] && [ -f "$checkout/certs/origin-pull-ca.pem" ] &&
  [ -f "$checkout/deployments/systemd/routevpn-backup.service" ] ||
  die "run this from a checkout of routevpn-core"
[[ $deploy_user =~ ^[a-z_][a-z0-9_-]{0,30}$ ]] || die "--deploy-user: not a valid user name"

# --- Certificate helpers ---------------------------------------------------------
pubkey_of_cert() { openssl x509 -in "$1" -noout -pubkey 2>/dev/null; }
pubkey_of_key() { openssl pkey -in "$1" -pubout 2>/dev/null; }
pki=$etc/secrets/pki
pki_files="root/root.crt issuing/issuing.crt issuing/issuing.key nodegw/server.crt nodegw/server.key"
pki_complete() { local f; for f in $pki_files; do [ -e "$pki/$f" ] || return 1; done; }
gw_crt=$pki/nodegw/server.crt
gw_key=$pki/nodegw/server.key
# gw_cert_dates: the last day of the installed gateway certificate
# (gw_expiry, YYYY-MM-DD) and the days until then, rounded (gw_days_left).
# Fails when there is no certificate.
gw_expiry='' gw_days_left=''
gw_cert_dates() {
  local end
  end=$(openssl x509 -in "$gw_crt" -noout -enddate 2>/dev/null) || return 1
  end=${end#notAfter=}
  gw_expiry=$(date -u -d "$end" +%Y-%m-%d)
  gw_days_left=$((($(date -u -d "$end" +%s) - $(date +%s) + 43200) / 86400))
}
# What an operator runs to renew it: from the running release, which carries
# this script.
renew_cmd="sudo $base/current/scripts/bootstrap-server.sh --renew-gateway-cert"

# --- Renewing the gateway certificate (a mode of its own) ---------------------------
if [ -n "$renew_gateway_cert" ]; then
  pki_complete || die "--renew-gateway-cert: the node PKI is not in $pki (docs/operations/pki.md#production-setup)"
  if [ -z "$image" ] && [ -r "$base/state/images.env" ]; then
    image=$(sed -n 's/^ROUTEVPN_IMAGE=//p' "$base/state/images.env" | tail -n 1)
  fi
  [ -n "$image" ] || die "--renew-gateway-cert needs --image before the first deploy (the Core image, which carries the admin CLI)"
  # The names and addresses of the current certificate, unless others are given.
  dns='' ips=''
  while IFS= read -r san; do
    case $san in
      DNS:*) dns+=${dns:+,}${san#DNS:} ;;
      "IP Address:"*) ips+=${ips:+,}${san#IP Address:} ;;
    esac
  done < <(openssl x509 -in "$gw_crt" -noout -ext subjectAltName 2>/dev/null | tail -n +2 | tr ',' '\n' | sed 's/^ *//')
  [ -z "$gateway" ] || dns=${gateway%:*}
  [ -z "$gateway_ip" ] || ips=$gateway_ip
  [ -n "$dns$ips" ] || die "cannot read the names of the current gateway certificate ($gw_crt): give --gateway"
  # Beside the certificate, not in /dev/shm: the Docker daemon must see the
  # directory, and the key ends up on this file system anyway.
  new=$(mktemp -d "$pki/nodegw/.renew.XXXXXX")
  trap 'rm -rf "$new"' EXIT
  args=(--ca-dir /pki/issuing --out /pki/new --days "$gw_cert_days")
  [ -z "$dns" ] || args+=(--dns "$dns")
  [ -z "$ips" ] || args+=(--ip "$ips")
  docker run --rm --network none --user 0:0 -v "$pki/issuing:/pki/issuing:ro" -v "$new:/pki/new" \
    "$image" /app/admin pki issue-server "${args[@]}"
  [ -s "$new/server.crt" ] && [ -s "$new/server.key" ] || die "the admin CLI wrote no certificate; nothing was changed"
  openssl verify -CAfile "$pki/root/root.crt" -untrusted "$pki/issuing/issuing.crt" "$new/server.crt" >/dev/null ||
    die "the new certificate does not chain to the root CA; nothing was changed"
  [ "$(pubkey_of_cert "$new/server.crt")" = "$(pubkey_of_key "$new/server.key")" ] ||
    die "the new key does not belong to the new certificate; nothing was changed"
  # Written into the two files that are there (the same inodes, owner and
  # mode): Compose mounts them into nodegw one by one, and a new file put in
  # their place would not be seen before the container is made again. The key
  # first; nodegw ignores a pair that does not fit and looks again 30 s later.
  cp -p "$gw_key" "$new/previous.key"
  cp -p "$gw_crt" "$new/previous.crt"
  if ! { cat "$new/server.key" >"$gw_key" && cat "$new/server.crt" >"$gw_crt"; }; then
    put_back=1
    cat "$new/previous.key" >"$gw_key" || put_back=''
    cat "$new/previous.crt" >"$gw_crt" || put_back=''
    [ -z "$put_back" ] || die "could not write the new certificate; the previous one was put back"
    # The saved pair is all that is left of the previous one: keep it.
    trap - EXIT
    rm -f "$new/server.key" "$new/server.crt"
    die "could not write the new certificate, and could not put the previous one back either: $gw_key and $gw_crt may not fit each other now, and nodegw would not start with them. The previous pair is kept in $new (previous.key, previous.crt). Find out why the files cannot be written, then as root: cat $new/previous.key >$gw_key && cat $new/previous.crt >$gw_crt && rm -r $new"
  fi
  rm -rf "$new"
  trap - EXIT
  gw_cert_dates
  say "renewed the node gateway certificate: valid until $gw_expiry ($gw_days_left days) for ${dns}${dns:+${ips:+, }}${ips}"
  [ "$gw_days_left" -ge $((gw_cert_days - 2)) ] ||
    warn "that is less than $gw_cert_days days because the issuing CA ends then: issue a new issuing CA before it does (docs/operations/pki.md)"
  gw_addr=$(sed -n 's/^NODE_SETUP_GATEWAY=//p' "$etc/.env" 2>/dev/null | tail -n 1 | tr -d "'\"") || gw_addr=''
  say "nodegw reads it within 30 seconds of the next connection; no restart, no deploy. To see it:"
  say "  openssl s_client -connect ${gw_addr:-<gateway host:port>} </dev/null 2>/dev/null | openssl x509 -noout -enddate"
  say "next renewal before $gw_expiry: $renew_cmd"
  say "the copy of the secrets still holds the old certificate: make a new one (scripts/secrets-backup.sh)"
  exit 0
fi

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
  ask alert_email "Address that receives the alerts by e-mail (empty: no alert e-mail)"
  case $alert_email in
    '' | *[!\ ]@[!\ ]*) ;;
    *) die "--alert-email: an e-mail address (several: separated by commas)" ;;
  esac
  for v in app_domain api_domain gateway smtp_host smtp_user smtp_from smtp_password email_link_base alert_email; do env_safe "$v" "${!v}"; done
  am_safe --alert-email "$alert_email"
  am_safe --smtp-from "$smtp_from"
  am_safe --smtp-user "$smtp_user"
  if [ -n "$alert_email" ]; then
    # What Alertmanager also wants before it mails an alert.
    case $smtp_from in *@*) ;; *) die "--smtp-from: an address is required to send the alerts by e-mail" ;; esac
    case $smtp_host in *[!A-Za-z0-9.:_-]*) die "--smtp-host: a host name or an address" ;; esac
  fi
fi
# The recipient of the backups is written when backup.env is new.
fresh_backup_env=
[ -e "$etc/backup.env" ] || fresh_backup_env=1
if [ -n "$fresh_backup_env" ]; then
  ask backup_recipient "age recipient the backups are encrypted to (age1..., from age-keygen on another machine; empty to set it later)"
fi
if [ -n "$backup_recipient" ]; then
  if ! [[ $backup_recipient =~ ^age1[a-z0-9]+$ ]] || ! age -r "$backup_recipient" </dev/null >/dev/null 2>&1; then
    die "--backup-recipient: not an age recipient (the public key that age-keygen prints, age1...)"
  fi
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
# Alertmanager's secret files, each optional: smtp_password, webhook_url,
# heartbeat_url (docs/operations/monitoring.md#alert-delivery). The files are
# 0400 for its user; secrets/ above keeps everyone else out.
dir "$etc/secrets/alertmanager" 0755 root:root
# The deploy command keeps origin-pull-ca.pem in step with the release.
dir "$etc/certs" 0775 "root:$deploy_group"
dir "$base" 0750 "$deploy_user:$deploy_group"
for d in releases shared shared/agent-release state; do dir "$base/$d" 0750 "$deploy_user:$deploy_group"; done
# The API reads the Agent release as UID 65532.
chmod 0755 "$base" "$base/shared" "$base/shared/agent-release"
# The logical dumps: the deploy command writes its pre-deploy dump here as
# $deploy_user, the daily timer writes as root, and the off-host copy reads
# both as root (scripts/lib/offsite.sh).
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
  # The content is the operator's. The owner and mode are set again: the
  # deploy user must read the file, and its group has another number on a
  # host where the file came from the copy of the secrets.
  chown "root:$deploy_group" "$etc/.env"
  chmod 0640 "$etc/.env"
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
    echo "# How long a configuration a customer saved keeps working without being"
    echo "# used. Raise or lower it with the address pool sizes in mind (ADR-0028)."
    echo "VPN_PEER_IDLE_TTL=720h"
    echo "SMTP_HOST='$smtp_host'"
    echo "SMTP_PORT=$smtp_port"
    echo "SMTP_TLS_MODE=$smtp_tls"
    echo "SMTP_USERNAME='$smtp_user'"
    echo "SMTP_PASSWORD='$smtp_password'"
    echo "SMTP_FROM='$smtp_from'"
    echo "AUTH_EMAIL_LINK_BASE_URL=$email_link_base"
    echo "# Who receives the alerts by e-mail, through the relay above (several:"
    echo "# commas). Empty: no alert e-mail (docs/operations/monitoring.md#alert-delivery)."
    echo "ALERT_EMAIL_TO='$alert_email'"
    echo "GRAFANA_ADMIN_USER=admin"
    echo "GRAFANA_ADMIN_PASSWORD=$(hex 16)"
  } >"$tmp_env"
  # Alertmanager sends through the same relay and reads the password from a
  # file of its own.
  if [ -n "$smtp_password" ] && [ ! -e "$etc/secrets/alertmanager/smtp_password" ]; then
    (umask 077 && printf '%s' "$smtp_password" >"$etc/secrets/alertmanager/smtp_password")
    chown "$alert_uid:$alert_uid" "$etc/secrets/alertmanager/smtp_password"
    chmod 0400 "$etc/secrets/alertmanager/smtp_password"
    say "wrote Alertmanager's copy of the SMTP password"
  fi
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
# Compose profiles started with the stack: the bundled Prometheus and
# Alertmanager. Add ",grafana" for Grafana as well (optional, ADR-0047).
COMPOSE_PROFILES=observability
# Where the pre-deploy backup goes (the daily dump goes there too).
BACKUP_DIR=$backups
# Encrypt the pre-deploy backup with age to this recipient. Empty: the
# recipient of the scheduled backups, BACKUP_AGE_RECIPIENT in
# $etc/backup.env.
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

# --- Scheduled backups ------------------------------------------------------------
# backup.env: what the backup, restore and off-host scripts need to act on
# the deployed stack, whether a timer or an operator starts them.
compose_files="--env-file $etc/.env --env-file $base/state/images.env -f compose.yaml -f deployments/compose.production.yaml"
if [ -z "$fresh_backup_env" ]; then
  say "$etc/backup.env exists; left unchanged"
  grep -q -- "--env-file $base/state/images.env" "$etc/backup.env" ||
    warn "COMPOSE_FILES in $etc/backup.env does not name $base/state/images.env: a restore could not start the deployed images. On this host it should be: COMPOSE_FILES=\"$compose_files\""
else
  # Dumps that are here already (a host prepared by an earlier release): the
  # retention that this file turns on reaches them. Said in the closing list.
  old_dumps=$(find "$backups/" -maxdepth 1 -type f -name 'routevpn-*.dump*' 2>/dev/null | wc -l) || old_dumps=0
  cat >"$etc/backup.env" <<EOF
# Settings of the scheduled backups (the routevpn-*.service units) and of
# scripts/backup.sh, restore.sh, pitr-*.sh and offsite-*.sh when you run
# them yourself (docs/operations/backup-restore.md). KEY=value lines, read
# by systemd and by a shell; no secrets here.
#
# The docker compose arguments of the deployed stack: its settings, and the
# images of the running release by digest. The scripts are started in
# $base/current, so compose.yaml is the running release's.
COMPOSE_FILES="$compose_files"
# Encrypt the dumps and everything that is copied off the host with age to
# this recipient (age1..., the public key). Its private key stays off this
# host. The deploy command's backup uses it too.
BACKUP_AGE_RECIPIENT="$backup_recipient"
# Days a logical dump stays in $backups (empty: for ever).
BACKUP_KEEP_DAYS=14
EOF
  chmod 0644 "$etc/backup.env"
  say "wrote $etc/backup.env"
fi
recipient=$(sed -n 's/^BACKUP_AGE_RECIPIENT=//p' "$etc/backup.env" | tail -n 1 | tr -d "'\"")
[ -z "$backup_recipient" ] || [ "$backup_recipient" = "$recipient" ] ||
  warn "--backup-recipient was not applied: $etc/backup.env exists. Edit BACKUP_AGE_RECIPIENT there."

# The units of deployments/systemd as they are, and for each service a
# drop-in that points it at the running release. A file that exists is
# replaced only when it is exactly an earlier release's unit that this one
# corrects (scripts/lib/units.sh); any other that differs from this
# checkout's is reported.
# shellcheck source=scripts/lib/units.sh
. "$checkout/scripts/lib/units.sh"
[ -d "$systemd_dir" ] || dir "$systemd_dir" 0755 root:root
new_timers=()
units_new=''
units_replaced=()
for unit in "$checkout"/deployments/systemd/routevpn-*.service "$checkout"/deployments/systemd/routevpn-*.timer; do
  name=${unit##*/}
  if [ ! -e "$systemd_dir/$name" ]; then
    install -m 0644 -o root -g root "$unit" "$systemd_dir/$name"
    units_new=1
    case $name in *.timer) new_timers+=("$name") ;; esac
  elif cmp -s "$unit" "$systemd_dir/$name"; then
    :
  elif unit_superseded "$systemd_dir/$name"; then
    install -m 0644 -o root -g root "$unit" "$systemd_dir/$name"
    units_new=1
    units_replaced+=("$name")
    say "replaced $systemd_dir/$name of an earlier release with this release's"
  else
    warn "$systemd_dir/$name differs from this release's; left unchanged (to take the release's: install -m 0644 $unit $systemd_dir/$name && systemctl daemon-reload)"
  fi
  case $name in *.timer) continue ;; esac
  dropin=$systemd_dir/$name.d/10-routevpn-release.conf
  [ ! -e "$dropin" ] || continue
  dir "$systemd_dir/$name.d" 0755 root:root
  cat >"$dropin" <<EOF
# Written by scripts/bootstrap-server.sh for a host that CI deploys to
# (ADR-0037): the job runs the scripts of the running release. A rerun does
# not replace this file; your own settings go in another drop-in
# (systemctl edit $name).
[Unit]
# Nothing to do before the first deploy.
ConditionPathExists=$base/current/compose.yaml

[Service]
WorkingDirectory=$base/current
EOF
  chmod 0644 "$dropin"
  units_new=1
done
say "the backup units are in $systemd_dir"

# The timers. This run enables only the ones whose unit file it installed.
# A timer that was there before is the operator's: one that was turned off
# (the pruning one, to keep older base backups) stays off, and the closing
# list shows the state of each. The two off-host ones need their settings and
# a recipient first (docs/operations/backup-restore.md#off-host-copies).
# routevpn-backup-runner.timer keeps the dashboard's backup runner running
# (ADR-0042).
local_timers=(routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer routevpn-backup.timer
  routevpn-backup-runner.timer)
offsite_timers=(routevpn-offsite-wal.timer routevpn-offsite.timer)
timers=("${local_timers[@]}")
offsite=''
if [ -e "$etc/offsite.env" ] && [ -n "$recipient" ]; then
  offsite=1
  timers+=("${offsite_timers[@]}")
elif [ -e "$etc/offsite.env" ]; then
  warn "$etc/offsite.env exists but BACKUP_AGE_RECIPIENT in $etc/backup.env is empty: nothing leaves the host unencrypted, so the off-host timers stay off"
fi
# The bucket's credentials are in that file, and $etc is open to every user.
offsite_env_open=''
if [ -e "$etc/offsite.env" ]; then
  offsite_env_mode=$(stat -c '%a %U:%G' "$etc/offsite.env")
  case $offsite_env_mode in
    [0-7]00\ root:*) ;;
    *)
      offsite_env_open=$offsite_env_mode
      warn "$etc/offsite.env is $offsite_env_mode: it holds the bucket's credentials and should be 600 root:root (chown root:root $etc/offsite.env && chmod 0600 $etc/offsite.env)"
      ;;
  esac
fi
to_enable=()
for t in "${timers[@]}"; do
  case " ${new_timers[*]} " in *" $t "*) to_enable+=("$t") ;; esac
done
have_systemd=''
if [ -d /run/systemd/system ] && command -v systemctl >/dev/null; then have_systemd=1; fi
if [ -n "$have_systemd" ] && [ -n "$units_new" ]; then
  systemctl daemon-reload || warn "systemctl daemon-reload failed: systemd does not see the new units yet"
fi
if [ ${#to_enable[@]} -gt 0 ]; then
  timers_cmd="systemctl daemon-reload && systemctl enable --now ${to_enable[*]}"
  if [ -z "$have_systemd" ]; then
    warn "systemd is not running here, so no backup is scheduled; on a host with systemd: $timers_cmd"
  elif systemctl -q enable --now "${to_enable[@]}"; then
    say "enabled the backup timers: ${to_enable[*]}"
  else
    warn "could not enable the backup timers; no backup is scheduled until this works: $timers_cmd"
  fi
else
  say "the backup timers were installed before; not changed (their state is in the list below)"
fi
# A replaced service's timer that is enabled may never have started (the
# runner's, while its unit was refused): start it now; starting a running
# timer changes nothing.
for u in "${units_replaced[@]}"; do
  case $u in *.service) ;; *) continue ;; esac
  t=${u%.service}.timer
  if [ -z "$have_systemd" ] || ! systemctl is-enabled "$t" >/dev/null 2>&1; then continue; fi
  if systemctl start "$t"; then
    say "started $t"
  else
    warn "could not start $t: systemctl start $t"
  fi
done
# timer_state NAME: what systemd says about a timer (enabled, disabled,
# masked, ...), or "unknown" where it cannot be asked.
timer_state() {
  local st=''
  if [ -n "$have_systemd" ]; then st=$(systemctl is-enabled "$1" 2>/dev/null) || true; fi
  st=${st%%$'\n'*}
  printf '%s\n' "${st:-unknown}"
}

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
  admin issue-server --ca-dir /pki/issuing --out /pki/nodegw --days "$gw_cert_days" --dns "$gw_host" "${ips[@]}"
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

# todo "first line" ["further line" ...] adds one numbered item to the closing
# list. A new step is one more call, placed where the operator should do it.
todo_text=''
todo_count=0
todo() {
  local line
  todo_count=$((todo_count + 1))
  printf -v line '%3d. %s' "$todo_count" "$1"
  todo_text+=$line$'\n'
  shift
  for line in "$@"; do todo_text+="     $line"$'\n'; done
}

todo "GitHub, repository settings:" \
  "- Environment \"production\": deployment tags v*, secret DEPLOY_SSH_KEY," \
  "  variables DEPLOY_HOST (this host's address), DEPLOY_PORT (if not 22)," \
  "  DEPLOY_USER=$deploy_user, PUBLIC_URL=$public_url," \
  "  APP_URL=https://$app_host and" \
  "  DEPLOY_KNOWN_HOSTS:" \
  "    <DEPLOY_HOST> $host_key" \
  "  (write it as [host]:port when the port is not 22)" \
  "- repository variable DEPLOY_ENABLED=true"
todo "Firewall: 80/443 from Cloudflare only, SSH from the CI runners and admin" \
  "networks, the gateway port from the VPN nodes (docs/operations/deployment.md)."
todo "Cloudflare: proxied records for $app_host and $api_host, Full" \
  "(strict), Authenticated Origin Pulls; DNS-only record for the gateway."
todo "Agent release for new nodes, as $deploy_user:" \
  "  AGENT_RELEASE_DIR=$base/shared/agent-release scripts/fetch-agent-release.sh vX.Y.Z"
todo "Push a vX.Y.Z tag on main. After the first deploy, create the first" \
  "administrator (docs/operations/installation.md#first-administrator)."

# Backups: what runs by itself, and what is not protected yet.
timer_lines=()
timers_off=()
timers_masked=''
for t in "${timers[@]}"; do
  st=$(timer_state "$t")
  printf -v line '  %-33s %s' "$t" "$st"
  timer_lines+=("$line")
  [ "$st" = enabled ] || timers_off+=("$t")
  [ "$st" != masked ] || timers_masked=1
done
if [ ${#timers_off[@]} -eq 0 ]; then
  todo "Backups run by themselves once the first deploy is done: base backups at" \
    "02:30, a dump at 03:45 into $backups. The timers:" \
    "${timer_lines[@]}" \
    "To see the schedule:" \
    "  systemctl list-timers 'routevpn-*'" \
    "To have the first base backup right after the first deploy, not at 02:30:" \
    "  sudo systemctl start routevpn-pitr-full.service"
elif [ -z "$have_systemd" ]; then
  todo "NO BACKUP IS SCHEDULED, AS FAR AS THIS RUN CAN TELL: systemd is not running" \
    "here, so it enabled no timer and cannot read their state. On the host:" \
    "  systemctl is-enabled ${timers[*]}" \
    "and, for each one that is not enabled and that you did not turn off yourself:" \
    "  sudo systemctl daemon-reload && sudo systemctl enable --now NAME.timer"
else
  masked_note=()
  [ -z "$timers_masked" ] || masked_note=("A masked timer needs \"sudo systemctl unmask NAME.timer\" first.")
  todo "NOT EVERY BACKUP TIMER IS ENABLED. A bootstrap enables a timer only when it" \
    "installs its unit file; a timer that was there before is left as it was:" \
    "${timer_lines[@]}" \
    "A timer that is off does nothing: pitr-full and pitr-incremental take the" \
    "base backups, backup takes the daily dump, pitr-prune removes old base" \
    "backups and WAL, offsite-wal and offsite copy them off this host. To enable" \
    "(leave out one that you turned off on purpose):" \
    "  sudo systemctl enable --now ${timers_off[*]}" \
    "${masked_note[@]}"
fi
[ "${old_dumps:-0}" -eq 0 ] ||
  todo "DUMPS OLDER THAN 14 DAYS ARE REMOVED FROM NOW ON: $backups holds" \
    "$old_dumps dump files from before this run, and the new $etc/backup.env" \
    "sets BACKUP_KEEP_DAYS=14. The daily job (03:45, routevpn-backup.timer)" \
    "then removes every dump that arrived more than 14 days ago, the ones" \
    "earlier deploys took included. To keep them, change the number in" \
    "$etc/backup.env (nothing after the \"=\": for ever) before the job runs," \
    "or copy them elsewhere first."
[ -z "$offsite_env_open" ] ||
  todo "$etc/offsite.env CAN BE READ BY OTHER USERS OF THIS HOST ($offsite_env_open):" \
    "it holds the credentials of the bucket. Make it root's alone:" \
    "  sudo chown root:root $etc/offsite.env && sudo chmod 0600 $etc/offsite.env"
offsite_steps=(
  "Write $etc/offsite.env: the bucket and the write-only credentials of an"
  "S3-compatible store (docs/operations/backup-restore.md#off-host-copies):"
  "  sudo install -m 0600 /dev/null $etc/offsite.env    then fill it in"
  "Turn the copies on:"
  "  sudo systemctl enable --now ${offsite_timers[*]}"
  "After the first deploy, run one and read how it went:"
  "  sudo systemctl start routevpn-offsite.service"
  "  journalctl -u routevpn-offsite.service -n 30"
  "The script's last line there is \"offsite-copy: done (all, N bytes, Ns) to"
  "...\" when everything was copied, and \"offsite-copy: FAILED (all): ...\" when"
  "something was not."
)
if [ -z "$recipient" ]; then
  todo "THE BACKUPS ARE NOT ENCRYPTED AND NEVER LEAVE THIS HOST. If the host or its" \
    "disk is lost, the database is lost with it. To finish:" \
    "On another machine, make the key pair and keep the file offline, twice:" \
    "  age-keygen -o routevpn-backup.key        (it prints the public key, age1...)" \
    "Here, set the public key in $etc/backup.env:" \
    "  BACKUP_AGE_RECIPIENT=\"age1...\"" \
    "${offsite_steps[@]}"
elif [ -z "$offsite" ]; then
  todo "NOTHING IS COPIED OFF THIS HOST YET. The dumps are encrypted, but if the" \
    "host or its disk is lost, the database is lost with it. To finish:" \
    "${offsite_steps[@]}"
fi

# Alerts (docs/operations/monitoring.md#alert-delivery). The production
# overlay wants the ALERT_EMAIL_TO line, and an empty one is a choice the
# operator should have made knowingly. Alertmanager runs with the
# observability profile, like Prometheus; its secret files are in
# secrets/alertmanager, each 0400 for its user.
env_of() { sed -n "s/^$1=//p" "$etc/.env" | tail -n 1 | tr -d "'\""; }
am=$etc/secrets/alertmanager
am_file="sudo install -m 0400 -o $alert_uid -g $alert_uid /dev/stdin $am"
alert_to=$(env_of ALERT_EMAIL_TO)
[ -n "${alert_to//[[:space:]]/}" ] || alert_to=''
alert_line=1
grep -q '^ALERT_EMAIL_TO=' "$etc/.env" || alert_line=''
if [ -z "$alert_line" ]; then
  todo "$etc/.env HAS NO ALERT_EMAIL_TO LINE: the next deploy is refused until" \
    "it has one. Add the address that receives the alerts (nothing after the" \
    "\"=\" means no e-mail):" \
    "  ALERT_EMAIL_TO='you@example.com'" \
    "(docs/operations/monitoring.md#alert-delivery)."
fi
case ",$(sed -n 's/^COMPOSE_PROFILES=//p' "$etc/deploy.conf" | tail -n 1)," in
  *,observability,*)
    if [ -n "$alert_line" ] && [ -z "$alert_to" ] && [ ! -s "$am/webhook_url" ]; then
      todo "NO ALERT REACHES ANYONE: ALERT_EMAIL_TO in $etc/.env is empty and no" \
        "webhook is set. Nobody is told when a backup stops or a certificate is" \
        "about to end. Set the address there; the next deploy applies it" \
        "(docs/operations/monitoring.md#alert-delivery)."
    fi
    # Alertmanager logs in to the relay as that user. Without the password it
    # does not start, and the deploy command refuses to deploy.
    if [ -n "$(env_of SMTP_USERNAME)" ] && [ ! -s "$am/smtp_password" ] &&
      { [ -z "$alert_line" ] || [ -n "$alert_to" ]; }; then
      todo "ALERTMANAGER HAS NO COPY OF THE SMTP PASSWORD: SMTP_USERNAME is set in" \
        "$etc/.env, so it logs in to the relay to mail the alerts. Without the" \
        "password it does not start, and the next deploy is refused. Run this," \
        "paste the password, press Enter, then Ctrl-D:" \
        "  $am_file/smtp_password" \
        "(docs/operations/monitoring.md#configuring-the-receiver)."
    fi
    if [ -n "$alert_to" ] || [ -s "$am/webhook_url" ]; then
      mailbox=''
      [ -z "$alert_to" ] || mailbox=", and the mail must be in the mailbox of $alert_to"
      todo "After the first deploy, test that an alert reaches you. In a root shell:" \
        "  cd -P $base/current && COMPOSE_PROFILES=observability docker compose \\" \
        "    $compose_files \\" \
        "    exec alertmanager sh /etc/alertmanager/test-delivery.sh" \
        "It must end with \"OK\"$mailbox" \
        "(docs/operations/monitoring.md#testing-the-delivery). The alerts are how you" \
        "learn that a backup stopped or that a certificate is about to end."
    fi
    [ -s "$am/heartbeat_url" ] ||
      todo "Nothing outside this host notices when the host or its monitoring stops," \
        "until there is a heartbeat: a check at an external service that expects a" \
        "request every 5 minutes. Run this, paste the check's URL, press Enter, then" \
        "Ctrl-D; the next deploy applies it:" \
        "  $am_file/heartbeat_url" \
        "(docs/operations/monitoring.md#heartbeat)."
    ;;
  *)
    todo "NO ALERT RULE IS EVALUATED AND NOBODY IS TOLD ABOUT A FAILURE: the" \
      "observability profile is not in COMPOSE_PROFILES in $etc/deploy.conf, so" \
      "the stack runs neither Prometheus nor Alertmanager" \
      "(docs/operations/monitoring.md#alert-delivery)."
    ;;
esac

# A .env from before the setting was written.
grep -q '^VPN_PEER_IDLE_TTL=' "$etc/.env" ||
  todo "A configuration that a customer saved stops working after 24 hours without" \
    "use on this host: $etc/.env has no VPN_PEER_IDLE_TTL line, so the default" \
    "applies. A new host gets 720h (30 days). To have that here, add the line; the" \
    "next deploy applies it (docs/operations/configuration.md, ADR-0028):" \
    "  VPN_PEER_IDLE_TTL=720h"

# The secrets exist only on this host.
if [ -n "$recipient" ]; then secrets_to=''; else secrets_to=' --recipient age1...'; fi
todo "Copy the secrets off this host, encrypted, now and after every change in" \
  "$etc. No database backup holds them. Without the TOTP key" \
  "(secrets/totp_encryption_key) a restored database cannot use its unused" \
  "scratch cards, staff authenticators, the device configurations the Core" \
  "keeps, or the engine keys; without the issuing CA key the node gateway" \
  "cannot start until a new one is made from the offline root key." \
  "  sudo scripts/secrets-backup.sh$secrets_to --out routevpn-secrets-\$(date -u +%Y%m%d).tar.age" \
  "(after the first deploy also $base/current/scripts/secrets-backup.sh)." \
  "Store the file away from this host and from the database backups" \
  "(docs/operations/disaster-recovery.md#secrets)."

if gw_cert_dates; then
  gw_note=()
  [ "$gw_days_left" -ge 180 ] ||
    gw_note=("(This one was issued for a short time; a renewal lasts $gw_cert_days days.)")
  todo "The node gateway certificate ends on $gw_expiry (in $gw_days_left days). Nothing" \
    "renews it by itself. Before that day, on this host:" \
    "  $renew_cmd" \
    "With an expired certificate no Agent connects, nodegw does not start again" \
    "and deploys are refused (docs/operations/pki.md#renewing-the-gateway-certificate)." \
    "The alert RouteVPNNodeGatewayCertificateExpiring fires 14 days before." \
    "${gw_note[@]}"
fi

printf '\nDone. Still to do (docs/operations/ci-deploy.md):\n%s' "$todo_text"
