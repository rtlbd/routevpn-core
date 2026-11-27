# Deployment

**Status:** single-host production *topology* is defined and validated
(`docker compose config`). It has not been run in production. See
[known-limitations.md](../roadmap/known-limitations.md).

## Artefacts

- One OCI image containing `/app/api`, `/app/worker` and `/app/migrate`, built
  by `make docker-build` or CI. Version metadata is stamped with `-ldflags`
  (`/app/api version`).
- Publish images to a registry and deploy **by digest**
  (`ROUTEVPN_IMAGE=registry.example.com/routevpn-core@sha256:…`). Never
  build on production hosts.

## CI vs. deployment

The workflows in `.github/workflows/` (one file per check) run only checks. It has no secrets and no
deploy step. A deployment workflow, added when the target environment exists,
must:

- run on `workflow_dispatch` or a release tag, using a GitHub Environment
  with required reviewers
- take the image digest produced and scanned by CI
- read secrets from the environment, never from the repository
- run `migrate up` as its own step, then roll out api and worker, then run
  smoke tests (`make e2e E2E_BASE_URL=https://…`)

## Single-host production procedure

1. Prepare the host: Docker plus the Compose plugin, a firewall allowing only
   80 and 443 (plus SSH from admin networks), NTP.
2. Create `/etc/routevpn/` with `.env` (production values, `APP_ENV` is set
   by the override), `PUBLIC_BIND=0.0.0.0`, `TLS_CERT_DIR=/etc/routevpn/tls`,
   `ROUTEVPN_IMAGE=<digest>`, and `DATABASE_ALLOW_INSECURE=true` (only
   because PostgreSQL is co-located on the internal Docker network).
   Identity settings: `SECRETS_DIR=/etc/routevpn/secrets` holding
   `jwt_private_key.pem` and `totp_encryption_key` (created as described in
   [secrets-management.md](../security/secrets-management.md)), and for the
   worker `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`,
   `SMTP_FROM`, `SMTP_TLS_MODE` (`starttls` or `tls`; `none` is refused) and
   `AUTH_EMAIL_LINK_BASE_URL` (https URL of the client app). The production
   override refuses to start without them, and it disables Mailpit.
3. Install the TLS certificate ([certificate-management.md](../security/certificate-management.md)).
4. Deploy:

```bash
export COMPOSE="docker compose --env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml"
$COMPOSE pull
$COMPOSE run --rm migrate /app/migrate up      # explicit, before rollout
$COMPOSE up -d --no-build --wait
$COMPOSE ps
make e2e E2E_BASE_URL=https://api.example.com
```

5. First deployment only: create the first superadmin and enrol 2FA
   ([installation.md](installation.md#first-administrator)):
   `printf '%s' "$PW" | $COMPOSE run --rm -T admin create-superadmin --email ops@example.com`.

Note: in production `make e2e` runs only the probes that need no Mailpit
(the identity flows skip themselves without `E2E_MAILPIT_URL`).

## Upgrades

1. Check the release notes for migrations. They must follow expand/contract
   ([migration-policy.md](../database/migration-policy.md)).
2. Take a backup ([backup-restore.md](backup-restore.md)).
3. Run `migrate up` with the new image. Old API and worker instances keep
   working, because readiness accepts a newer schema.
4. Roll out api and worker (`up -d`). Shutdown is graceful: readiness
   reports `draining` for `HTTP_DRAIN_DELAY`, in-flight requests finish
   within `HTTP_SHUTDOWN_TIMEOUT`, and in-flight jobs finish within
   `WORKER_SHUTDOWN_TIMEOUT`. Anything still running is requeued
   (`interrupted`).
5. Smoke test, then watch error-rate and queue alerts.

## Rollback

- Application: redeploy the previous image digest. This is safe because
  migrations are backward compatible.
- Schema: prefer a roll-forward fix. If a down migration is unavoidable:
  backup, then `migrate down --confirm` (refused in production without
  `--confirm`).

## PostgreSQL major-version upgrades

Since the PostgreSQL 18 images, container data lives in
`/var/lib/postgresql/<major>/docker` and the single volume is mounted at
`/var/lib/postgresql` (see `compose.yaml`). A newer-major container
**refuses to start** on a volume that holds an older major's data (verified for
17 → 18). It exits with an error and changes nothing, so existing data is
safe, but the stack stays down until you migrate.

Upgrade an existing installation (dump and restore, with downtime). Take the
dump **before** pulling or checking out the new `compose.yaml`, while the old
PostgreSQL container is still running:

```bash
docker compose stop api worker nginx
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom' > pre-upgrade.dump
git pull                                 # now the newer-PostgreSQL compose.yaml
docker compose down                      # keeps volumes
docker volume rm routevpn_pgdata         # only after verifying pre-upgrade.dump (pg_restore --list)
docker compose up -d postgres --wait     # fresh volume on the new major
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner --exit-on-error' < pre-upgrade.dump
docker compose up -d --wait              # migrate, api, worker, nginx
```

Development environments can simply run `docker compose down -v` and start
again. For large production databases use `pg_upgrade --link` instead.
Always take and test a backup first ([backup-restore.md](backup-restore.md)).
