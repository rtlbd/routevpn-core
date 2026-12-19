#!/usr/bin/env bash
# `make backup-setup` (scripts/backup-setup.sh) with a stand-in `docker` and
# `systemctl` (no Docker, no systemd): backup.env names the files of the
# stack make up starts, the units and the checkout's drop-ins are installed,
# the timers it installed and the runner's are enabled, the runner is
# started and its first report awaited; a rerun changes nothing; nothing is
# written when the stack is down or the recipient is not an age key; a host
# that CI deploys to only gets its runner started. Also make up's note when
# the runner is not running.
#
#   make test-backup-setup
#
# That the units run under systemd is not tested here (see
# docs/operations/backup-restore.md#one-command-setup).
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

# A valid X25519 recipient's shape (62 characters); not a real key.
recipient=age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq

mkdir -p "$work/bin"
cat >"$work/bin/docker" <<'SHIM'
#!/usr/bin/env bash
# compose only: the stack has one PostgreSQL, running unless $SHIM_PG_DOWN
# exists; the runner has reported once $SHIM_RUNNER_STARTED exists (the
# stand-in systemctl creates it) and $SHIM_RUNNER_SILENT does not.
printf '%s\n' "$*" >>"$SHIM_LOG"
[ "$1" = compose ] || exit 0
case "$*" in
  *"config --services"*) printf '%s\n' postgres valkey api worker nodegw nginx ;;
  *"ps -q --status running postgres"*) [ -e "$SHIM_PG_DOWN" ] || echo 0123456789ab ;;
  *"pg_is_in_recovery"*) echo f ;;
  *"SELECT now()"*) echo '2026-12-19 05:00:00.123456+00' ;;
  *"FROM backup_runner_state"*)
    if [ -e "$SHIM_RUNNER_STARTED" ] && [ ! -e "$SHIM_RUNNER_SILENT" ]; then echo 1; else echo 0; fi ;;
esac
exit 0
SHIM
# age need not be installed where the test runs: the script only looks for it.
printf '#!/bin/sh\nexit 0\n' >"$work/bin/age"
chmod 0755 "$work/bin/age"
cat >"$work/bin/systemctl" <<'SHIM'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$SHIM_SYSTEMCTL_LOG"
case "$*" in
  "start routevpn-backup-runner.service") : >"$SHIM_RUNNER_STARTED" ;;
  "is-active routevpn-backup-runner.service") echo "${SHIM_RUNNER_STATE:-inactive}"; [ "${SHIM_RUNNER_STATE:-}" = active ] ;;
esac
exit 0
SHIM
chmod +x "$work/bin/docker" "$work/bin/systemctl"

export SHIM_LOG=$work/docker.log SHIM_SYSTEMCTL_LOG=$work/systemctl.log SHIM_PG_DOWN=$work/pg-down \
  SHIM_RUNNER_STARTED=$work/runner-started SHIM_RUNNER_SILENT=$work/runner-silent

envf=$work/prod.env
printf 'APP_ENV=production\nCOMPOSE_PROFILES=observability\n' >"$envf"

# setup [make args...]: make backup-setup on a fresh "host" under $work/host.
host=$work/host
setup() {
  : >"$SHIM_LOG"
  : >"$SHIM_SYSTEMCTL_LOG"
  rm -f "$SHIM_RUNNER_STARTED"
  PATH="$work/bin:$PATH" ROUTEVPN_ETC_DIR="$host/etc" ROUTEVPN_SYSTEMD_DIR="$host/systemd" \
    ROUTEVPN_BACKUP_DIR="$host/backups" ROUTEVPN_SYSTEMCTL="$work/bin/systemctl" BACKUP_SETUP_WAIT="${WAIT:-10}" \
    make -s --no-print-directory -C "$repo" backup-setup PROD_ENV_FILE="$envf" \
    PROD_RELEASE_LINK="${RELEASE_LINK:-$work/no-release}" PROD_IMAGES_FILE="$work/no-images" "$@" >"$work/out" 2>&1
}
units=$(cd deployments/systemd && ls routevpn-*.service routevpn-*.timer)
services=$(cd deployments/systemd && ls routevpn-*.service)

echo "== a manual checkout, first run, with a recipient"
setup BACKUP_AGE_RECIPIENT="$recipient" && rc=0 || rc=$?
check "make backup-setup succeeds" [ "$rc" = 0 ]
[ "$rc" = 0 ] || cat "$work/out"
benv=$host/etc/backup.env
check "backup.env: COMPOSE_FILES names make up's env file and files" \
  grep -qx "COMPOSE_FILES=\"--env-file $envf -f compose.yaml -f deployments/compose.production.yaml\"" "$benv"
check "backup.env: the stack's profiles" grep -qx 'COMPOSE_PROFILES=observability' "$benv"
check "backup.env: the recipient" grep -qx "BACKUP_AGE_RECIPIENT=\"$recipient\"" "$benv"
check "backup.env is 0644" [ "$(stat -c %a "$benv")" = 644 ]
check "the backup directory is 0700" [ "$(stat -c %a "$host/backups")" = 700 ]
all=1
for u in $units; do cmp -s "deployments/systemd/$u" "$host/systemd/$u" || all=''; done
check "every unit is installed as it is in the checkout" [ -n "$all" ]
all=1
for s in $services; do
  d=$host/systemd/$s.d/10-routevpn-checkout.conf
  grep -qx "WorkingDirectory=$repo" "$d" && grep -qx "ConditionPathExists=$repo/compose.yaml" "$d" || all=''
done
check "each service runs in the checkout (drop-in)" [ -n "$all" ]
check "systemd is asked: reload, enable the local timers and the runner's, start the runner, the first full backup" \
  [ "$(cat "$SHIM_SYSTEMCTL_LOG" | grep -v list-timers)" = "daemon-reload
enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer routevpn-backup.timer routevpn-backup-runner.timer
start routevpn-backup-runner.service
start --no-block routevpn-pitr-full.service" ]
check "the off-host timers are not enabled" bash -c "! grep -q offsite '$SHIM_SYSTEMCTL_LOG'"
check "docker compose runs with the same arguments" \
  grep -q "^compose --env-file $envf -f compose.yaml -f deployments/compose.production.yaml exec -T postgres" "$SHIM_LOG"
check "says the runner is online" grep -q 'the runner is online' "$work/out"
check "no warning about the recipient" bash -c "! grep -q 'BACKUP_AGE_RECIPIENT is empty' '$work/out'"

echo "== a rerun changes nothing"
sum=$(cd "$host" && find . -type f -print0 | sort -z | xargs -0 sha256sum)
setup BACKUP_AGE_RECIPIENT="$recipient" && rc=0 || rc=$?
check "succeeds" [ "$rc" = 0 ]
check "no file changed" [ "$sum" = "$(cd "$host" && find . -type f -print0 | sort -z | xargs -0 sha256sum)" ]
check "backup.env left unchanged" grep -q 'backup.env exists; left unchanged' "$work/out"
check "only the runner's timer and the runner" [ "$(cat "$SHIM_SYSTEMCTL_LOG" | grep -v list-timers)" = "enable --now routevpn-backup-runner.timer
start routevpn-backup-runner.service" ]

echo "== another recipient, a changed unit, a drop-in of another checkout"
echo '# changed by the operator' >>"$host/systemd/routevpn-backup.timer"
cp "$host/systemd/routevpn-backup.timer" "$work/timer.before"
sed -i "s|^WorkingDirectory=.*|WorkingDirectory=/srv/old-checkout|" "$host/systemd/routevpn-backup.service.d/10-routevpn-checkout.conf"
setup BACKUP_AGE_RECIPIENT="${recipient%?}h" && rc=0 || rc=$?
check "succeeds" [ "$rc" = 0 ]
check "the recipient was not applied: said" grep -q 'BACKUP_AGE_RECIPIENT was not applied' "$work/out"
check "backup.env keeps the first recipient" grep -qx "BACKUP_AGE_RECIPIENT=\"$recipient\"" "$benv"
check "the changed unit is reported" grep -q 'routevpn-backup.timer differs from this checkout' "$work/out"
check "and left unchanged" cmp -s "$work/timer.before" "$host/systemd/routevpn-backup.timer"
check "the drop-in points at this checkout again" grep -qx "WorkingDirectory=$repo" "$host/systemd/routevpn-backup.service.d/10-routevpn-checkout.conf"
check "and systemd reloads" grep -qx daemon-reload "$SHIM_SYSTEMCTL_LOG"

# The runner's unit of v0.2.4 to v0.2.10, which systemd refused
# (ExecStart=scripts/backup-runner.sh; scripts/lib/units.sh).
old_runner=$work/old-runner.service
sed 's|^ExecStart=/bin/bash scripts/backup-runner.sh$|ExecStart=scripts/backup-runner.sh|' \
  deployments/systemd/routevpn-backup-runner.service >"$old_runner"
check "the old runner unit is the one released" \
  [ "$(sha256sum <"$old_runner" | cut -d' ' -f1)" = 7eaa51f37ede19ac204939d071dbfc686d9d60c88c3a92e36a87f9d8de91706f ]

echo "== the runner's unit of an earlier release is replaced"
cp "$old_runner" "$host/systemd/routevpn-backup-runner.service"
setup BACKUP_AGE_RECIPIENT="$recipient" && rc=0 || rc=$?
check "succeeds" [ "$rc" = 0 ]
check "says so" grep -q 'replaced .*/routevpn-backup-runner.service of an earlier release' "$work/out"
check "the runner's unit is the checkout's" cmp -s deployments/systemd/routevpn-backup-runner.service "$host/systemd/routevpn-backup-runner.service"
check "systemd reloads, then the runner's timer and the runner" [ "$(cat "$SHIM_SYSTEMCTL_LOG" | grep -v list-timers)" = "daemon-reload
enable --now routevpn-backup-runner.timer
start routevpn-backup-runner.service" ]
check "the operator's changed unit is still left alone" cmp -s "$work/timer.before" "$host/systemd/routevpn-backup.timer"
check "not reported as differing" bash -c "! grep -q 'routevpn-backup-runner.service differs' '$work/out'"

echo "== no recipient"
rm -rf -- "$host"
setup && rc=0 || rc=$?
check "succeeds" [ "$rc" = 0 ]
check "backup.env has an empty recipient" grep -qx 'BACKUP_AGE_RECIPIENT=""' "$benv"
check "and says the backups are not encrypted" grep -q 'BACKUP_AGE_RECIPIENT is empty' "$work/out"

echo "== the stack is down: nothing is written"
rm -rf -- "$host"
: >"$SHIM_PG_DOWN"
setup BACKUP_AGE_RECIPIENT="$recipient" && rc=0 || rc=$?
rm -f "$SHIM_PG_DOWN"
check "fails" [ "$rc" != 0 ]
check "says to start the stack" grep -q 'start the stack first (make up)' "$work/out"
check "no file written" [ ! -e "$host" ]
check "systemd is not asked" [ ! -s "$SHIM_SYSTEMCTL_LOG" ]

echo "== not an age recipient: nothing is written"
setup BACKUP_AGE_RECIPIENT='age1short' && rc=0 || rc=$?
check "fails" [ "$rc" != 0 ]
check "says why" grep -q 'is not an age public key' "$work/out"
check "no file written" [ ! -e "$host" ]

echo "== age is not installed: nothing is written"
rm -rf -- "$host"
ROUTEVPN_AGE=age-not-installed setup BACKUP_AGE_RECIPIENT="$recipient" && rc=0 || rc=$?
check "fails" [ "$rc" != 0 ]
check "says how to install it" grep -q 'age is not installed.*apt-get install age' "$work/out"
check "no file written" [ ! -e "$host" ]
check "systemd is not asked" [ ! -s "$SHIM_SYSTEMCTL_LOG" ]

echo "== the runner never reports"
: >"$SHIM_RUNNER_SILENT"
WAIT=2 setup && rc=0 || rc=$?
rm -f "$SHIM_RUNNER_SILENT"
check "fails" [ "$rc" != 0 ]
check "points at the runner's log" grep -q 'journalctl -u routevpn-backup-runner.service' "$work/out"

echo "== a host that CI deploys to: only the runner"
rm -rf -- "$host"
mkdir -p "$host/systemd/routevpn-backup-runner.service.d" "$host/etc"
for u in $units; do cp "deployments/systemd/$u" "$host/systemd/$u"; done
printf '[Service]\nWorkingDirectory=/opt/routevpn/current\n' >"$host/systemd/routevpn-backup-runner.service.d/10-routevpn-release.conf"
printf 'COMPOSE_FILES="--env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml -f deployments/compose.production.yaml"\nBACKUP_AGE_RECIPIENT="%s"\n' "$recipient" >"$host/etc/backup.env"
sum=$(cd "$host" && find . -type f -print0 | sort -z | xargs -0 sha256sum)
setup && rc=0 || rc=$?
check "succeeds" [ "$rc" = 0 ]
check "says it is a CI-deployed host" grep -q 'deployed by CI' "$work/out"
check "no file changed" [ "$sum" = "$(cd "$host" && find . -type f -print0 | sort -z | xargs -0 sha256sum)" ]
check "only the runner's timer and the runner" [ "$(cat "$SHIM_SYSTEMCTL_LOG" | grep -v list-timers)" = "enable --now routevpn-backup-runner.timer
start routevpn-backup-runner.service" ]
check "docker compose with backup.env's arguments" \
  grep -q '^compose --env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml' "$SHIM_LOG"
cp "$old_runner" "$host/systemd/routevpn-backup-runner.service"
setup && rc=0 || rc=$?
check "with the runner's unit of an earlier release: succeeds" [ "$rc" = 0 ]
check "the runner's unit is replaced" cmp -s deployments/systemd/routevpn-backup-runner.service "$host/systemd/routevpn-backup-runner.service"
check "and nothing else changed" [ "$sum" = "$(cd "$host" && find . -type f -print0 | sort -z | xargs -0 sha256sum)" ]
check "systemd reloads, then the runner's timer and the runner" [ "$(cat "$SHIM_SYSTEMCTL_LOG" | grep -v list-timers)" = "daemon-reload
enable --now routevpn-backup-runner.timer
start routevpn-backup-runner.service" ]

echo "== paths with spaces are refused"
rm -rf -- "$host"
cp "$envf" "$work/prod 2.env"
PATH="$work/bin:$PATH" ROUTEVPN_ETC_DIR="$host/etc" ROUTEVPN_SYSTEMD_DIR="$host/systemd" ROUTEVPN_SYSTEMCTL="$work/bin/systemctl" \
  ROUTEVPN_CHECKOUT="$repo" PROD_ENV_FILE="$work/prod 2.env" scripts/backup-setup.sh >"$work/out" 2>&1 && rc=0 || rc=$?
check "fails" [ "$rc" != 0 ]
check "says why" grep -q 'must not hold spaces' "$work/out"
check "no file written" [ ! -e "$host" ]

if [ "$(id -u)" != 0 ]; then
  echo "== not root, on the real directories"
  PATH="$work/bin:$PATH" ROUTEVPN_CHECKOUT="$repo" PROD_ENV_FILE="$envf" scripts/backup-setup.sh >"$work/out" 2>&1 && rc=0 || rc=$?
  check "fails and says sudo" bash -c "[ $rc != 0 ] && grep -q 'sudo make backup-setup' '$work/out'"
fi

echo "== make up's note"
note() { # runner state: make up's output
  : >"$SHIM_SYSTEMCTL_LOG"
  PATH="$work/bin:$PATH" SHIM_RUNNER_STATE=$1 make -s --no-print-directory -C "$repo" up PROD_ENV_FILE="$envf" \
    PROD_RELEASE_LINK="$work/no-release" PROD_IMAGES_FILE="$work/no-images" PROD_SYSTEMCTL="$work/bin/systemctl" 2>&1
}
note inactive >"$work/out" || true
check "the runner is not running: make up says how to set it up" grep -q 'backup runner is not running (inactive).*sudo make backup-setup' "$work/out"
check "make up asks systemd about the runner" grep -qx 'is-active routevpn-backup-runner.service' "$SHIM_SYSTEMCTL_LOG"
note active >"$work/out" || true
check "the runner is running: no note" bash -c "! grep -q 'backup runner' '$work/out'"
check "and make up succeeds" grep -q 'AGENT_RELEASE_IMAGE is not set' "$work/out"

if [ "$fail" != 0 ]; then
  echo "backup-setup-test: FAILED" >&2
  exit 1
fi
echo "backup-setup-test: all passed"
