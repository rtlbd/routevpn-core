#!/bin/sh
# Tests of entrypoint.sh and test-delivery.sh. `make prom-check` runs them in
# the Alertmanager image the way the service runs: as the image's user, on a
# read-only root with /tmp as the only writable place. With amtool on PATH
# they also run in a checkout:
#
#   sh configs/alertmanager/entrypoint_test.sh
#
# What they check:
#   - every way to configure the receiver gives a configuration that amtool
#     accepts, and its routing tree sends alerts where the documentation says;
#   - no secret gets into the configuration or the log;
#   - a mistake is refused with a message instead of starting an
#     Alertmanager that cannot deliver;
#   - with the alertmanager binary on PATH (always in the image): the
#     entrypoint starts it, the health check of compose.yaml succeeds, and
#     test-delivery.sh reports a missing receiver, a failing webhook, a
#     failing heartbeat URL and a delivery that works, also when it is run
#     again and after a secret file changed without a restart.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
port=${ALERTMANAGER_TEST_PORT:-9193}
tmp=$(mktemp -d)
pid=
sink_pid=
cleanup() {
  [ -z "$pid" ] || kill "$pid" 2>/dev/null || true
  [ -z "$sink_pid" ] || kill "$sink_pid" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT

failures=0
ok() { echo "ok    $1"; }
bad() {
  echo "FAIL  $1"
  failures=$((failures + 1))
}

# Values no real system uses; the tests look for them in the output.
password=test-password-9f1c
hook=http://hooks.test.invalid/alerts-5d2e
beat=http://beat.test.invalid/ping-7a3b

# secrets_dir NAME [FILE=CONTENT...]: a new secrets directory.
secrets_dir() {
  secrets=$tmp/$1.secrets
  mkdir "$secrets"
  shift
  for pair in "$@"; do
    printf '%s\n' "${pair#*=}" > "$secrets/${pair%%=*}"
  done
}

# render NAME [VAR=VALUE...]: runs the entrypoint with exactly these
# settings and the current $secrets. Writes $tmp/NAME.yml and $tmp/NAME.err.
render() {
  name=$1
  shift
  env -i PATH="$PATH" ALERTMANAGER_SECRETS_DIR="$secrets" "$@" \
    sh "$here/entrypoint.sh" --print > "$tmp/$name.yml" 2> "$tmp/$name.err"
}

# accepted NAME WHAT: the entrypoint succeeded and amtool accepts the result.
accepted() {
  if amtool check-config "$tmp/$1.yml" > "$tmp/$1.check" 2>&1; then
    ok "$2"
  else
    bad "$2: amtool refuses the configuration"
    cat "$tmp/$1.err" "$tmp/$1.check"
  fi
}

# has NAME TEXT / lacks NAME TEXT: about the written configuration.
has() { grep -Fq -- "$2" "$tmp/$1.yml" || bad "$1: the configuration lacks: $2"; }
lacks() { ! grep -Fq -- "$2" "$tmp/$1.yml" || bad "$1: the configuration contains: $2"; }
# says NAME TEXT: about what the entrypoint logged.
says() { grep -Fq -- "$2" "$tmp/$1.err" || bad "$1: the log lacks: $2"; }

# refused NAME TEXT [VAR=VALUE...]: the entrypoint must stop with TEXT.
refused() {
  name=$1 text=$2
  shift 2
  if render "$name" "$@"; then
    bad "$name: accepted, but must be refused"
  elif grep -Fq -- "$text" "$tmp/$name.err"; then
    ok "$name is refused"
  else
    bad "$name: refused without saying: $text"
    cat "$tmp/$name.err"
  fi
}

# routed NAME RECEIVER LABEL...: an alert with these labels goes to RECEIVER.
routed() {
  name=$1 receiver=$2
  shift 2
  if amtool config routes test --config.file="$tmp/$name.yml" --verify.receivers="$receiver" "$@" > /dev/null 2>&1; then
    ok "$name: $* goes to $receiver"
  else
    bad "$name: $* does not go to $receiver"
  fi
}

relay="SMTP_HOST=smtp.example.com SMTP_PORT=587 SMTP_TLS_MODE=starttls"
from='SMTP_FROM=RouteVPN <no-reply@example.com>'

# --- Configurations that must work ------------------------------------------------
secrets_dir none
render none ALERT_EMAIL_TO= || bad "none: the entrypoint failed"
accepted none "no receiver: Alertmanager still starts"
says none "WARNING: no receiver is configured"
lacks none email_configs
lacks none webhook_configs
routed none operator alertname=RouteVPNTargetDown severity=critical

# compose.yaml's development defaults: Mailpit, no secret at all.
secrets_dir dev
render dev ALERT_EMAIL_TO=alerts@routevpn.localhost SMTP_HOST=mailpit SMTP_PORT=1025 SMTP_USERNAME= \
  'SMTP_FROM=RouteVPN <no-reply@routevpn.localhost>' SMTP_TLS_MODE=none || bad "dev: the entrypoint failed"
accepted dev "development defaults: e-mail to Mailpit"
has dev "to: 'alerts@routevpn.localhost'"
has dev "smarthost: 'mailpit:1025'"
has dev "require_tls: false"
lacks dev auth_username
lacks dev webhook_configs

# shellcheck disable=SC2086 # $relay is a list of settings
{
  secrets_dir full "smtp_password=$password" "webhook_url=$hook" "heartbeat_url=$beat"
  render full 'ALERT_EMAIL_TO=ops@example.com, second@example.com' $relay SMTP_USERNAME=relay-user "$from" ||
    bad "full: the entrypoint failed"
}
accepted full "e-mail with a password, webhook and heartbeat"
has full "to: 'ops@example.com, second@example.com'"
has full "smarthost: 'smtp.example.com:587'"
has full "auth_username: 'relay-user'"
has full "auth_password_file: '$secrets/smtp_password'"
has full "url_file: '$secrets/webhook_url'"
has full "url_file: '$secrets/heartbeat_url'"
has full "require_tls: true"
has full "force_implicit_tls: false"
for value in "$password" "$hook" "$beat"; do
  if grep -Fq -- "$value" "$tmp/full.yml" "$tmp/full.err"; then bad "full: a secret is in the configuration or the log"; fi
done
routed full operator alertname=RouteVPNTargetDown severity=critical
routed full operator alertname=RouteVPNJobBacklog severity=warning
routed full operator alertname=RouteVPNDeliveryTest severity=warning sent=2026-01-01T00:00:00Z
routed full heartbeat alertname=RouteVPNHeartbeat severity=none

# The worker's TLS modes, in any letter case; port 465 does not decide.
secrets_dir tls
render tls ALERT_EMAIL_TO=ops@example.com SMTP_HOST=smtp.example.com SMTP_PORT=465 SMTP_TLS_MODE=TLS "$from" ||
  bad "tls: the entrypoint failed"
accepted tls "SMTP_TLS_MODE=tls: TLS from the first byte"
has tls "require_tls: true"
has tls "force_implicit_tls: true"
render starttls465 ALERT_EMAIL_TO=ops@example.com SMTP_HOST=smtp.example.com SMTP_PORT=465 SMTP_TLS_MODE=starttls "$from" ||
  bad "starttls465: the entrypoint failed"
accepted starttls465 "SMTP_TLS_MODE=starttls on port 465"
has starttls465 "force_implicit_tls: false"

# An IPv6 relay, and values that need quoting in YAML.
secrets_dir quoting "smtp_password=$password"
render quoting ALERT_EMAIL_TO=ops@example.com SMTP_HOST=2001:db8::25 SMTP_PORT=25 SMTP_TLS_MODE=starttls \
  "SMTP_USERNAME=o'brien: #1" 'SMTP_FROM="Ops, RouteVPN" <no-reply@example.com>' || bad "quoting: the entrypoint failed"
accepted quoting "an IPv6 relay and values with quotes, colons and #"
has quoting "smarthost: '[2001:db8::25]:25'"
has quoting "auth_username: 'o''brien: #1'"
has quoting "from: '\"Ops, RouteVPN\" <no-reply@example.com>'"

# Only a webhook; an empty file is the same as no file.
secrets_dir webhook "webhook_url=$hook" "heartbeat_url="
render webhook ALERT_EMAIL_TO= || bad "webhook: the entrypoint failed"
accepted webhook "webhook only"
has webhook "url_file: '$secrets/webhook_url'"
lacks webhook email_configs
lacks webhook heartbeat_url
says webhook "no heartbeat URL"

# --- Mistakes that must be refused -------------------------------------------------
# shellcheck disable=SC2086
{
  secrets_dir nopassword
  refused nopassword "SMTP_USERNAME is set but the relay's password is not in" \
    ALERT_EMAIL_TO=ops@example.com $relay SMTP_USERNAME=relay-user "$from"
  refused "no-at-sign" "ALERT_EMAIL_TO must be an e-mail address" ALERT_EMAIL_TO=nobody $relay "$from"
  refused "template" "ALERT_EMAIL_TO must not contain {{" 'ALERT_EMAIL_TO=a@example.com{{ .X }}' $relay "$from"
  refused "no-sender" "SMTP_FROM must be set" ALERT_EMAIL_TO=ops@example.com $relay
  refused "no-host" "SMTP_HOST must be" ALERT_EMAIL_TO=ops@example.com SMTP_PORT=587 "$from"
  refused "bad-host" "SMTP_HOST must be" ALERT_EMAIL_TO=ops@example.com 'SMTP_HOST=smtp example' "$from"
  refused "bad-port" "SMTP_PORT must be a port number" ALERT_EMAIL_TO=ops@example.com SMTP_HOST=smtp.example.com SMTP_PORT=70000 "$from"
  refused "bad-mode" "SMTP_TLS_MODE must be starttls, tls or none" ALERT_EMAIL_TO=ops@example.com SMTP_HOST=smtp.example.com SMTP_TLS_MODE=ssl "$from"

  # A value with a line break or a control character, or with "{{", which
  # Alertmanager would read as a template, in every setting that is written
  # into the configuration.
  nl=$(printf 'a@example.com\nb@example.com')
  ctl=$(printf 'RouteVPN \001<no-reply@example.com>')
  secrets_dir lines "smtp_password=$password"
  refused "newline-to" "ALERT_EMAIL_TO must be one line without control characters" "ALERT_EMAIL_TO=$nl" $relay "$from"
  refused "control-from" "SMTP_FROM must be one line without control characters" ALERT_EMAIL_TO=ops@example.com $relay "SMTP_FROM=$ctl"
  refused "template-from" "SMTP_FROM must not contain {{" ALERT_EMAIL_TO=ops@example.com $relay 'SMTP_FROM={{ .X }} <no-reply@example.com>'
  refused "newline-user" "SMTP_USERNAME must be one line without control characters" \
    ALERT_EMAIL_TO=ops@example.com $relay "SMTP_USERNAME=$(printf 'relay\nuser')" "$from"
  refused "template-user" "SMTP_USERNAME must not contain {{" ALERT_EMAIL_TO=ops@example.com $relay 'SMTP_USERNAME=relay{{ .X }}' "$from"

  secrets_dir templateurl "webhook_url=$hook/{{.X}}"
  refused templateurl "webhook_url must not contain {{" ALERT_EMAIL_TO=
  secrets_dir templatebeat "heartbeat_url=$beat?{{.X}}"
  refused templatebeat "heartbeat_url must not contain {{" ALERT_EMAIL_TO=
  secrets_dir controlurl
  printf '%s\001x\n' "$hook" > "$secrets/webhook_url"
  refused controlurl "must hold one URL" ALERT_EMAIL_TO=

  secrets_dir badurl "webhook_url=ops@example.com"
  refused badurl "must hold one URL" ALERT_EMAIL_TO=
  secrets_dir twourls
  printf '%s\n%s\n' "$hook" "$beat" > "$secrets/heartbeat_url"
  refused twourls "must hold one URL" ALERT_EMAIL_TO=
  secrets_dir directory
  mkdir "$secrets/webhook_url"
  refused directory "is not a regular file" ALERT_EMAIL_TO=

  secrets_dir unreadable "smtp_password=$password"
  chmod 000 "$secrets/smtp_password"
  if [ "$(id -u)" = 0 ]; then
    echo "skip  unreadable: root reads every file (the image's user does not)"
  else
    refused unreadable "is not readable by UID $(id -u)" ALERT_EMAIL_TO=ops@example.com $relay SMTP_USERNAME=relay-user "$from"
  fi
  chmod 600 "$secrets/smtp_password"
}

# --- The running service ---------------------------------------------------------------
# launch NAME PORT [VAR=VALUE...]: Alertmanager through the entrypoint, like
# the service, with the current $secrets; waits for compose.yaml's health
# check to succeed. Its process ID is in $launched.
launch() {
  name=$1 on=$2
  shift 2
  mkdir "$tmp/$name.data"
  env -i PATH="$PATH" ALERTMANAGER_SECRETS_DIR="$secrets" ALERTMANAGER_CONFIG_FILE="$tmp/$name.running.yml" "$@" \
    sh "$here/entrypoint.sh" --storage.path="$tmp/$name.data" --cluster.listen-address= \
    --web.listen-address="127.0.0.1:$on" > "$tmp/$name.log" 2>&1 &
  launched=$!
  tries=0
  until wget -q -O /dev/null "http://127.0.0.1:$on/-/ready" 2>/dev/null; do
    tries=$((tries + 1))
    if [ "$tries" -gt 30 ] || ! kill -0 "$launched" 2>/dev/null; then
      bad "$name: Alertmanager did not become ready"
      cat "$tmp/$name.log"
      kill "$launched" 2>/dev/null || true
      return 1
    fi
    sleep 1
  done
}
# start NAME [VAR=VALUE...]: the Alertmanager under test. Prometheus is not
# here, so its always-firing alert is added by hand.
start() {
  service=$1
  shift
  launch "$service" "$port" "$@" || return 1
  pid=$launched
  ok "$service: Alertmanager starts and its health check succeeds"
  amtool --alertmanager.url="http://127.0.0.1:$port" alert add RouteVPNHeartbeat severity=none > /dev/null ||
    bad "$service: cannot add an alert"
}
stop() {
  kill "$pid"
  wait "$pid" 2>/dev/null || true
  pid=
}
# delivery NAME works|fails TEXT...: the result of test-delivery.sh and what
# it must say.
delivery() {
  name=$1 want=$2
  shift 2
  if ALERTMANAGER_URL="http://127.0.0.1:$port" TEST_DELIVERY_WAIT=60 sh "$here/test-delivery.sh" > "$tmp/$name.delivery" 2>&1; then
    got=works
  else
    got=fails
  fi
  missing=
  for text in "$@"; do
    grep -Fq -- "$text" "$tmp/$name.delivery" || missing="$missing [$text]"
  done
  if [ "$got" = "$want" ] && [ -z "$missing" ]; then
    ok "$name: test-delivery.sh $got and says: $*"
  else
    bad "$name: test-delivery.sh $got (expected: $want) and does not say:$missing"
    cat "$tmp/$name.delivery"
  fi
}

if command -v alertmanager > /dev/null 2>&1; then
  # Nothing listens on port 9 of the loopback interface: a request to it
  # fails at once. A second Alertmanager stands in for a webhook that works:
  # it answers a POST to /-/reload with 200 and does nothing else here.
  closed=http://127.0.0.1:9/closed
  sink=http://127.0.0.1:$((port + 1))/-/reload
  secrets_dir sink
  if launch sink "$((port + 1))" ALERT_EMAIL_TO=; then
    sink_pid=$launched

    # A heartbeat URL is not a receiver for the operator.
    secrets_dir nobody "heartbeat_url=$closed"
    if start nobody ALERT_EMAIL_TO=; then
      delivery nobody fails "no receiver is configured"
      stop
    fi

    secrets_dir webhook-closed "webhook_url=$closed" "heartbeat_url=$sink"
    if start webhook-closed ALERT_EMAIL_TO=; then
      delivery webhook-closed fails "FAILED: not delivered by: webhook"
      # A secret file is read for every notification: no restart.
      echo "$sink" > "$secrets/webhook_url"
      delivery webhook-repaired works "webhook: answered with success" "RouteVPNHeartbeat is here" \
        "heartbeat: the URL answered 1 of 1 request(s)" "OK."
      delivery webhook-again works "webhook: answered with success" "OK."
      stop
    fi

    # The heartbeat's failing requests are not the operator's webhook.
    secrets_dir heartbeat-closed "webhook_url=$sink" "heartbeat_url=$closed"
    if start heartbeat-closed ALERT_EMAIL_TO=; then
      delivery heartbeat-closed fails "webhook: answered with success" "FAILED: the heartbeat URL does not answer with success"
      stop
    fi

    kill "$sink_pid"
    wait "$sink_pid" 2>/dev/null || true
    sink_pid=
  fi
else
  echo "skip  the running service: no alertmanager binary on PATH"
fi

if [ "$failures" -gt 0 ]; then
  echo "$failures check(s) failed"
  exit 1
fi
echo "all checks passed"
