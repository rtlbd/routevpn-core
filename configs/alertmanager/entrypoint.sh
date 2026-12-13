#!/bin/sh
# Entrypoint of the alertmanager service (compose.yaml, observability
# profile). Runs as the image's user (UID 65534) on a read-only root.
#
# Alertmanager does not expand environment variables in its configuration,
# so this script writes the file at every start and then becomes
# Alertmanager. It reads
#
#   settings from the environment (.env, through compose.yaml):
#     ALERT_EMAIL_TO  who receives the alerts by e-mail; several addresses
#                     are separated by commas; empty: no e-mail
#     SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_FROM, SMTP_TLS_MODE
#                     the relay, as for the worker
#                     (docs/operations/configuration.md#e-mail-worker)
#
#   secret files from /run/secrets (${SECRETS_DIR}/alertmanager on the
#   host), each optional:
#     smtp_password   the relay's password
#     webhook_url     a URL that also receives every alert (JSON, POST)
#     heartbeat_url   a URL that receives the always-firing
#                     RouteVPNHeartbeat alert every five minutes
#
# A secret never enters the environment or the written file: the file names
# the secret file (auth_password_file, url_file) and Alertmanager reads it
# whenever it sends, so a changed secret needs no restart.
#
# The routing tree below is the same on every host and changes only with a
# release: docs/operations/monitoring.md#alert-delivery.
#
#   entrypoint.sh [ALERTMANAGER FLAG...]   write the file, start Alertmanager
#   entrypoint.sh --print                  write the configuration to stdout
#
# entrypoint_test.sh checks the result (make prom-check).
set -eu

# Tests set these two; the service does not.
secrets=${ALERTMANAGER_SECRETS_DIR:-/run/secrets}
config=${ALERTMANAGER_CONFIG_FILE:-/tmp/alertmanager.yml}

log() { echo "alertmanager-entrypoint: $*" >&2; }
die() {
  log "ERROR: $*"
  exit 1
}

# secret NAME: true when the secret file is there and not empty. A file that
# is there but cannot be read would otherwise fail only when an alert has
# to go out.
secret() {
  f=$secrets/$1
  [ -e "$f" ] || [ -L "$f" ] || return 1
  [ -f "$f" ] || die "$f is not a regular file"
  [ -r "$f" ] || die "$f is not readable by UID $(id -u): on the host, chown it to that UID and chmod it 0400"
  grep -q '[^[:space:]]' "$f"
}

# url_secret NAME: like secret, and the file must hold one http(s) URL
# without control characters. Alertmanager reads the content of url_file as
# a template, so "{{" is refused as in line().
url_secret() {
  secret "$1" || return 1
  if [ "$(grep -c '[^[:space:]]' "$secrets/$1")" != 1 ] ||
    ! grep -Eq '^[[:space:]]*https?://[^[:space:][:cntrl:]]+[[:space:]]*$' "$secrets/$1"; then
    die "$secrets/$1 must hold one URL that starts with http:// or https:// and nothing else"
  fi
  if grep -qF '{{' "$secrets/$1"; then die "$secrets/$1 must not contain {{"; fi
}

# line NAME VALUE: VALUE must be one line of printable text. "{{" would be
# read as a template by Alertmanager.
line() {
  if [ "$(printf '%s' "$2" | tr -d '\001-\037\177')" != "$2" ]; then die "$1 must be one line without control characters"; fi
  case $2 in *'{{'*) die "$1 must not contain {{" ;; esac
}

# q VALUE: VALUE as a YAML single-quoted scalar.
q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/''/g")"; }

# --- E-mail --------------------------------------------------------------------
to=${ALERT_EMAIL_TO:-}
email=
if [ -n "$to" ]; then
  host=${SMTP_HOST:-}
  port=${SMTP_PORT:-587}
  user=${SMTP_USERNAME:-}
  from=${SMTP_FROM:-}
  # shellcheck disable=SC2018,SC2019 # three ASCII words; ranges work in every tr
  mode=$(printf '%s' "${SMTP_TLS_MODE:-starttls}" | tr 'A-Z' 'a-z')

  line ALERT_EMAIL_TO "$to"
  line SMTP_FROM "$from"
  line SMTP_USERNAME "$user"
  case $to in *@*) ;; *) die "ALERT_EMAIL_TO must be an e-mail address (several: separated by commas)" ;; esac
  case $from in *@*) ;; *) die "SMTP_FROM must be set to the sender's address to send alerts by e-mail" ;; esac
  case $host in
    '' | *[!A-Za-z0-9.:_-]*) die "SMTP_HOST must be the SMTP relay's host name or address to send alerts by e-mail" ;;
    *:*) host="[$host]" ;; # an IPv6 address
  esac
  case $port in
    '' | *[!0-9]* | 0* | ??????*) die "SMTP_PORT must be a port number" ;;
  esac
  [ "$port" -le 65535 ] || die "SMTP_PORT must be a port number"
  # The worker's modes (internal/platform/config). Port 465 does not imply
  # TLS-on-connect here either: the mode decides.
  case $mode in
    starttls) require_tls=true implicit_tls=false ;;
    tls) require_tls=true implicit_tls=true ;;
    none) require_tls=false implicit_tls=false ;;
    *) die "SMTP_TLS_MODE must be starttls, tls or none" ;;
  esac

  auth=
  if [ -n "$user" ]; then
    secret smtp_password ||
      die "SMTP_USERNAME is set but the relay's password is not in $secrets/smtp_password (on the host: \${SECRETS_DIR}/alertmanager/smtp_password, readable by UID $(id -u)); to send no alert by e-mail set ALERT_EMAIL_TO to nothing"
    auth="
        auth_username: $(q "$user")
        auth_password_file: $(q "$secrets/smtp_password")"
  elif secret smtp_password; then
    log "WARNING: $secrets/smtp_password is not used, because SMTP_USERNAME is empty"
  fi
  email="
    email_configs:
      - to: $(q "$to")
        from: $(q "$from")
        smarthost: $(q "$host:$port")$auth
        require_tls: $require_tls
        force_implicit_tls: $implicit_tls
        send_resolved: true"
  log "alerts go by e-mail to $to through $host:$port ($mode)"
fi

# --- Webhook and heartbeat -------------------------------------------------------
webhook=
if url_secret webhook_url; then
  webhook="
    webhook_configs:
      - url_file: $(q "$secrets/webhook_url")"
  log "alerts go to the webhook in $secrets/webhook_url"
fi

heartbeat=
if url_secret heartbeat_url; then
  heartbeat="
    webhook_configs:
      - url_file: $(q "$secrets/heartbeat_url")
        send_resolved: false"
  log "the heartbeat goes to the URL in $secrets/heartbeat_url every five minutes"
else
  log "no heartbeat URL: nothing outside this host notices when monitoring itself stops"
fi

if [ -z "$email$webhook" ]; then
  log "WARNING: no receiver is configured, so every alert is dropped: set ALERT_EMAIL_TO or put a URL in \${SECRETS_DIR}/alertmanager/webhook_url (docs/operations/monitoring.md#alert-delivery)"
fi

# --- The configuration -------------------------------------------------------------
# One operator reads these. Alerts are grouped by name: one message says
# which alert fires and lists every instance of it. A group waits 30 s for
# its other instances, reports changes at most every 5 minutes and is
# repeated while it fires: every hour when critical, twice a day otherwise.
render() {
  cat <<EOF
# Written by /etc/alertmanager/entrypoint.sh at every start; do not edit.
route:
  receiver: operator
  group_by: [alertname]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
  routes:
    # Always firing (configs/prometheus/alerts.yml): each notification is
    # one ping, and the pings stop when Prometheus or Alertmanager does.
    - receiver: heartbeat
      matchers:
        - 'alertname="RouteVPNHeartbeat"'
      group_wait: 0s
      group_interval: 1m
      repeat_interval: 5m
    # test-delivery.sh: each run is a group of its own and goes out at once,
    # to the same receiver as every real alert.
    - matchers:
        - 'alertname="RouteVPNDeliveryTest"'
      group_by: [alertname, sent]
      group_wait: 0s
    - matchers:
        - 'severity="critical"'
      repeat_interval: 1h
receivers:
  - name: operator$email$webhook
  - name: heartbeat$heartbeat
EOF
}

if [ "${1:-}" = --print ]; then
  render
  exit 0
fi

render > "$config"
# With the receiver's name in the notification metrics, test-delivery.sh and
# the alert RouteVPNAlertNotificationsFailing can tell the operator's
# channels from the heartbeat's. Alertmanager calls the option experimental
# and logs a warning that it is on.
exec alertmanager --config.file="$config" --enable-feature=receiver-name-in-metrics "$@"
