# Secrets Management

## Inventory

| Secret | Used by | Supplied via | Rotation |
|---|---|---|---|
| PostgreSQL password (in `DATABASE_URL`) | api, worker, migrate | `DATABASE_URL` or `DATABASE_URL_FILE` | Rotate the DB role password, update the secret, rolling restart |
| `VALKEY_PASSWORD` | api, valkey | env or `VALKEY_PASSWORD_FILE` | Update Valkey ACL, then the clients |
| `GRAFANA_ADMIN_PASSWORD` | grafana | env | On staff change |
| JWT signing keys (Phase 2) | api | `_FILE` (PEM), several keys with `kid` | Every 90 days, overlapping ([token-security.md](token-security.md)) |
| Internal CA key + Core certs (Phase 4) | api/worker | files | [certificate-management.md](certificate-management.md) |
| Payment provider keys and webhook secrets (Phase 6) | api, worker | `_FILE` | Per provider policy |
| SMTP credentials (Phase 6) | worker | `_FILE` | Annually or on compromise |
| TLS edge certificate | nginx | `TLS_CERT_DIR` mount | ACME or 90-day renewal |
| 3x-ui credentials | Agent (node-local only) | node config | Per node, never sent to Core |

## Detection

`gitleaks` scans the whole git history on every push and pull request
(`gitleaks.yml`, config `.gitleaks.toml`). Locally, run `make gitleaks`. A
secret that reaches the history must be rotated immediately. Removing it
in a later commit is not enough. Your own gitignored `.env` is not scanned
by the CI job (it only sees commits).

`.gitleaks.toml` has one allowlist entry, for a known false positive: the
`generic-api-key` rule reads the version in an image reference such as
`valkey/valkey:9.2.0-alpine3.24` as a secret ("key" is inside "valkey"). It
matches only a value that is exactly `MAJOR.MINOR.PATCH-alpine[base]`, so any
other value is still reported. Add new entries only for verified false
positives, with a comment.

## Rules

1. **Never commit secrets.** `.env`, `secrets/`, `*.pem` and `*.key` are
   git-ignored and excluded from the Docker build context
   (`.dockerignore`). Only `.env.example` with `change-me` placeholders is
   committed.
2. **Prefer files over environment variables in production.** Every secret
   variable `X` accepts `X_FILE` (Docker or Compose secrets, mounted
   read-only). Setting both `X` and `X_FILE` is a configuration error.
3. **No secrets in images or CI workflows.** The CI workflow uses only
   throwaway CI passwords for ephemeral service containers. Deployment
   secrets live in the deployment environment or a GitHub Environment with
   required reviewers, never in YAML.
4. **No secrets in logs, errors or job payloads.** Enforced by
   `config.Secret`, logger redaction, and the configuration loader never
   echoing values. Job payloads must reference secrets by ID, never embed
   them.
5. **Least privilege.** Each component receives only the secrets it uses
   (for example, the worker has no Valkey password in Phase 1).
6. **Local development** uses `scripts/gen-dev-env.sh`, which generates
   random secrets into a mode-600 `.env`. Development secrets must never be
   reused elsewhere.

## Using Docker secrets with Compose (production pattern)

```yaml
services:
  api:
    environment:
      DATABASE_URL_FILE: /run/secrets/database_url
      VALKEY_PASSWORD_FILE: /run/secrets/valkey_password
    secrets: [database_url, valkey_password]
secrets:
  database_url:
    file: /etc/routevpn/secrets/database_url
  valkey_password:
    file: /etc/routevpn/secrets/valkey_password
```

Secret files are owned by root with mode `0400` on the host and are mounted
read-only into containers.
