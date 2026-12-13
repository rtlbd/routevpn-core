#!/usr/bin/env sh
# Creates the local development configuration with freshly generated random
# secrets:
#
#   .env                              from .env.example (mode 600)
#   secrets/jwt_private_key.pem       Ed25519 key that signs access tokens
#   secrets/totp_encryption_key       AES-256 key for TOTP secrets at rest
#   secrets/pki/                      development PKI for Core <-> Agent mTLS:
#     root/root.crt, root/root.key      root CA (key stays here, never mounted)
#     issuing/issuing.{crt,key}         issuing CA used by the node gateway
#     nodegw/server.{crt,key}           gateway TLS certificate (nodegw, localhost, 127.0.0.1)
#   secrets/alertmanager/             empty: optional secret files of Alertmanager
#
# The PKI is created with the admin CLI (go run ./cmd/admin pki ...), so Go
# is required. Production PKI: docs/operations/pki.md.
#
# Intended for local development only. Existing files are never overwritten,
# so running it again only adds what is missing. The secrets directory is
# mode 700; the files inside are 644 because the containers run as UID 65532
# and Docker bind-mounts secret files with their host permissions.
set -eu

cd "$(dirname "$0")/.."

command -v openssl >/dev/null 2>&1 || { echo "gen-dev-env: openssl is required" >&2; exit 1; }

pki() { go run ./cmd/admin pki "$@"; }

if [ -e .env ]; then
  echo "gen-dev-env: .env already exists; leaving it unchanged"
else
  pg=$(openssl rand -hex 24)
  pa=$(openssl rand -hex 24)
  vk=$(openssl rand -hex 24)
  gf=$(openssl rand -hex 16)
  (
    umask 077
    sed \
      -e "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=${pg}/" \
      -e "s/^POSTGRES_APP_PASSWORD=.*/POSTGRES_APP_PASSWORD=${pa}/" \
      -e "s/^VALKEY_PASSWORD=.*/VALKEY_PASSWORD=${vk}/" \
      -e "s/^GRAFANA_ADMIN_PASSWORD=.*/GRAFANA_ADMIN_PASSWORD=${gf}/" \
      -e "s/^POSTGRES_REPLICATION_PASSWORD=.*/POSTGRES_REPLICATION_PASSWORD=$(openssl rand -hex 24)/" \
      -e "s/^VALKEY_REPLICATION_PASSWORD=.*/VALKEY_REPLICATION_PASSWORD=$(openssl rand -hex 24)/" \
      -e "s/^VALKEY_SENTINEL_PASSWORD=.*/VALKEY_SENTINEL_PASSWORD=$(openssl rand -hex 24)/" \
      -e "s/^VALKEY_SENTINEL_ADMIN_PASSWORD=.*/VALKEY_SENTINEL_ADMIN_PASSWORD=$(openssl rand -hex 24)/" \
      .env.example > .env
  )
  echo "gen-dev-env: wrote .env (mode 600) with random local secrets"
fi

# Added in Phase 7: an .env created earlier lacks the application role.
if ! grep -q '^POSTGRES_APP_PASSWORD=' .env; then
  {
    echo ""
    echo "# Least-privileged application role (ADR-0022), added by gen-dev-env.sh"
    echo "POSTGRES_APP_USER=routevpn_app_user"
    echo "POSTGRES_APP_PASSWORD=$(openssl rand -hex 24)"
  } >> .env
  echo "gen-dev-env: added POSTGRES_APP_USER and POSTGRES_APP_PASSWORD to .env"
fi

# Added in Phase 8: the HA overlay's replication and Sentinel secrets.
if ! grep -q '^POSTGRES_REPLICATION_PASSWORD=' .env; then
  {
    echo ""
    echo "# High availability (compose.ha.yaml), added by gen-dev-env.sh"
    echo "POSTGRES_REPLICATION_USER=routevpn_replicator"
    echo "POSTGRES_REPLICATION_PASSWORD=$(openssl rand -hex 24)"
    echo "VALKEY_REPLICATION_PASSWORD=$(openssl rand -hex 24)"
    echo "VALKEY_SENTINEL_USERNAME=routevpn"
    echo "VALKEY_SENTINEL_PASSWORD=$(openssl rand -hex 24)"
    echo "VALKEY_SENTINEL_ADMIN_PASSWORD=$(openssl rand -hex 24)"
  } >> .env
  echo "gen-dev-env: added the HA replication and Sentinel secrets to .env"
fi

mkdir -p secrets
chmod 700 secrets
# Alertmanager (observability profile) looks here for its optional secret
# files (docs/operations/monitoring.md#configuring-the-receiver). The
# directory is made now, empty, so that Docker does not create it as root at
# the first start.
mkdir -p secrets/alertmanager

if [ -e secrets/jwt_private_key.pem ]; then
  echo "gen-dev-env: secrets/jwt_private_key.pem already exists; leaving it unchanged"
else
  openssl genpkey -algorithm ed25519 -out secrets/jwt_private_key.pem
  chmod 644 secrets/jwt_private_key.pem
  echo "gen-dev-env: wrote secrets/jwt_private_key.pem (Ed25519, PKCS#8)"
fi

if [ -e secrets/totp_encryption_key ]; then
  echo "gen-dev-env: secrets/totp_encryption_key already exists; leaving it unchanged"
else
  openssl rand -base64 32 > secrets/totp_encryption_key
  chmod 644 secrets/totp_encryption_key
  echo "gen-dev-env: wrote secrets/totp_encryption_key (32 random bytes, base64)"
fi

# Development PKI. Each step runs only if its output is missing.
if [ ! -e secrets/pki/root/root.crt ] || [ ! -e secrets/pki/issuing/issuing.crt ] || [ ! -e secrets/pki/nodegw/server.crt ]; then
  command -v go >/dev/null 2>&1 || { echo "gen-dev-env: Go is required to create the development PKI" >&2; exit 1; }
fi
if [ -e secrets/pki/root/root.crt ]; then
  echo "gen-dev-env: secrets/pki/root already exists; leaving it unchanged"
else
  pki init-root --out secrets/pki/root --name "RouteVPN Development Root CA"
fi
if [ -e secrets/pki/issuing/issuing.crt ]; then
  echo "gen-dev-env: secrets/pki/issuing already exists; leaving it unchanged"
else
  pki issue-intermediate --root-dir secrets/pki/root --out secrets/pki/issuing --name "RouteVPN Development Issuing CA"
  # Readable by the containers (UID 65532), like the other development secrets.
  chmod 644 secrets/pki/issuing/issuing.key
fi
if [ -e secrets/pki/nodegw/server.crt ]; then
  echo "gen-dev-env: secrets/pki/nodegw already exists; leaving it unchanged"
else
  # 397 days (the maximum) so a development stack keeps starting; renew by
  # deleting secrets/pki/nodegw and running this script again.
  pki issue-server --ca-dir secrets/pki/issuing --out secrets/pki/nodegw --dns nodegw,localhost --ip 127.0.0.1 --days 397
  chmod 644 secrets/pki/nodegw/server.key
fi
