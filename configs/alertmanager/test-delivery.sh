#!/bin/sh
# Sends one test alert through the running Alertmanager, the way Prometheus
# does, and says whether every configured channel took it. Run it on the
# host, in the alertmanager container:
#
#   docker compose ... exec alertmanager sh /etc/alertmanager/test-delivery.sh
#
# The alert is named RouteVPNDeliveryTest and carries the time of the run,
# so every run is a new alert and goes out at once (entrypoint.sh has a
# route for it). It resolves by itself after five minutes, which sends a
# second message ("resolved").
#
# OK means: the SMTP relay accepted the message, the webhook answered with
# success, Prometheus is handing its alerts to this Alertmanager (the
# always-firing RouteVPNHeartbeat is here) and, when there is a heartbeat
# URL, it answers with success. Whether the mail reaches the mailbox only
# its reader can say.
#
# docs/operations/monitoring.md#testing-the-delivery
set -eu

# Tests set these two.
url=${ALERTMANAGER_URL:-http://127.0.0.1:9093}
patience=${TEST_DELIVERY_WAIT:-90}

say() { echo "test-delivery: $*"; }
fail() {
  say "FAILED: $*"
  exit 1
}
am() { amtool --alertmanager.url="$url" "$@"; }
logs="The service's log says more: docker compose ... logs --since 10m alertmanager"

# Alertmanager counts, for every channel of every receiver, the requests it
# made and the ones that failed. entrypoint.sh starts it with the receiver's
# name in these metrics: without it, the heartbeat's requests would count as
# the operator's webhook.
#
# metrics: these counters from Alertmanager's metrics page; fails when the
# page does not come.
metrics() {
  wget -q -O - "$url/metrics" | awk '
    { lines++ }
    index($0, "alertmanager_notification_requests_") == 1 { print }
    END { exit !lines }'
}
# counter COUNTERS METRIC RECEIVER CHANNEL
counter() {
  printf '%s\n' "$1" | awk -v metric="$2{" -v receiver="receiver_name=\"$3\"" -v channel="integration=\"$4\"" '
    index($0, metric) == 1 && index($0, receiver) && index($0, channel) { found = 1; sum += $NF }
    END { if (!found) exit 1; printf "%d\n", sum }'
}
requests() { counter "$1" alertmanager_notification_requests_total "$2" "$3"; }
failures() { counter "$1" alertmanager_notification_requests_failed_total "$2" "$3"; }
# has COUNTERS RECEIVER CHANNEL: the receiver has this channel.
has() { requests "$@" > /dev/null; }
# wait_or MESSAGE: one more step of waiting, or the end of the patience.
waited=0
wait_or() {
  [ "$waited" -lt "$patience" ] || fail "$1"
  sleep 2
  waited=$((waited + 2))
  now=$(metrics) || fail "cannot read Alertmanager's metrics on $url"
}

before=$(metrics) || fail "Alertmanager does not answer on $url"
case $before in
  *'alertmanager_notification_requests_total{integration="email"}'*)
    fail "the Alertmanager on $url was not started by /etc/alertmanager/entrypoint.sh: its metrics lack the receiver's name"
    ;;
esac

# The channels of the receiver that every alert goes to.
channels=
for c in email webhook; do
  if has "$before" operator "$c"; then channels="$channels $c"; fi
done
channels=${channels# }
[ -n "$channels" ] ||
  fail "no receiver is configured, so every alert is dropped. Set ALERT_EMAIL_TO in .env or put a URL in \${SECRETS_DIR}/alertmanager/webhook_url, then create the alertmanager service again (docs/operations/monitoring.md#alert-delivery)"

sent=$(date -u +%Y-%m-%dT%H:%M:%SZ)
am alert add RouteVPNDeliveryTest severity=warning sent="$sent" \
  --annotation=summary="Test of the alert delivery (test-delivery.sh). Nothing is wrong." > /dev/null ||
  fail "Alertmanager did not take the test alert"
say "sent the test alert RouteVPNDeliveryTest $sent to: $channels"

# Wait until every channel has answered a request.
now=$before
while :; do
  silent=
  for c in $channels; do
    [ "$(requests "$now" operator "$c")" -gt "$(requests "$before" operator "$c")" ] || silent="$silent $c"
  done
  [ -n "$silent" ] || break
  wait_or "no answer within $patience seconds from:$silent. A connection that hangs looks like this, and so does a silence on the alert. $logs"
done

# A request is counted first and as failed right after: read once more.
sleep 1
now=$(metrics) || fail "cannot read Alertmanager's metrics on $url"
broken=
for c in $channels; do
  failed=$(($(failures "$now" operator "$c") - $(failures "$before" operator "$c")))
  if [ "$failed" -gt 0 ]; then
    broken="$broken $c"
    say "$c: $failed request(s) failed"
  elif [ "$c" = email ]; then
    say "email: the SMTP relay accepted the message"
  else
    say "$c: answered with success"
  fi
done
[ -z "$broken" ] || fail "not delivered by:$broken. $logs"

# Prometheus sends a firing alert again every minute, so after a restart of
# either service the heartbeat can take that long to be here.
until am -o json alert query alertname=RouteVPNHeartbeat 2> /dev/null | grep -q RouteVPNHeartbeat; do
  wait_or "the channels work, but RouteVPNHeartbeat has not arrived from Prometheus: its alerts do not reach this Alertmanager. Is the prometheus service running (docker compose ... ps prometheus)?"
done
say "Prometheus hands its alerts to this Alertmanager (RouteVPNHeartbeat is here)"

# The heartbeat URL gets a request when the alert arrives and then every
# five minutes, so this is about all requests since Alertmanager started.
if has "$now" heartbeat webhook; then
  until [ "$(requests "$now" heartbeat webhook)" -gt 0 ]; do
    wait_or "the heartbeat URL has not answered within $patience seconds. $logs"
  done
  all=$(requests "$now" heartbeat webhook)
  failed=$(failures "$now" heartbeat webhook)
  if [ "$failed" -ge "$all" ] || [ "$failed" -gt "$(failures "$before" heartbeat webhook)" ]; then
    fail "the heartbeat URL does not answer with success: $failed of $all request(s) since Alertmanager started failed. $logs"
  fi
  say "heartbeat: the URL answered $((all - failed)) of $all request(s) since Alertmanager started with success"
fi
say "OK. Check that the message arrived; a second one (\"resolved\") follows in five to ten minutes."
