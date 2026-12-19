# shellcheck shell=bash
# The systemd units of deployments/systemd as earlier releases had them, for
# scripts/bootstrap-server.sh and scripts/backup-setup.sh. Both leave an
# installed unit that differs from the checkout's alone, since it may be the
# operator's edit; a file that is byte for byte one of these is not, and is
# replaced by the checkout's.

# sha256 of each superseded unit file, and why it was replaced.
superseded_units=(
  # routevpn-backup-runner.service, v0.2.4 to v0.2.10:
  # ExecStart=scripts/backup-runner.sh, which systemd refuses ("Neither a
  # valid executable name nor an absolute path"), so the runner never started.
  7eaa51f37ede19ac204939d071dbfc686d9d60c88c3a92e36a87f9d8de91706f
)

# unit_superseded FILE: FILE is one of the units above.
unit_superseded() {
  local sum
  sum=$(sha256sum <"$1") || return 1
  sum=${sum%% *}
  case " ${superseded_units[*]} " in *" $sum "*) return 0 ;; esac
  return 1
}
