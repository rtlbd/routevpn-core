#!/bin/sh
# Entrypoint of the Valkey Sentinels of the HA overlay (compose.ha.yaml,
# docs/operations/high-availability.md). Runs as root in the valkey image.
#
# Users of the Sentinel itself (passwords stored only as SHA-256):
#   default            disabled
#   routevpn-sentinel  the other Sentinels and the data nodes (all commands)
#   $VALKEY_SENTINEL_USERNAME
#                      the application: it can look up the primary and
#                      watch failover events, nothing else (no FAILOVER,
#                      SET, RESET or MONITOR)
#
# Sentinel rewrites its configuration as it learns the topology, so the
# file lives on the tmpfs and is generated again at every start.
set -eu

: "${VALKEY_SENTINEL_PASSWORD:?}" "${VALKEY_SENTINEL_ADMIN_PASSWORD:?}" "${VALKEY_ANNOUNCE_HOST:?}"
: "${VALKEY_INITIAL_PRIMARY:?}" "${VALKEY_SENTINEL_MASTER:?}"
user=${VALKEY_SENTINEL_USERNAME:-routevpn}
case $VALKEY_SENTINEL_ADMIN_PASSWORD in
  *[!A-Za-z0-9._~+/=-]*)
    echo "sentinel-entrypoint: VALKEY_SENTINEL_ADMIN_PASSWORD may only contain A-Z a-z 0-9 . _ ~ + / = -" >&2
    exit 1
    ;;
esac
printf '%s' "$user" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || {
  echo "sentinel-entrypoint: VALKEY_SENTINEL_USERNAME is not a valid user name" >&2
  exit 1
}

umask 077
sha() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }
m=$VALKEY_SENTINEL_MASTER

cat > /data/sentinel.conf <<EOF
port 26379
dir /data
sentinel resolve-hostnames yes
sentinel announce-hostnames yes
sentinel announce-ip $VALKEY_ANNOUNCE_HOST
user default off
user routevpn-sentinel on #$(sha "$VALKEY_SENTINEL_ADMIN_PASSWORD") ~* &* +@all
user $user on #$(sha "$VALKEY_SENTINEL_PASSWORD") resetchannels &+sentinel &+slave &+sdown &-sdown &+switch-master &+reboot -@all +sentinel|get-master-addr-by-name +sentinel|sentinels +sentinel|replicas +subscribe +unsubscribe +ping +hello +client|setname +client|setinfo
sentinel sentinel-user routevpn-sentinel
sentinel sentinel-pass "$VALKEY_SENTINEL_ADMIN_PASSWORD"
sentinel monitor $m $VALKEY_INITIAL_PRIMARY 6379 ${VALKEY_SENTINEL_QUORUM:-2}
sentinel auth-user $m routevpn-sentinel
sentinel auth-pass $m "$VALKEY_SENTINEL_ADMIN_PASSWORD"
sentinel down-after-milliseconds $m ${VALKEY_SENTINEL_DOWN_AFTER_MS:-5000}
sentinel failover-timeout $m ${VALKEY_SENTINEL_FAILOVER_TIMEOUT_MS:-60000}
sentinel parallel-syncs $m 1
EOF

exec docker-entrypoint.sh valkey-server /data/sentinel.conf --sentinel
