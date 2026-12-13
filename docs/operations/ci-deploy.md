# Deploying from CI over SSH

A `vX.Y.Z` tag on `main` builds and pushes the images (`release.yml`) and
then deploys them to the production host over SSH
([ADR-0037](../architecture/architecture-decisions/0037-ci-deploy-over-ssh.md)).
Only the Core is deployed; nodes are upgraded separately.

**Status:** tested in Docker (`make test-deploy`, 40 checks). Not yet run
from GitHub against a real host.

## How it works

```
release job ──► GHCR (both images, by digest)
deploy job  ──ssh (pinned host key, forced command)──► /usr/local/bin/routevpn-deploy
               stdin: tag, image digests, pull token, bundle
host: lock → unpack releases/<tag>-<time> → Cloudflare ranges → pull by digest
      → backup → migrate up → up --wait → check images → current, prune
      (failure after the migration: the previous release is started again)
deploy job  ──► https://<site>/healthz through Cloudflare
```

On the host:

| Path | What |
|---|---|
| `/etc/routevpn/.env` | production settings (root:deploy, 0640) |
| `/etc/routevpn/deploy.conf` | settings of the deploy command |
| `/etc/routevpn/secrets/` | `jwt_private_key.pem`, `totp_encryption_key`, `pki/` (keys: UID 65532, 0400) |
| `/etc/routevpn/certs/` | `fullchain.pem`, `privkey.pem` (0640, GID 101, which may have another name on the host, such as `_ssh` on Ubuntu; add no one to it), `origin-pull-ca.pem` (copied from each release: change it in the repository, never only here) |
| `/opt/routevpn/releases/<tag>-<time>/` | the Compose files, configuration and scripts of each release |
| `/opt/routevpn/current` | link to the running release |
| `/opt/routevpn/state/images.env` | the running image digests, tag and release |
| `/opt/routevpn/state/deploys.log` | one line per deploy: time, tag, result, images |
| `/opt/routevpn/shared/agent-release/` | the Agent release served to new nodes |
| `/var/backups/routevpn/` | the backup taken before each deploy |

## One-time setup

### 1. Prepare the host

Docker with the Compose plugin, `curl`, `openssl`, and an SSH server. Clone
the repository at the tag you will deploy first, then:

```bash
sudo scripts/bootstrap-server.sh \
  --app-domain app.rtlbd.com --api-domain api.rtlbd.com \
  --gateway nodegw.rtlbd.com \
  --smtp-host smtp.example.com --smtp-user routevpn \
  --smtp-from 'RouteVPN <no-reply@example.com>' \
  --origin-key origin.key \
  --pki-dir ./offline-pki \
  --ci-pubkey routevpn-deploy.pub --ci-from 198.51.100.0/24
```

Anything left out is asked for (the SMTP password is always asked for, or
read from `--smtp-password-file`, never an argument). `--help` lists every
option. Rerunning it is safe: it adds what is missing and never overwrites a
file it wrote before.

- **Two names** (ADR-0036): `--app-domain` is the dashboard with its whole
  API, the admin API included (`APP_HOST`; e-mail links go there);
  `--api-domain` is the external API (`API_HOST`, and `PUBLIC_URL`, which
  the node setup command and its probe use). They must differ, and the
  gateway must be neither. A `.env` written by an earlier version of the
  script lacks `APP_HOST` and `API_HOST`: add them, and set `PUBLIC_URL`
  to `https://API_HOST`; the deploy command refuses to run without them.
- **Passwords and keys** are random (`openssl rand`; Ed25519 JWT key; 32-byte
  TOTP key). They never leave the host.
- **Origin Certificate**: the certificate is committed in
  `certs/fullchain.pem` (`rtlbd.com`, `*.rtlbd.com`), so only its private
  key is needed: pass `--origin-key`, or paste it when asked (it is not
  shown). `--origin-cert` overrides the committed certificate. The script
  refuses the repository's placeholders, a key that does not match the
  certificate, an expired certificate, and one that does not cover both
  names.
- **Node PKI**:
  - Recommended: make it on an offline machine
    ([pki.md](pki.md#production-setup)) and pass `--pki-dir`. Only
    `root.crt`, `issuing.*` and `server.*` are copied; `root.key` never is.
  - Alternatively `--generate-pki --image ghcr.io/rtlbd/routevpn-core:vX.Y.Z`
    (after `docker login ghcr.io` if the package is private) makes it on the
    host in RAM (`/dev/shm`). You copy the root key off and type `moved`.
    Only then is the PKI installed and the root key erased; if the script
    stops before that, nothing is installed.
- **CI key**:
  - Recommended: make it on your machine
    (`ssh-keygen -t ed25519 -N '' -C routevpn-ci -f routevpn-deploy`) and
    pass the `.pub` file. The private key becomes the GitHub secret.
  - Or `--generate-ci-key`, which prints the private key once.
  - `--ci-from` limits the key to the runners' addresses.

The script ends with the values for GitHub, including the host key line for
`DEPLOY_KNOWN_HOSTS`. Compare it with the host's key from a trusted
connection.

### 2. GitHub

In the repository settings:

1. **Environment `production`**:
   - Deployment branches and tags: *Selected*, tag rule `v*`.
   - Required reviewers, if a person should approve each deploy (otherwise
     a tag deploys at once).
   - Secret `DEPLOY_SSH_KEY`: the private key.
   - Variables:
     - `DEPLOY_HOST`
     - `DEPLOY_PORT` (default 22)
     - `DEPLOY_USER` (default `deploy`)
     - `DEPLOY_KNOWN_HOSTS`: `host ssh-ed25519 AAAA…`, or `[host]:port …`
       when the port is not 22.
     - `PUBLIC_URL`: the external API, `https://api.rtlbd.com`
       (`API_HOST`).
     - `APP_URL`: the dashboard, `https://app.rtlbd.com` (`APP_HOST`).
     After a deploy the job checks `PUBLIC_URL/healthz`, that `APP_URL/`
     answers, and that `PUBLIC_URL` serves neither the dashboard nor the
     admin API (both `404`).
2. **Repository variable** `DEPLOY_ENABLED=true`. Until it is set, releases
   do not deploy.
3. Optionally `DEPLOY_RUNS_ON`: a dedicated runner for the deploy job (JSON
   array, like `RELEASE_RUNS_ON`). By default the job runs on a GitHub-hosted
   runner (`ubuntu-latest`), whose address changes from run to run: the
   server's SSH port must then accept it (see the firewall below). A
   dedicated self-hosted runner with a fixed address lets you keep SSH
   closed to everyone else; it must run no pull-request jobs.
4. A tag ruleset that lets only maintainers create `v*` tags. A tag is a
   deploy.

### 3. Network and Cloudflare

- Firewall:
  - 80 and 443 from Cloudflare's ranges;
  - SSH only from the CI runners and admin networks (GitHub-hosted runners
    have no fixed address: open SSH more widely, relying on the key's
    forced command, or set `DEPLOY_RUNS_ON`);
  - the gateway port only from the VPN nodes, in `DOCKER-USER`
    ([deployment.md](deployment.md#2-configure-and-restrict-the-port)).
- Cloudflare: see
  [certificate-management.md](../security/certificate-management.md#edge-tls-cloudflare).
  In short: proxied records for both names (`APP_HOST`, `API_HOST`), SSL
  mode Full (strict), Authenticated Origin Pulls on, and a DNS-only record
  for the gateway.

### 4. First release

Push a `vX.Y.Z` tag on `main`. After the first deploy, create the first
administrator ([installation.md](installation.md#first-administrator)),
with the release's Compose command below. Fetch an Agent release for new
nodes, as the deploy user:
`AGENT_RELEASE_DIR=/opt/routevpn/shared/agent-release scripts/fetch-agent-release.sh vX.Y.Z`.

## Operating the deployed stack

Use the same files the deploy used:

```bash
cd /opt/routevpn/current
export COMPOSE="docker compose --env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml -f deployments/compose.production.yaml"
$COMPOSE ps
$COMPOSE logs --tail 100 api
```

What is deployed: `ssh deploy@host status` (the CI key can run it), or
`/opt/routevpn/state/images.env`.

### `deploy.conf`

| Key | Default | Meaning |
|---|---|---|
| `KEEP_RELEASES` | 5 | release directories kept (at least 2: the current and the previous) |
| `COMPOSE_PROFILES` | `observability` | profiles started with the stack (bundled Prometheus and Grafana) |
| `BACKUP_DIR` | `/var/backups/routevpn` | where the pre-deploy backup goes |
| `BACKUP_AGE_RECIPIENT` | empty | encrypt that backup with age ([backup-restore.md](backup-restore.md)) |
| `WAIT_TIMEOUT` | 300 | seconds to wait for the services to become healthy |
| `IMAGE_REPO` | `ghcr.io/rtlbd/routevpn-core` | the only repository the command deploys from (`-web` for the edge) |
| `CLOUDFLARE_IPS_V4_URL`, `CLOUDFLARE_IPS_V6_URL` | Cloudflare's lists | other sources for the ranges |

The file is read line by line as `KEY=value`; nothing in it is executed, and
an unknown key stops the deploy.

## When a deploy fails

The job's log shows the host's output. Each run adds a line to
`/opt/routevpn/state/deploys.log`.

| Where | What happened | What to do |
|---|---|---|
| request, bundle, pull | nothing changed | fix the cause, re-run the job |
| backup | nothing changed | check disk space and that PostgreSQL runs; re-run |
| `migrate up` | the services were not changed; migrations before the failing one stay applied | read the migrate output (`$COMPOSE run --rm migrate /app/migrate status`); fix forward with a new release |
| rollout or image check | the previous release's images were started again (`rolled-back`) | read `docker compose logs` of the failed services in `releases/<tag>-<time>`; fix forward |
| `rollback-failed` | neither release is healthy | act now: `$COMPOSE ps`, logs; restore if a migration is the cause ([backup-restore.md](backup-restore.md)) |
| first deploy | nothing to roll back to | fix the configuration (often `.env`, certificates or the PKI) and re-run |

Re-running a release's deploy job (GitHub: *Re-run jobs*, within 30 days of
the run) deploys the same digests again. To roll back to an older release on purpose, re-run that
release's deploy job: it is a deploy like any other (with a backup first),
and works because migrations are expand/contract.

## Security notes

- The CI key runs only the deploy command, but the deploy user is in the
  `docker` group (root-equivalent), and whoever can push a `v*` tag to
  `main` can deploy. Protect tags and the workflow, and keep `from=` on the
  key ([threat-model.md](../security/threat-model.md), T51).
- The pull token is the job's `GITHUB_TOKEN` (`packages: read`). It expires
  with the job, is used only in a temporary Docker configuration on the host,
  and is never printed or stored (tested).
- The bundle is checked before it is unpacked (size, SHA-256, paths, no
  links). It comes from the same CI run as the images.
- Update the deploy command by running `bootstrap-server.sh` again from a
  newer checkout; the deploy user cannot change it.
