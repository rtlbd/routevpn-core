#!/usr/bin/env sh
# Creates .env from .env.example with freshly generated random secrets.
# Intended for local development only. Refuses to overwrite an existing .env.
set -eu

cd "$(dirname "$0")/.."

if [ -e .env ]; then
  echo "gen-dev-env: .env already exists; remove it first if you want new secrets" >&2
  exit 1
fi
command -v openssl >/dev/null 2>&1 || { echo "gen-dev-env: openssl is required" >&2; exit 1; }

pg=$(openssl rand -hex 24)
vk=$(openssl rand -hex 24)
gf=$(openssl rand -hex 16)

umask 077
sed \
  -e "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=${pg}/" \
  -e "s/^VALKEY_PASSWORD=.*/VALKEY_PASSWORD=${vk}/" \
  -e "s/^GRAFANA_ADMIN_PASSWORD=.*/GRAFANA_ADMIN_PASSWORD=${gf}/" \
  .env.example > .env

echo "gen-dev-env: wrote .env (mode 600) with random local secrets"
