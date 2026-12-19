#!/usr/bin/env bash
# Installs and starts the scheduled backups and the dashboard's backup runner
# (ADR-0042) on a host that runs the production stack with `make up`
# (docs/operations/backup-restore.md#one-command-setup).
#
#   sudo make backup-setup [BACKUP_AGE_RECIPIENT=age1...]
#
# make passes the stack's own settings, so the backup jobs drive the same
# Compose project that `make up` started:
#   ROUTEVPN_CHECKOUT   the files of the stack (make's PROD_DIR)
#   PROD_ENV_FILE       its env file
#   PROD_IMAGES_FILE    the images of a CI deploy, when that file exists
#   PROD_PROFILES       its Compose profiles
#   PROD_RELEASE_LINK   the running release on a host that CI deploys to
#
# On a manual checkout it
#   1. writes /etc/routevpn/backup.env (only when there is none): the docker
#      compose arguments of the stack and BACKUP_AGE_RECIPIENT;
#   2. installs the units of deployments/systemd (a unit that is there
#      already is replaced only when it is exactly an earlier release's that
#      this one corrects, scripts/lib/units.sh; any other that differs is
#      reported) and, for
#      each service, the drop-in 10-routevpn-checkout.conf that runs it in
#      this checkout;
#   3. enables the timers it installed, and always the runner's, starts the
#      runner and, on a first installation, the first full base backup;
#   4. waits until the runner reports to the database.
# On a host that CI deploys to, scripts/bootstrap-server.sh installed all of
# this already: it only replaces a superseded unit and enables and starts
# the runner. Running it again
# changes nothing that is in place.
#
# For tests: ROUTEVPN_ETC_DIR, ROUTEVPN_SYSTEMD_DIR and ROUTEVPN_BACKUP_DIR
# move the files (root is required only for the real ones),
# ROUTEVPN_SYSTEMCTL stands in for systemctl (then systemd need not run),
# ROUTEVPN_AGE names the age command to look for (default age),
# BACKUP_SETUP_WAIT is how long to wait for the runner (seconds, default 60).
set -euo pipefail
export LC_ALL=C

say() { printf 'backup-setup: %s\n' "$*"; }
warn() { printf 'backup-setup: WARNING: %s\n' "$*" >&2; }
die() { printf 'backup-setup: %s\n' "$*" >&2; exit 1; }

checkout=${ROUTEVPN_CHECKOUT:-$(cd "$(dirname "$0")/.." && pwd)}
env_file=${PROD_ENV_FILE:-}
images_file=${PROD_IMAGES_FILE:-}
profiles=${PROD_PROFILES:-}
release_link=${PROD_RELEASE_LINK:-/opt/routevpn/current}
etc=${ROUTEVPN_ETC_DIR:-/etc/routevpn}
systemd_dir=${ROUTEVPN_SYSTEMD_DIR:-/etc/systemd/system}
backups=${ROUTEVPN_BACKUP_DIR:-/var/backups/routevpn}
wait_s=${BACKUP_SETUP_WAIT:-60}
recipient_arg=${BACKUP_AGE_RECIPIENT:-}
recipient_re='^age1(pq1)?[a-z0-9]+$'

[[ $wait_s =~ ^[0-9]+$ ]] || die "BACKUP_SETUP_WAIT must be a number of seconds"
if [ -z "${ROUTEVPN_ETC_DIR:-}${ROUTEVPN_SYSTEMD_DIR:-}" ] && [ "$(id -u)" != 0 ]; then
  die "installs systemd units and writes $etc: run it as root (sudo make backup-setup)"
fi
own=()
[ "$(id -u)" != 0 ] || own=(-o root -g root)

if [ -n "${ROUTEVPN_SYSTEMCTL:-}" ]; then
  systemctl=$ROUTEVPN_SYSTEMCTL
elif [ -d /run/systemd/system ] && command -v systemctl >/dev/null; then
  systemctl=systemctl
else
  die "systemd is not running on this host: the backup timers and the runner are systemd units (docs/operations/backup-restore.md#one-command-setup)"
fi
command -v docker >/dev/null || die "docker is not installed"
# The encrypted backups, the destinations' copies (and their test) and the
# copy of the secrets all run age on this host, as bootstrap-server.sh
# requires too.
command -v "${ROUTEVPN_AGE:-age}" >/dev/null ||
  die "age is not installed: the backups, the off-host copies and the copy of the secrets are encrypted with it (sudo apt-get install age), then run this again"

if [ -n "$recipient_arg" ]; then
  if ! [[ $recipient_arg =~ $recipient_re ]] || { [ ${#recipient_arg} != 62 ] && [ ${#recipient_arg} != 1959 ]; }; then
    die "BACKUP_AGE_RECIPIENT is not an age public key (age1..., from age-keygen -y)"
  fi
fi

# The checkout's path ends up in drop-ins and in COMPOSE_FILES, which the
# scripts split on spaces.
case $checkout$env_file$images_file in
  *[[:space:]\"\'\\\$\`]*) die "the paths of the checkout and of the env file must not hold spaces, quotes, \$, \` or \\: $checkout, $env_file" ;;
esac
case $checkout in /*) ;; *) die "ROUTEVPN_CHECKOUT must be an absolute path" ;; esac
[ -f "$checkout/compose.yaml" ] && [ -d "$checkout/deployments/systemd" ] || die "$checkout is not a RouteVPN checkout"

# --- Which layout ------------------------------------------------------------
runner=routevpn-backup-runner.service
runner_timer=routevpn-backup-runner.timer
ci_deploy=''
if [ -e "$systemd_dir/$runner.d/10-routevpn-release.conf" ] ||
  { [ -e "$release_link" ] && [ "$(cd -P "$release_link" 2>/dev/null && pwd)" = "$(cd -P "$checkout" && pwd)" ]; }; then
  ci_deploy=1
fi

# dc ARGS...: docker compose with the stack's arguments, in the checkout, the
# way the backup jobs call it.
compose_files=''
dc() {
  # shellcheck disable=SC2086 # COMPOSE_FILES is a list of arguments
  (cd "$checkout" && COMPOSE_PROFILES=$profiles docker compose $compose_files "$@")
}

# shellcheck source=scripts/lib/postgres.sh
. "$checkout/scripts/lib/postgres.sh"
# stack_up: the stack's PostgreSQL answers, as the jobs will call it; sets
# pgsvc and since (the database's clock, for the runner's first report).
pgsvc=''
since=''
stack_up() {
  pgsvc=$(pg_primary 2>/dev/null) ||
    die "PostgreSQL of the stack is not running (docker compose $compose_files in $checkout): start the stack first (make up), then run this again"
  since=$(psql_q "SELECT now()") || die "cannot query PostgreSQL ($pgsvc)"
}
psql_q() { dc exec -T "$pgsvc" sh -c 'psql -X -At -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"' -- "$1"; }

# replace_superseded: an installed unit that is exactly an earlier release's,
# corrected since (scripts/lib/units.sh), is replaced by this checkout's on
# either kind of host. Any other unit that differs is left alone.
# shellcheck source=scripts/lib/units.sh
. "$checkout/scripts/lib/units.sh"
replaced=''
replace_superseded() {
  local unit name
  for unit in "$checkout"/deployments/systemd/routevpn-*.service "$checkout"/deployments/systemd/routevpn-*.timer; do
    name=${unit##*/}
    if [ ! -e "$systemd_dir/$name" ] || cmp -s "$unit" "$systemd_dir/$name" || ! unit_superseded "$systemd_dir/$name"; then
      continue
    fi
    install -m 0644 "${own[@]}" "$unit" "$systemd_dir/$name"
    replaced=1
    say "replaced $systemd_dir/$name of an earlier release with this checkout's"
  done
}

if [ -n "$ci_deploy" ]; then
  say "this host is deployed by CI (scripts/bootstrap-server.sh installed the backup units): only the runner is enabled and started"
  [ -e "$systemd_dir/$runner" ] && [ -e "$systemd_dir/$runner_timer" ] ||
    die "$systemd_dir/$runner is missing: run scripts/bootstrap-server.sh of the running release again (docs/operations/ci-deploy.md)"
  [ -r "$etc/backup.env" ] || die "$etc/backup.env is missing: run scripts/bootstrap-server.sh of the running release again"
  compose_files=$(sed -n 's/^COMPOSE_FILES=//p' "$etc/backup.env" | tail -n 1 | tr -d "'\"")
  profiles=''
  stack_up
  replace_superseded
  new_units=''
  new_timers=()
else
  [ -n "$env_file" ] && [ -f "$env_file" ] || die "the stack's env file is missing (PROD_ENV_FILE=$env_file): run it as sudo make backup-setup"
  compose_files="--env-file $env_file"
  [ -z "$images_file" ] || [ ! -f "$images_file" ] || compose_files+=" --env-file $images_file"
  compose_files+=" -f compose.yaml -f deployments/compose.production.yaml"
  [ -n "$profiles" ] || profiles=observability
  stack_up

  # --- backup.env --------------------------------------------------------------
  install -d -m 0755 "${own[@]}" "$etc"
  if [ -e "$etc/backup.env" ]; then
    say "$etc/backup.env exists; left unchanged"
    grep -qF -- "--env-file $env_file" "$etc/backup.env" ||
      warn "COMPOSE_FILES in $etc/backup.env does not name $env_file: the backup jobs may not see the stack that make up started. For this checkout it is: COMPOSE_FILES=\"$compose_files\""
    have=$(sed -n 's/^BACKUP_AGE_RECIPIENT=//p' "$etc/backup.env" | tail -n 1 | tr -d "'\"")
    [ -z "$recipient_arg" ] || [ "$recipient_arg" = "$have" ] ||
      warn "BACKUP_AGE_RECIPIENT was not applied: $etc/backup.env exists. Edit BACKUP_AGE_RECIPIENT there, then: sudo systemctl restart $runner"
  else
    tmp=$(mktemp "$etc/.backup.env.XXXXXX")
    cat >"$tmp" <<EOF
# Settings of the scheduled backups (the routevpn-*.service units) and of
# scripts/backup.sh, restore.sh, pitr-*.sh and offsite-*.sh when you run
# them yourself (docs/operations/backup-restore.md). KEY=value lines, read
# by systemd and by a shell; no secrets here. Written by
# scripts/backup-setup.sh (make backup-setup), which never replaces it.
#
# The docker compose arguments of the stack that make up starts: its
# settings and its files. The jobs run in $checkout.
COMPOSE_FILES="$compose_files"
COMPOSE_PROFILES=$profiles
# Encrypt the dumps and everything that is copied off the host with age to
# this recipient (age1..., the public key). Its private key stays off this
# host.
BACKUP_AGE_RECIPIENT="$recipient_arg"
# Days a logical dump stays in $backups (empty: for ever). The dashboard's
# schedule overrides it once the runner applies it.
BACKUP_KEEP_DAYS=14
EOF
    chmod 0644 "$tmp"
    [ "$(id -u)" != 0 ] || chown root:root "$tmp"
    mv "$tmp" "$etc/backup.env"
    say "wrote $etc/backup.env"
  fi

  install -d -m 0700 "${own[@]}" "$backups"

  # --- units and drop-ins ------------------------------------------------------
  install -d -m 0755 "${own[@]}" "$systemd_dir"
  replace_superseded
  new_units=''
  new_timers=()
  for unit in "$checkout"/deployments/systemd/routevpn-*.service "$checkout"/deployments/systemd/routevpn-*.timer; do
    name=${unit##*/}
    if [ ! -e "$systemd_dir/$name" ]; then
      install -m 0644 "${own[@]}" "$unit" "$systemd_dir/$name"
      new_units=1
      case $name in *.timer) new_timers+=("$name") ;; esac
    elif ! cmp -s "$unit" "$systemd_dir/$name"; then
      warn "$systemd_dir/$name differs from this checkout's; left unchanged (to take this one: sudo install -m 0644 $unit $systemd_dir/$name && sudo systemctl daemon-reload)"
    fi
    case $name in *.timer) continue ;; esac
    dropin=$systemd_dir/$name.d/10-routevpn-checkout.conf
    want="# Written by scripts/backup-setup.sh (make backup-setup): the job runs the
# scripts of this checkout. A rerun from another checkout rewrites this
# file; your own settings go in another drop-in (systemctl edit $name).
[Unit]
ConditionPathExists=$checkout/compose.yaml

[Service]
WorkingDirectory=$checkout"
    if [ -e "$dropin" ] && [ "$(cat "$dropin")" = "$want" ]; then continue; fi
    [ ! -e "$dropin" ] || say "$dropin pointed elsewhere; now at $checkout"
    install -d -m 0755 "${own[@]}" "$systemd_dir/$name.d"
    printf '%s\n' "$want" >"$dropin.tmp"
    chmod 0644 "$dropin.tmp"
    mv "$dropin.tmp" "$dropin"
    new_units=1
  done
  say "the backup units are in $systemd_dir"
fi

# --- Enable and start ---------------------------------------------------------
[ -z "$new_units$replaced" ] || "$systemctl" daemon-reload
# The timers this run installed (one that was there before is the
# operator's: a timer turned off stays off), and the runner's always. The
# off-host timers are for offsite.env; the dashboard's destinations need
# neither them nor that file.
local_timers=(routevpn-pitr-full.timer routevpn-pitr-incremental.timer routevpn-pitr-prune.timer routevpn-backup.timer)
enable=()
for t in "${local_timers[@]}"; do
  case " ${new_timers[*]} " in *" $t "*) enable+=("$t") ;; esac
done
enable+=("$runner_timer")
"$systemctl" enable --now "${enable[@]}" || die "could not enable ${enable[*]}"
say "enabled: ${enable[*]}"
"$systemctl" start "$runner" || die "could not start $runner: journalctl -u $runner"
case " ${new_timers[*]} " in
  *" routevpn-pitr-full.timer "*)
    if "$systemctl" start --no-block routevpn-pitr-full.service; then
      say "started the first full base backup (journalctl -u routevpn-pitr-full.service)"
    else
      warn "could not start the first full base backup: sudo systemctl start routevpn-pitr-full.service"
    fi
    ;;
esac

# --- Wait for the runner -----------------------------------------------------
# since is the database's own clock and has the shape of now()'s output.
[[ $since =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}\ [0-9:.]+[+-][0-9:]+$ ]] || die "unexpected time from PostgreSQL: $since"
reported() {
  [ "$(psql_q "SELECT count(*) FROM backup_runner_state WHERE heartbeat_at >= '$since'::timestamptz" 2>/dev/null)" = 1 ]
}
say "waiting for the runner to report (up to ${wait_s}s)"
deadline=$(($(date +%s) + wait_s))
until reported; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    warn "the runner has not reported within ${wait_s}s. Its log: sudo journalctl -u $runner -n 50"
    "$systemctl" --no-pager status "$runner" >&2 || true
    exit 1
  fi
  sleep 2
done
say "the runner is online: Admin → Backups shows it"
recipient=$(sed -n 's/^BACKUP_AGE_RECIPIENT=//p' "$etc/backup.env" 2>/dev/null | tail -n 1 | tr -d "'\"") || recipient=''
[ -n "$recipient" ] ||
  warn "BACKUP_AGE_RECIPIENT is empty in $etc/backup.env: the backups are not encrypted and cannot go to an off-host destination. Set it (age-keygen; keep the private key off this host), then: sudo systemctl restart $runner"
"$systemctl" --no-pager list-timers 'routevpn-*' || true
