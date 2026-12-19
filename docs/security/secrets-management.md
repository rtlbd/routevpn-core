# Secrets Management

## Inventory

| Secret | Used by | Supplied via | Rotation |
|---|---|---|---|
| PostgreSQL owner password (`POSTGRES_PASSWORD`, in migrate's `DATABASE_URL`) | migrate only (since Phase 7) | `DATABASE_URL` or `DATABASE_URL_FILE` | Rotate the role password (`ALTER ROLE`), update the secret |
| PostgreSQL application password (`POSTGRES_APP_PASSWORD`) | api, worker, nodegw, admin CLI; migrate provisions it | `DATABASE_URL` of the services; `DATABASE_APP_PASSWORD` for migrate | Change it in `.env`, run `migrate up` (it updates the role), then restart the services ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)) |
| `VALKEY_PASSWORD` | api, nodegw, valkey | env or `VALKEY_PASSWORD_FILE` | Change it in `.env` and recreate valkey (its ACL file is rewritten at start), then the clients |
| `GRAFANA_ADMIN_PASSWORD` | grafana (profile `grafana`; required in the env file whatever the profiles) | env | On staff change |
| JWT signing key (Ed25519, PKCS#8 PEM) | api | `AUTH_JWT_PRIVATE_KEY_FILE`; compose secret `jwt_private_key` | Every 90 days, overlapping via `AUTH_JWT_PREVIOUS_PUBLIC_KEYS_FILE` ([token-security.md](token-security.md#rotation)) |
| TOTP encryption key (32 bytes, base64) | api, worker | `AUTH_TOTP_ENCRYPTION_KEY_FILE`; compose secret `totp_encryption_key` | Offline rotation with `admin rotate-totp-key` while the API and the worker are stopped ([key-rotation.md](../operations/key-rotation.md)); back it up with the DB credentials. Also keys scratch card hashes (ADR-0031): without it, unused cards cannot be activated; and seals Core-generated device private keys (ADR-0034): without it, those devices need a new configuration, and with it plus a database copy an attacker can use their tunnels; and seals the server private keys of Core-managed VPN engines (ADR-0035): with it plus a database copy an attacker holds every managed node's VPN identity |
| Internal CA key + Core certs (Phase 4) | api/worker | files | [certificate-management.md](certificate-management.md) |
| Payment provider keys and webhook secrets (Phase 6) | api, worker | `_FILE` | Per provider policy |
| SMTP credentials | worker | `SMTP_PASSWORD` or `SMTP_PASSWORD_FILE` | Annually or on compromise |
| TLS edge certificate (Cloudflare Origin Certificate) | nginx | `certs/privkey.pem` on the server (a placeholder in git; the certificate `certs/fullchain.pem` is public and committed; `TLS_CERT_DIR` overrides the directory), ADR-0036 | Up to 15 years; reissue in Cloudflare on compromise |
| CI deploy SSH key | the release workflow's deploy job | GitHub Environment `production` secret `DEPLOY_SSH_KEY`; public half in the deploy user's `authorized_keys`, limited to the deploy command (ADR-0037, [ci-deploy.md](../operations/ci-deploy.md)) | On staff change or suspicion: new key with `bootstrap-server.sh --ci-pubkey`, remove the old line, update the secret |
| Backup encryption key (age identity) | the operator, to restore a backup or the copy of the secrets | Never on the host. The host holds only the public recipient, `BACKUP_AGE_RECIPIENT` in `/etc/routevpn/backup.env` ([backup-restore.md](../operations/backup-restore.md)) | New key pair, then the new recipient in `backup.env`. Keep the old identity for as long as backups encrypted to it are kept |
| Off-host storage credentials | the off-host copy jobs | `/etc/routevpn/offsite.env` (root, 0600), or the files it names ([backup-restore.md](../operations/backup-restore.md#off-host-copies)) | Per provider policy; write-only (no delete) |
| Alert delivery: relay password, webhook URL, heartbeat URL | alertmanager | files in `${SECRETS_DIR}/alertmanager/` (UID 65534, 0400; [monitoring.md](../operations/monitoring.md#configuring-the-receiver)) | With the SMTP credentials; the worker has its own copy of the password in `.env` |
| 3x-ui credentials | Agent (node-local only) | node config | Per node, never sent to Core |

## Detection

`gitleaks` scans the whole git history on every push and pull request
(`gitleaks.yml`, config `.gitleaks.toml`). Locally, run `make gitleaks`. A
secret that reaches the history must be rotated immediately. Removing it
in a later commit is not enough. Your own gitignored `.env` is not scanned
by the CI job (it only sees commits).

`.gitleaks.toml` allowlists only verified false positives, each matched by
its exact value (and, for most, its file) and explained in a comment there.
One example: the `generic-api-key` rule reads the version in an image
reference such as `valkey/valkey:9.2.0-alpine3.24` as a secret ("key" is
inside "valkey"); the entry matches only a value that is exactly
`MAJOR.MINOR.PATCH-alpine[base]`, so any other value is still reported. Add
new entries only for verified false positives, with a comment.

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

Docker Compose (without Swarm) bind-mounts secret files **with their host
ownership and permissions**, and the application containers run as UID
65532. Make each file readable by that user only, inside a directory only
root can list.

**On a host that CI deploys to, `scripts/bootstrap-server.sh` has done
this. Do not run the commands below there.** That host's directory is
`root:deploy`, mode 0710, because the deploy user must pass through it
(Compose checks that the secret files exist; the deploy user cannot read
them). With mode 0700 it cannot, and deploys fail. Leave the modes the
script set as they are ([ci-deploy.md](../operations/ci-deploy.md)).

On a host you set up by hand:

```bash
install -d -m 0700 -o root -g root /etc/routevpn/secrets
openssl genpkey -algorithm ed25519 -out /etc/routevpn/secrets/jwt_private_key.pem
openssl rand -base64 32 > /etc/routevpn/secrets/totp_encryption_key
chown 65532:65532 /etc/routevpn/secrets/jwt_private_key.pem /etc/routevpn/secrets/totp_encryption_key
chmod 0400 /etc/routevpn/secrets/jwt_private_key.pem /etc/routevpn/secrets/totp_encryption_key
```

(A file owned by root with mode `0400` would not be readable inside the
container.) `compose.yaml` mounts `jwt_private_key.pem` and
`totp_encryption_key` from `${SECRETS_DIR:-./secrets}`; set
`SECRETS_DIR=/etc/routevpn/secrets` in production. The development script
`scripts/gen-dev-env.sh` uses mode `0644` files in a `0700` directory instead,
because it runs as an unprivileged developer who cannot `chown`.

## Backup and recovery

No database backup holds these secrets, and a restored database is of
little use without them, the TOTP encryption key above all.

- On a host that CI deploys to, every secret the host holds is under
  `/etc/routevpn`. `scripts/secrets-backup.sh` packs that directory into one
  file, encrypted with `age` to a recipient whose private key is not on the
  host. It writes nothing unencrypted to disk, refuses to run without a
  recipient, and prints names only
  ([ci-deploy.md](../operations/ci-deploy.md#the-copy-of-the-secrets)).
  Nothing makes the copy by itself.
- The copy is encrypted, not signed: `age` gives no authenticity and the
  recipient is public, so anyone who can replace the stored file can make
  one that, restored as root (`tar -xpf - -C /`), writes any file on the new
  host. Record the SHA-256 the script prints when it makes the copy, away
  from the copy, and compare it before restoring
  ([disaster-recovery.md](../operations/disaster-recovery.md#secrets)).
- Make a new copy after every rotation in the table above and after every
  change to `.env`. An old copy restores old keys.
- Restoring it, and what each missing secret costs:
  [disaster-recovery.md](../operations/disaster-recovery.md#secrets).
- The copy and its age key together open everything on the host. By default
  the copy is encrypted to the recipient of the database backups, so that
  one key also opens those: keep the key offline, in two places, and store
  the copy away from the database backups. `--recipient` encrypts the copy
  to another key.
- Not on the host, and so not in the copy: the root CA key (offline,
  [pki.md](../operations/pki.md)), the private half of the CI deploy key
  (a GitHub secret) and the age keys themselves.
