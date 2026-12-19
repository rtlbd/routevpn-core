#!/usr/bin/env bash
# The units of deployments/systemd as systemd itself reads them:
# `systemd-analyze verify` on every service and timer, which fails on a
# setting systemd refuses (the runner's ExecStart=scripts/... of v0.2.4 to
# v0.2.10 was one; scripts/lib/units.sh). Any message about these units
# counts as a failure; systemd's warnings about the machine's own units (a
# CI runner's, for one) do not.
# Needs systemd-analyze (systemd 255 or newer), not a running systemd.
#
#   make test-systemd-units
set -euo pipefail

cd "$(dirname "$0")/../.."
command -v systemd-analyze >/dev/null || {
  echo "systemd-units-test: systemd-analyze is not installed" >&2
  exit 1
}
work=$(mktemp -d)
trap 'rm -r -- "$work"' EXIT

fail=0
# verify DIR: systemd-analyze verify on every unit in DIR; fails, printing
# what it says, on an error or on any message that names one of them.
verify() {
  local out ours rc=0
  out=$(cd "$1" && systemd-analyze verify --man=no ./*.service ./*.timer 2>&1) || rc=$?
  ours=$(grep -F -e "$1/" -e routevpn- <<<"$out" || true)
  if [ "$rc" != 0 ]; then
    printf '%s\n' "$out"
    return 1
  fi
  [ -z "$ours" ] || printf '%s\n' "$ours"
  [ -z "$ours" ]
}

mkdir "$work/units"
cp deployments/systemd/routevpn-*.service deployments/systemd/routevpn-*.timer "$work/units/"
n=$(find "$work/units" -name 'routevpn-*' | wc -l)
if out=$(verify "$work/units" 2>&1) && [ "$n" = 14 ]; then
  echo "  ok   the $n units of deployments/systemd"
else
  echo "  FAIL the units of deployments/systemd ($n):" >&2
  printf '%s\n' "$out" >&2
  fail=1
fi

# The check itself: it refuses the runner's unit of the earlier releases.
mkdir "$work/old"
cp "$work/units/"* "$work/old/"
sed -i 's|^ExecStart=/bin/bash scripts/backup-runner.sh$|ExecStart=scripts/backup-runner.sh|' "$work/old/routevpn-backup-runner.service"
if verify "$work/old" >/dev/null 2>&1; then
  echo "  FAIL the check passes the runner's unit that systemd refused" >&2
  fail=1
else
  echo "  ok   the check refuses the runner's unit of v0.2.4 to v0.2.10"
fi

if [ "$fail" != 0 ]; then
  echo "systemd-units-test: FAILED" >&2
  exit 1
fi
echo "systemd-units-test: all passed"
