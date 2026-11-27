#!/usr/bin/env sh
# Creates the local development configuration with freshly generated random
# secrets:
#
#   .env                              from .env.example (mode 600)
#   secrets/jwt_private_key.pem       Ed25519 key that signs access tokens
#   secrets/totp_encryption_key       AES-256 key for TOTP secrets at rest
#
# Intended for local development only. Existing files are never overwritten,
# so running it again only adds what is missing. The secrets directory is
# mode 700; the files inside are 644 because the containers run as UID 65532
# and Docker bind-mounts secret files with their host permissions.
set -eu

cd "$(dirname "$0")/.."

command -v openssl >/dev/null 2>&1 || { echo "gen-dev-env: openssl is required" >&2; exit 1; }

if [ -e .env ]; then
  echo "gen-dev-env: .env already exists; leaving it unchanged"
else
  pg=$(openssl rand -hex 24)
  vk=$(openssl rand -hex 24)
  gf=$(openssl rand -hex 16)
  (
    umask 077
    sed \
      -e "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=${pg}/" \
      -e "s/^VALKEY_PASSWORD=.*/VALKEY_PASSWORD=${vk}/" \
      -e "s/^GRAFANA_ADMIN_PASSWORD=.*/GRAFANA_ADMIN_PASSWORD=${gf}/" \
      .env.example > .env
  )
  echo "gen-dev-env: wrote .env (mode 600) with random local secrets"
fi

mkdir -p secrets
chmod 700 secrets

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
