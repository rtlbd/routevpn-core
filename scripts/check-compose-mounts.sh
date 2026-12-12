#!/usr/bin/env bash
# Check that every file the production compose files bind-mount from this
# checkout exists (make compose-config). Compose resolves relative paths in
# an override file from the project directory (the repository root), not
# from the override's own directory, so a path written relative to
# deployments/ silently points outside the checkout.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD
missing=0
# Rendered first, so that a file compose refuses fails the check. The
# production hostnames are not in .env.example (the stack it describes is
# the development one, on a single name).
config=$(env -u TLS_CERT_DIR APP_HOST=app.example.com API_HOST=api.example.com docker compose --env-file .env.example -f compose.yaml -f deployments/compose.production.yaml config) ||
  { echo "check-compose-mounts: compose refused the production files (without TLS_CERT_DIR)" >&2; exit 1; }
while read -r src; do
  case "$src" in
    "$root"/*) [ -e "$src" ] || { echo "check-compose-mounts: production mounts missing ${src#"$root"/}" >&2; missing=1; } ;;
    *) echo "check-compose-mounts: production mounts $src, outside this checkout" >&2; missing=1 ;;
  esac
done < <(awk '$1 == "source:" && $2 ~ /^\// { print $2 }' <<< "$config" | sort -u)
[ "$missing" = 0 ] && echo "check-compose-mounts: every production bind mount is in this checkout"
exit "$missing"
