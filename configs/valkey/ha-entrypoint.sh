#!/bin/sh
# Entrypoint of the Valkey data nodes of the HA overlay (compose.ha.yaml,
# docs/operations/high-availability.md). Runs as root in the valkey image;
# the image's entrypoint then drops to the valkey user.
#
# Users (passwords stored only as SHA-256 in the ACL file):
#   default            the application; dangerous commands denied (ROLE
#                      allowed), no Pub/Sub channels
#   replicator         replication between the data nodes
#   routevpn-sentinel  the Sentinels (the commands Sentinel needs only)
#
# The role is decided at every start: the node asks the Sentinels for the
# current primary and replicates from it, unless that is this node. With no
# Sentinel answering (a new deployment), the node named by
# VALKEY_INITIAL_PRIMARY is the primary and the others replicate from it.
set -eu

: "${VALKEY_PASSWORD:?}" "${VALKEY_REPLICATION_PASSWORD:?}" "${VALKEY_SENTINEL_ADMIN_PASSWORD:?}"
: "${VALKEY_ANNOUNCE_HOST:?}" "${VALKEY_INITIAL_PRIMARY:?}" "${VALKEY_SENTINEL_MASTER:?}"

# masterauth is the one password the server needs in clear text (it sends
# it to the primary); it is written to a config file, so it must not be
# able to break out of its quoted value.
case $VALKEY_REPLICATION_PASSWORD in
  *[!A-Za-z0-9._~+/=-]*)
    echo "ha-entrypoint: VALKEY_REPLICATION_PASSWORD may only contain A-Z a-z 0-9 . _ ~ + / = -" >&2
    exit 1
    ;;
esac

umask 077
sha() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }

{
  # ROLE (read-only; in @dangerous) lets a Sentinel client confirm that the
  # server it was sent to really is the primary. No Pub/Sub channels: the
  # application uses none, and a message forged on __sentinel__:hello could
  # make the Sentinels follow another "primary".
  printf 'user default on #%s ~* resetchannels +@all -@dangerous +role +info\n' "$(sha "$VALKEY_PASSWORD")"
  printf 'user replicator on #%s resetchannels -@all +psync +sync +replconf +ping\n' "$(sha "$VALKEY_REPLICATION_PASSWORD")"
  # As documented for Sentinel (with its hello channel only).
  printf 'user routevpn-sentinel on #%s resetchannels &__sentinel__:hello -@all +multi +exec +slaveof +replicaof +ping +subscribe +publish +info +role +config|rewrite +client|setname +client|kill +script|kill\n' \
    "$(sha "$VALKEY_SENTINEL_ADMIN_PASSWORD")"
} > /data/users.acl

# Ask the Sentinels which node is the primary. valkey-cli exits 0 on error
# replies, so the answer itself is checked (a host name, then a port).
primary=
for s in ${VALKEY_SENTINELS:-}; do
  out=$(VALKEYCLI_AUTH=$VALKEY_SENTINEL_ADMIN_PASSWORD timeout 3 valkey-cli --raw --user routevpn-sentinel \
    -h "${s%:*}" -p "${s##*:}" SENTINEL get-master-addr-by-name "$VALKEY_SENTINEL_MASTER" 2>/dev/null) || continue
  host=$(printf '%s\n' "$out" | sed -n 1p)
  port=$(printf '%s\n' "$out" | sed -n 2p)
  if printf '%s' "$host" | grep -Eq '^[A-Za-z0-9.-]{1,253}$' && printf '%s' "$port" | grep -Eq '^[0-9]{1,5}$'; then
    primary="$host $port"
    break
  fi
done
if [ -z "$primary" ]; then
  primary="$VALKEY_INITIAL_PRIMARY 6379"
  echo "ha-entrypoint: no Sentinel answered; initial primary: $VALKEY_INITIAL_PRIMARY" >&2
else
  echo "ha-entrypoint: the Sentinels name $primary as the primary" >&2
fi

{
  printf 'masteruser replicator\n'
  printf 'masterauth "%s"\n' "$VALKEY_REPLICATION_PASSWORD"
  printf 'replica-announce-ip %s\n' "$VALKEY_ANNOUNCE_HOST"
  if [ "${primary% *}" != "$VALKEY_ANNOUNCE_HOST" ]; then
    printf 'replicaof %s\n' "$primary"
  fi
} > /data/valkey.conf

exec docker-entrypoint.sh valkey-server /data/valkey.conf --aclfile /data/users.acl \
  --save '' --appendonly no --maxmemory "${VALKEY_MAXMEMORY:-256mb}" \
  --maxmemory-policy noeviction --protected-mode yes
