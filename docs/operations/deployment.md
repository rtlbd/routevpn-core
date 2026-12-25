# Deployment

**Status:** single-host production *topology* is defined and validated
(`docker compose config`). It has not been run in production. See
[known-limitations.md](../roadmap/known-limitations.md).

## Artefacts

- One OCI image containing `/app/api`, `/app/worker`, `/app/nodegw`,
  `/app/migrate` and `/app/admin`, built by `make docker-build` or CI. Version metadata is stamped with `-ldflags`
  (`/app/api version`).
- A second image for the edge: `imzami/nginx:latest` with the web
  dashboard built in (`web/Dockerfile`, ADR-0029). Its configuration stays
  in `configs/nginx/` and is mounted.
- Publish images to a registry and deploy **by digest**
  (`ROUTEVPN_IMAGE=registry.example.com/routevpn-core@sha256:…`,
  `ROUTEVPN_WEB_IMAGE=registry.example.com/routevpn-core-web@sha256:…`).
  Never build on production hosts.
- **Releases (Phase 7).** Pushing a `vX.Y.Z` tag on `main` runs
  `.github/workflows/release.yml`
  ([ADR-0024](../architecture/architecture-decisions/0024-release-supply-chain.md)).
  - It builds the Core image (non-root and version checks) and the edge
    image (`web/`; checks that it carries the dashboard and the tag), runs
    the Trivy gate on both, generates an SPDX SBOM for each, and only then
    pushes both: `ghcr.io/<owner>/<repo>:<tag>` and
    `ghcr.io/<owner>/<repo>-web:<tag>` (here `ghcr.io/rtlbd/routevpn-core`
    and `ghcr.io/rtlbd/routevpn-core-web`). A failed scan of either image
    publishes neither.
  - **Attestations** (signed build provenance and the SBOM) run only when
    the repository variable `ATTESTATIONS` is `true`. GitHub offers
    artifact attestations for private repositories only on some plans;
    elsewhere the API refuses with "Feature not available", which is what
    failed the `v0.0.2` release after its push. Set `ATTESTATIONS=true`
    once the plan allows them (or the repository is public). Until then the
    SBOM is an artifact of the release run.
  - The run's summary shows both digests to deploy. With `DEPLOY_ENABLED`
    set, the deploy job then deploys them ([ci-deploy.md](ci-deploy.md)).
  - Before deploying, with attestations on, verify the image:
    `gh attestation verify oci://ghcr.io/<owner>/<repo>@sha256:… --repo <owner>/<repo>`,
    and the same for `ghcr.io/<owner>/<repo>-web@sha256:…`.
    Without them, deploy only the digests from the release run's summary.
  - **Runner.** It runs on the repository variable `RELEASE_RUNS_ON`, then
    `RUNS_ON`, and by default on `["ubuntu-latest"]`: a fresh GitHub-hosted
    VM per release (ADR-0024, second amendment). For a private repository
    these are billed minutes. Do not point either variable at a self-hosted
    pool that also runs pull-request jobs: its Docker daemons and tool cache
    outlive a job, so a pull request could leave a poisoned base image or
    tool for the next release.
  - Protect `v*` tags with a repository ruleset.

## Preparing a release

Two workflows prepare the tag that runs `release.yml`
([ADR-0024, amendment of 2026-12-17](../architecture/architecture-decisions/0024-release-supply-chain.md#amendment-2026-12-17-prepared-releases)):

1. **Actions → prepare-release → Run workflow** on `main`. Choose `patch`,
   `minor` or `major` (above the newest `vX.Y.Z` tag), or type an exact
   `X.Y.Z`. With `dry_run` the run summary shows only the version and the
   notes. Otherwise the workflow opens the pull request `release/vX.Y.Z`:
   - the version in `web/package.json` and `web/package-lock.json`;
   - the release notes at the top of [CHANGELOG.md](../../CHANGELOG.md),
     also in the pull request's description.

   Before this step, now and then (every few months is enough), refresh
   the built-in country list
   ([ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)):
   set the version and hash at the top of `scripts/ip-countries.sh`, run
   `make ip-countries` and merge the result.

   Running it again for the same version rebuilds that branch from the
   current `main` and updates the pull request.
2. **Review and merge** the pull request once its checks pass. Edit the
   notes in `CHANGELOG.md` in the pull request if they need it.
3. **release-draft** runs on the merge. It makes the draft release
   `vX.Y.Z` on the merge commit, with the version's `CHANGELOG.md` section
   as merged, plus any pull request merged into `main` after the release
   pull request was prepared (under "Also in this release").
4. **Releases → the draft → Publish.** Publishing creates the tag on the
   merge commit, and the tag runs `release.yml` as before: images, scan,
   push and, with `DEPLOY_ENABLED`, the deploy.

The notes come from `scripts/release.sh notes`, which uses only `git` and
can be run locally (`scripts/release.sh notes v1.2.3`). They list:

- every pull request merged into `main` since the previous tag, grouped by
  its title (`feat:`, `fix:`, `docs:`, `chore(deps):` ...) or branch
  (`feat/`, `fix/`, `security/`, `dependabot/` ...);
- what to check before upgrading: new migrations (and a warning if a shipped
  one changed), API operations added or removed (from the OpenAPI
  document), changes to `api/proto`, the minimum Agent version
  (`NODEGW_MIN_AGENT_VERSION`), settings added to or removed from
  `.env.example`;
- details: new or changed ADRs, images in the compose files, the Go
  toolchain and Dockerfile arguments, direct Go modules and dashboard
  packages that changed.

`make test-release` tests the script on a made-up repository.

**No token or secret.** Both workflows use only `GITHUB_TOKEN`. A push or
a pull request made with it starts no other workflow, so the release pull
request's checks would never report; a `workflow_dispatch` made with it is
GitHub's documented exception. So prepare-release (`actions: write`) starts
every workflow that runs on pull requests and can be started by hand
(`scripts/release.sh pr-workflows`) on the release branch. Their check runs
land on the branch's head commit under the same names, which is what
branch protection's required checks look at; in the pull request they
appear as runs of the commit rather than of the pull request. If one cannot
be started the run fails and names it; start it by hand (Actions → the
workflow → Run workflow, on the release branch).

The one setting: Settings → Actions → General → **"Allow GitHub Actions to
create and approve pull requests"**, for this repository or its
organization. Without it prepare-release pushes the branch, fails, and
gives the link to open the pull request by hand (then start the checks by
hand too).

release-draft needs `contents: write`, for the draft.
The tag still comes from a person, when they publish the draft; a draft is
never published by a workflow.

## CI vs. deployment

The workflows in `.github/workflows/` (one file per check) run checks, and
`dast.yml` runs a daily OWASP ZAP baseline. `release.yml` builds, scans,
pushes and attests the images, and then its **deploy job** deploys them to
the production host over SSH when the repository variable `DEPLOY_ENABLED`
is `true` ([ci-deploy.md](ci-deploy.md),
[ADR-0037](../architecture/architecture-decisions/0037-ci-deploy-over-ssh.md)):

- it runs in the GitHub Environment `production` (tags `v*`, optional
  required reviewers), whose secret is the SSH key; the host's own secrets
  never pass through CI;
- it deploys the digests the release job scanned and pushed;
- on the host, `migrate up` runs as its own step after a backup, then api,
  worker, nodegw and the edge roll out; a failed rollout starts the previous
  release again;
- it then checks `/healthz` through Cloudflare.

`scripts/bootstrap-server.sh` prepares the host once (steps 1 to 3 below,
except the firewall and Cloudflare). The manual procedure below is what the
deploy automates; it stays valid for hosts without CI access.

## Single-host production procedure

1. Prepare the host: Docker plus the Compose plugin, a firewall allowing only
   80 and 443 (from Cloudflare's ranges: Nginx refuses everyone else anyway,
   ADR-0036), SSH from admin networks, and the node gateway port from the
   VPN nodes only (see [Node gateway](#node-gateway)), NTP. The production
   overlay sets no CPU or memory limits on the containers, so the stack runs
   on a small host (1 CPU, 1 GB RAM); Valkey still caps its own memory
   (`VALKEY_MAXMEMORY`, default 256 MB). Watch the host's memory: without
   limits, one service that grows can starve the others.
2. Create `/etc/routevpn/` (`scripts/bootstrap-server.sh` does this step
   and the certificate and PKI parts of step 3, [ci-deploy.md](ci-deploy.md))
   with `.env` (production values, `APP_ENV` is set
   by the override), `PUBLIC_BIND=0.0.0.0`,
   `ROUTEVPN_IMAGE=<digest>`, `ROUTEVPN_WEB_IMAGE=<edge image digest>`, and `DATABASE_ALLOW_INSECURE=true` (only
   because PostgreSQL is co-located on the internal Docker network).
   Set `POSTGRES_APP_PASSWORD` (`openssl rand -hex 24`): the services
   connect as the least-privileged `POSTGRES_APP_USER`, which `migrate up`
   provisions ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)).
   With a remote PostgreSQL, use `DATABASE_SSLMODE=verify-full` and mount the
   CA (`sslrootcert=`).
   Identity settings: `SECRETS_DIR=/etc/routevpn/secrets` holding
   `jwt_private_key.pem` and `totp_encryption_key` (created as described in
   [secrets-management.md](../security/secrets-management.md)), and for the
   worker `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`,
   `SMTP_FROM`, `SMTP_TLS_MODE` (`starttls` or `tls`; `none` is refused) and
   `AUTH_EMAIL_LINK_BASE_URL` (https URL of the client app). The production
   override refuses to start without them, and it disables Mailpit.
   It also refuses a `.env` without an `ALERT_EMAIL_TO` line: who receives
   the alerts by e-mail, or empty for no e-mail. When `SMTP_USERNAME` is
   set, Alertmanager needs its own copy of the password in
   `${SECRETS_DIR}/alertmanager/smtp_password`
   ([monitoring.md](monitoring.md#configuring-the-receiver)). Add the line
   to `.env` **before** a release with Alertmanager is checked out on the
   host: without it every Compose command with the production file fails,
   also without the `observability` profile, and so do the backup, PITR,
   off-site, restore and failover scripts that run from that checkout
   ([Upgrading to alert delivery](#upgrading-to-alert-delivery)).
3. The site and the API are served only through Cloudflare
   ([ADR-0036](../architecture/architecture-decisions/0036-cloudflare-edge.md),
   [certificate-management.md](../security/certificate-management.md#edge-tls-cloudflare)):
   - the Cloudflare Origin Certificate is committed in `certs/fullchain.pem`;
     put its key in the checkout's `certs/privkey.pem` (mode `0640`, group
     101; it replaces the placeholder, never commit it), or both files in
     `TLS_CERT_DIR`; `certs/origin-pull-ca.pem` is already there;
   - write Cloudflare's ranges: `scripts/cloudflare-ips.sh` (without it
     Nginx refuses every connection);
   - set `APP_HOST` (the dashboard and its whole API, admin included) and
     `API_HOST` (the external API; `PUBLIC_URL=https://API_HOST`) in
     `.env` (ADR-0036); the production Compose file refuses to start
     without them;
   - in Cloudflare: proxied records for both names, SSL mode
     Full (strict), Authenticated Origin Pulls on, and the other settings in
     the table there;
   - a **DNS-only** record for the node gateway, set as
     `NODE_SETUP_GATEWAY` in `.env`.

   Create the node PKI under `${SECRETS_DIR}/pki` and restrict the gateway
   port ([Node gateway](#node-gateway)).
4. Deploy (with CI: push the tag, [ci-deploy.md](ci-deploy.md)). From the
   checkout, `make up` does it ([Make targets](#make-targets)):

```bash
make up                                        # login, pull, Agent release, migrate up, up --wait, ps
sudo make backup-setup                         # once: installs age, asks for its public key; scheduled backups and the dashboard's backup runner
make e2e E2E_BASE_URL=https://api.example.com
```

   The same steps without make, for reference:

```bash
export COMPOSE="docker compose --env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml"
export COMPOSE_PROFILES=observability
$COMPOSE pull
$COMPOSE run --rm migrate /app/migrate up      # explicit, before rollout
$COMPOSE up -d --no-build --wait
$COMPOSE ps
```

   Prometheus and Alertmanager start only with the `observability`
   profile (`make up` sets it; set `PROD_PROFILES=` to leave them out). Without it
   nothing evaluates the alert rules, nobody is told about a failure
   ([monitoring.md](monitoring.md#alert-delivery)), and Admin → System has no
   Application section. Grafana is optional and has a profile of its own
   (ADR-0047): `COMPOSE_PROFILES=observability,grafana` in the env file
   (`/etc/routevpn/deploy.conf` on a host CI deploys to). Without it, `make up`
   and the CI deploy remove a Grafana container an earlier release started;
   its volume stays.

5. First deployment only: create the first superadmin and enrol 2FA
   ([installation.md](installation.md#first-administrator)):
   `make admin ops@example.com` (asks for the password), or without make
   `printf '%s' "$PW" | $COMPOSE run --rm -T admin create-superadmin --email ops@example.com`.

Note: in production `make e2e` runs only the probes that need no Mailpit
(the identity flows skip themselves without `E2E_MAILPIT_URL`). The node
enrolment test needs `E2E_ADMIN_EMAIL`/`E2E_ADMIN_PASSWORD` and creates a
node; do not run it against production.

## Make targets

`make up`, `make down`, `make ps` and `make logs` run the **production**
stack: `compose.yaml` with `deployments/compose.production.yaml`, the host's
settings and the `observability` profile. The development stack has its own
targets (`make dev-up`, `make dev-down`, `make dev-logs`;
[development-setup.md](../development/development-setup.md)).

| Target | What it runs |
|---|---|
| `make up` | `docker login ghcr.io` when `GHCR_TOKEN` is set ([below](#registry-login)), `pull` (policy `PROD_PULL`), a check that every image is now on the host, the Agent release from `AGENT_RELEASE_IMAGE` when set ([below](#agent-release)), `run --rm --pull never migrate /app/migrate up`, `up -d --no-build --pull never --wait`, `ps` |
| `make agent-release` | the login and the Agent release only; starts nothing |
| `sudo make backup-setup` (`BACKUP_AGE_RECIPIENT=age1...`) | installs `age` when it is missing, asks at a terminal for its public key when none is given or set (and puts it into an existing `backup.env` that names none), installs and starts the backup timers and the dashboard's backup runner for this stack, then waits for the runner's first report ([backup-restore.md](backup-restore.md#one-command-setup)); `make up` says when the runner is not running |
| `make down` | `down` (volumes are kept) |
| `make ps` | `ps` |
| `make logs` | `logs -f api worker` |
| `make admin you@example.com` (or `EMAIL=`) | asks for the password twice, without echo (12 characters or more; needs a terminal), then `run --rm -T --pull never admin create-superadmin --email …` with the password on stdin only |

| Setting | Default | Meaning |
|---|---|---|
| `PROD_ENV_FILE` | `/etc/routevpn/.env`, else `.env` in the checkout make runs in | The host's settings |
| `PROD_PROFILES` | `COMPOSE_PROFILES` from `PROD_ENV_FILE`, else `observability` | Compose profiles (`PROD_PROFILES=`: none) |
| `PROD_IMAGES_FILE` | `/opt/routevpn/state/images.env` | Images recorded by the last CI deploy, read when the file exists |
| `PROD_PULL` | `missing` on a host that CI deploys to (its images are there, by digest; the pull token was the deploy's), else `always` | Pull policy |
| `PROD_RELEASE_LINK` | `/opt/routevpn/current` | The release a CI-deployed host runs; when it exists, its files are used wherever make runs |

Read from `PROD_ENV_FILE` (`.env.example`, "Production only"):

| Setting | Meaning |
|---|---|
| `GHCR_USER`, `GHCR_TOKEN` | The registry login for the private images: the GitHub account and a **classic** token with only `read:packages` (a fine-grained token cannot read ghcr.io packages). `GHCR_TOKEN_FILE` may name a file holding the token instead. |
| `AGENT_RELEASE_IMAGE` | The Agent's release-files image, e.g. `ghcr.io/rtlbd/routevpn-agent-release:v0.1.2` (or by digest) |

Which files are used: on a host that CI deploys to (ADR-0037,
`PROD_RELEASE_LINK` exists) those of the running release, wherever make runs,
so a checkout of another version cannot start different files; elsewhere
those of the checkout make runs in. The deploy bundle holds no Makefile, so
run it from a checkout of the same release. The target prints which
directory it uses.

Each target first checks, and stops without changing anything when one
check fails:

- `PROD_ENV_FILE` exists: `/etc/routevpn/.env`, or the checkout's `.env`
  when that is absent. Without either, `make up` stops with a hint to
  `make dev-up`; it never creates development secrets. The target prints
  which file it uses.
- The production configuration renders (`config --quiet`): a missing
  `APP_HOST`, `API_HOST` or `ALERT_EMAIL_TO` line stops it here. A
  development `.env` (from `.env.example` or `gen-dev-env.sh`) has no
  `APP_HOST` and stops here too.
- No service would run a development image (`routevpn-core:dev`,
  `routevpn-web:dev`): set `ROUTEVPN_IMAGE` and `ROUTEVPN_WEB_IMAGE` to
  released images (`ghcr.io/<owner>/routevpn-core:<tag>` and
  `ghcr.io/<owner>/routevpn-core-web:<tag>`, or by digest; `docker login
  ghcr.io` first, they are private). On a host that CI deploys to they come
  from `PROD_IMAGES_FILE`.

`make up` never builds an image on the host. Compose only warns when it
cannot pull an image that has a build section (the Core and the edge, for
example without `docker login ghcr.io`) and would then build it from the
checkout; `make up` stops instead and names the images it could not pull.

### Registry login

The images are private. When `PROD_ENV_FILE` sets `GHCR_TOKEN` (and
`GHCR_USER`), `make up` and `make agent-release` run `docker login ghcr.io`
first, every time, so a renewed token takes effect without another step.
The token reaches `docker login` on stdin only: it is in no argument, in
none of make's output and not in `make -n`. No container gets it (the
compose files do not use it, and Compose passes no variable a service does
not name). `docker login` stores it in the host's Docker configuration
(`~/.docker/config.json` of the user running make), as a manual login does.
Without `GHCR_TOKEN`, the host's own `docker login` is used. `GHCR_TOKEN`
set without `GHCR_USER`, or a login that fails, stops `make up` before it
pulls.

Create the token in GitHub → Settings → Developer settings → Personal
access tokens → Tokens (classic), with only `read:packages` and an expiry.
It reads every package the account can read and nothing else. Keep the env
file `0600`, owned by root.

### Agent release

One-command node setup serves an Agent release from `AGENT_RELEASE_DIR`
([node-setup.md](node-setup.md)). With `AGENT_RELEASE_IMAGE` set, `make up`
copies it, before the migration, from that image (every Agent release
publishes `ghcr.io/rtlbd/routevpn-agent-release:vX.Y.Z`) with
`scripts/agent-release-from-image.sh`:

- pulled with the same login (policy `PROD_PULL`);
- every file checked against the image's `SHA256SUMS`; a mismatch stops
  `make up` before anything changes or starts;
- updated in place, file by file, only where a file changed: the API's
  read-only bind mount keeps seeing the folder, so a running API serves the
  new release at once. Nodes set up afterwards get it; running nodes keep
  theirs;
- the six AmneziaWG files that fleet setups need (`amneziawg-go-linux-amd64`,
  `amneziawg-go-linux-arm64`, `routevpn-awg@.service`,
  `routevpn-netbase.service`, `routevpn-awg-helper.sh`,
  `routevpn-awg.tmpfiles.conf`) are checked and copied too when the image's
  `SHA256SUMS` lists them (all six, or it stops), before `SHA256SUMS` and
  `VERSION`; when it lists none, the ones an earlier release left are
  removed first. Fleet setups need Agent v0.3.1 or later
  ([node-setup.md](node-setup.md#fleet-nodes-amneziawg));
  `scripts/fetch-agent-release.sh` does the same and also verifies the
  `amneziawg-go` binaries' build attestations.

A relative `AGENT_RELEASE_DIR` is relative to the directory make uses (the
checkout, or `PROD_RELEASE_LINK`). Without `AGENT_RELEASE_IMAGE`, `make up`
says so and leaves the folder alone (fill it with
`scripts/fetch-agent-release.sh`). To upgrade the Agent for new nodes only:
change the tag and run `make agent-release`.

On a host that CI deploys to, prefer the deploy itself (it records the
images and rolls back on failure); `make up` there restarts the recorded
images and does neither.

## Node gateway

To add nodes once the gateway is up, see [node-setup.md](node-setup.md)
(one command per node, ADR-0030): set `PUBLIC_URL` and `AGENT_RELEASE_IMAGE`
([Agent release](#agent-release)), or fetch an Agent release with
`scripts/fetch-agent-release.sh`.

The `nodegw` service terminates mutual TLS itself. It is **not** behind
Nginx: the production override publishes its gRPC port directly
(`${NODEGW_BIND:-0.0.0.0}:${NODEGW_PORT:-9443}`), and the gateway reaches
PostgreSQL and Valkey over the internal `backend` network.

### 1. Create the PKI

Follow [pki.md](pki.md#production-setup). In short:

1. On an offline machine, create the root CA (`admin pki init-root`), the
   issuing CA (`admin pki issue-intermediate`) and the gateway's server
   certificate for the DNS name and/or address the Agents dial
   (`admin pki issue-server --dns … --ip … --days 397`; without `--days` it
   ends after 90 days, and nothing renews it by itself). **The root key
   (`root.key`) stays offline**: it is never copied to the Core host and
   never mounted into a container.
2. Copy `root.crt`, `issuing.crt`, `issuing.key`, `server.crt` and
   `server.key` to the host, into `${SECRETS_DIR}/pki/root/`,
   `${SECRETS_DIR}/pki/issuing/` and `${SECRETS_DIR}/pki/nodegw/` (the
   layout Compose expects, [configuration.md](configuration.md#compose-only-variables-env)).
3. Make the two key files readable by the container user only, as for the
   other secrets ([secrets-management.md](../security/secrets-management.md#using-docker-secrets-with-compose-production-pattern)):
   `chown 65532:65532` and mode `0400`.

`admin pki` needs no database or configuration; [pki.md](pki.md) lists the
ways to run it. The development PKI made by `scripts/gen-dev-env.sh` must
never be used in production.

### 2. Configure and restrict the port

In `/etc/routevpn/.env` set `NODEGW_PORT` (default `9443`), optionally
`NODEGW_BIND` (the override defaults to `0.0.0.0`; set the public address
if the host has several), `NODEGW_NODE_CERT_TTL` and
`NODEGW_MIN_AGENT_VERSION` ([configuration.md](configuration.md#node-gateway-cmdnodegw)).

Only the VPN nodes may reach the gRPC port. Restrict it to their addresses
with the host firewall. Ports published by Docker are forwarded before the
host's `INPUT` rules apply, so a plain `ufw`/`INPUT` rule does **not**
filter them; with Docker's iptables backend put the rules in the
`DOCKER-USER` chain, for example:

```bash
# Insert the DROP first: each -I goes to the top, so the node rules end up above it.
iptables -I DOCKER-USER -p tcp -m conntrack --ctorigdstport 9443 --ctdir ORIGINAL -j DROP
iptables -I DOCKER-USER -p tcp -m conntrack --ctorigdstport 9443 --ctdir ORIGINAL -s 198.51.100.10 -j RETURN
iptables -I DOCKER-USER -p tcp -m conntrack --ctorigdstport 9443 --ctdir ORIGINAL -s 198.51.100.11 -j RETURN
```

Persist the rules, add the equivalent `ip6tables` rules if the host has
IPv6, and update them whenever a node is added or removed. Then check from a
node:

```bash
openssl s_client -connect nodegw.example.com:9443 -tls1_3 -alpn h2 -CAfile root.crt -brief </dev/null
```

and from any other address that the connection is refused or times out.

The enrolment rate limit (10 per minute) is keyed on the source address the
gateway sees. Connections that Docker relays through its userland proxy
(for example IPv6 clients reaching an IPv4-only container network) appear
to come from the Docker bridge and share one limit.

### 3. Deploy and verify

`nodegw` is part of the normal `$COMPOSE up -d --no-build --wait`. It starts
after `migrate` and once Valkey is healthy, and refuses to start if the PKI
does not check out ([configuration.md](configuration.md#startup-checks)).
Verify with `$COMPOSE ps nodegw`, the log line
`routevpn node gateway started` (with `issuing_ca` and
`issuing_ca_not_after`) and the `routevpn-nodegw` Prometheus target.

### Rotating the gateway TLS certificate

Nothing renews the gateway certificate by itself. When to do it, and what
happens when nobody does:
[pki.md](pki.md#renewing-the-gateway-certificate). On a host that
`scripts/bootstrap-server.sh` prepared, one command does the steps below:
`sudo /opt/routevpn/current/scripts/bootstrap-server.sh --renew-gateway-cert`.

The server certificate is reloaded without a restart, but only if the files
are overwritten **in place**. Compose file secrets are single-file bind
mounts: a file renamed over the old one (`mv`, `install`, an editor's "safe
save") is not seen by the running container.

```bash
NEW=$(mktemp -d)
# the same --dns/--ip values as the current certificate:
admin pki issue-server --ca-dir ${SECRETS_DIR}/pki/issuing --out "$NEW" --dns nodegw.example.com --days 397
cat "$NEW/server.key" > ${SECRETS_DIR}/pki/nodegw/server.key   # keeps inode, owner and mode
cat "$NEW/server.crt" > ${SECRETS_DIR}/pki/nodegw/server.crt
rm -rf "$NEW"
```

The files are checked on new TLS handshakes, at most every 30 s, so as long
as Agents connect (every connection is recycled after at most 1 h) the
gateway picks the pair up within about 30 s and logs
`gateway TLS certificate loaded` with the new `not_after`, and
`routevpn_nodegw_certificate_expiry_timestamp_seconds{certificate="server"}`
changes. A `gateway TLS certificate reload failed; keeping the previous one`
between the two writes is harmless; the pair is read again at the next
check. Alternatively replace the files any way you like and run
`$COMPOSE restart nodegw`, which mounts the paths again.

The trust bundle and the issuing CA (certificate and key) are read only at
startup: after replacing them, restart `nodegw`. Rotating the issuing CA or
the root is described in [pki.md](pki.md).

## Upgrades

### Upgrading to the Cloudflare edge (ADR-0036)

From this release the production edge accepts only Cloudflare. Before
rolling it out: do step 3 of the procedure above (Origin Certificate in
`certs/`, `scripts/cloudflare-ips.sh`, the Cloudflare settings, a DNS-only
`NODE_SETUP_GATEWAY`). `TLS_CERT_DIR` is optional now (default `certs/`);
an existing value keeps working if that directory also holds
`origin-pull-ca.pem`. Two faults of earlier production files are fixed with
it: their `../configs/...` mounts pointed outside the checkout, and the
Nginx healthcheck could never pass. Agents are not affected: they dial the
gateway, not the site.

1. Check the release notes for migrations. They must follow expand/contract
   ([migration-policy.md](../database/migration-policy.md)).
2. Take a backup ([backup-restore.md](backup-restore.md)).
3. Run `migrate up` with the new image. Old API, worker and nodegw
   instances keep working, because readiness accepts a newer schema.
4. Roll out api, worker and nodegw (`up -d`). Shutdown is graceful:
   readiness reports `draining` for `HTTP_DRAIN_DELAY` (`NODEGW_DRAIN_DELAY`
   for the gateway), in-flight requests finish within
   `HTTP_SHUTDOWN_TIMEOUT` (`NODEGW_SHUTDOWN_TIMEOUT` for gRPC calls), and
   in-flight jobs finish within `WORKER_SHUTDOWN_TIMEOUT`. Anything still
   running is requeued (`interrupted`). Open Agent connections are closed,
   and a single gateway is unreachable while it restarts: if Agents cannot send a
   heartbeat for 45 s, the worker marks their nodes unhealthy, and each needs
   3 good heartbeats to recover, so keep gateway restarts short.
5. Smoke test, then watch error-rate and queue alerts.

### Upgrading to Phase 7

- **Add the application role's password.** Add `POSTGRES_APP_PASSWORD`
  (and optionally `POSTGRES_APP_USER`) to `.env` before pulling the new
  image. Compose refuses to start without it.
  - The next `migrate up` (00020) creates the `routevpn_app` group role and
    the login role, and moves the services onto it.
  - The owner (`POSTGRES_USER`) needs CREATEROLE. The compose PostgreSQL's
    owner is a superuser, so this already holds there.
- **Production TLS rule.** A production `DATABASE_URL` without
  `sslmode=verify-full` or `verify-ca` is now refused, unless
  `DATABASE_ALLOW_INSECURE=true`, which the co-located compose database
  already needs.
- **Valkey ACL.** Valkey reads its password into an ACL file at start. It
  is no longer on the command line, so nothing in `.env` changes.
- **Retention.** The worker starts pruning old detail rows hourly; see the
  `RETENTION_*_DAYS` settings. Check that the defaults match your legal
  retention requirements **before** upgrading.
- **API change: enabling 2FA needs the password.** `POST
  /api/v1/profile/2fa/enable` now requires `password` as well as `code`.
  Update clients before upgrading. Enrolment also needs a verified e-mail
  address.
- **Staff roles need 2FA.** Assigning a role that carries permissions to an
  account without 2FA is refused (`409`). Staff already holding roles keep
  them; check that every one of them has 2FA enabled:
  ```sql
  SELECT u.email FROM users u JOIN user_roles ur ON ur.user_id = u.id
  JOIN role_permissions rp ON rp.role_id = ur.role_id
  WHERE NOT EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled_at IS NOT NULL)
  GROUP BY u.email;
  ```

### Upgrading to Phase 8

- **Migrations 00022 and 00023** (backup catalogue; engines, IPv6 and
  tiers) are additive. Existing nodes keep one engine, `default`, IPv4 only,
  and get the tier `standard`. Plans with any other tier find **no node**
  until nodes list that tier: check before upgrading.

  ```sql
  SELECT DISTINCT tier FROM plans WHERE tier <> 'standard';
  ```

  Then `PATCH /api/v1/admin/nodes/{id}` with `"tiers"`.
- **WAL archiving starts** on the compose PostgreSQL. It needs the new
  `pgarchive` volume and the `configs/postgres` mount, both in
  `compose.yaml`. Plan the archive's disk space, schedule the base backups,
  and copy `/archive` off the host
  ([backup-restore.md](backup-restore.md#point-in-time-recovery)). To keep
  it off, set `POSTGRES_ARCHIVE_MODE=off`. The PostgreSQL container
  restarts with the new settings.
- **Configuration files changed:**
  - `configs/nginx/nginx.conf`: Docker's resolver, and `resolve` on the API
    upstream;
  - `configs/nginx/proxy.conf`: retries on another replica;
  - `configs/prometheus/prometheus.yml`: DNS discovery, so the `instance`
    label becomes `<address>:9091`;
  - `configs/prometheus/alerts.yml`: the recovery alerts and
    `RouteVPNTargetsMissing`.

  If you run copies of these files, merge the changes.
- **API behaviour.** Requests that cannot reach the database now get `503
  service_unavailable` with `Retry-After`, not `500`.
- **Protocol** (additive, v1): Agents may report several engines
  (`engines.v1`) and an IPv6 subnet. Old Agents are unaffected.
- **The HA overlay is optional**
  ([high-availability.md](high-availability.md)). Before using it, run
  `scripts/gen-dev-env.sh`: it adds the replication and Sentinel secrets to
  an existing `.env`. Production `.env` files need them set by hand.

### Upgrading to a fixed edge subnet

`deployments/compose.production.yaml` now gives the `edge` network a fixed
subnet (`EDGE_SUBNET`, default `172.31.254.0/27`) and sets the API's
`HTTP_TRUSTED_PROXIES` to it. A production API also refuses trusted proxy
ranges wider than /24 (IPv4) or /64 (IPv6).
- Docker does not change the subnet of an existing network, so the edge
  network is recreated once: `docker compose ... down` (keeps the volumes),
  then `up -d`. Nginx and the API are down for that time.
- If `172.31.254.0/27` overlaps a network of the host, set `EDGE_SUBNET`
  in the production `.env` first.
- A value of `HTTP_TRUSTED_PROXIES` in the production `.env` is no longer
  used.

### Upgrading to alert delivery

This release adds Alertmanager to the `observability` profile
([monitoring.md](monitoring.md#alert-delivery)). In this order:

1. **Before the new release is checked out or deployed**, add
   `ALERT_EMAIL_TO='you@example.com'` (or `ALERT_EMAIL_TO=` for no e-mail)
   to the production `.env`, and, when `SMTP_USERNAME` is set, the relay's
   password to `${SECRETS_DIR}/alertmanager/smtp_password` (owner UID
   65534, mode `0400`;
   [monitoring.md](monitoring.md#configuring-the-receiver)). Without the
   line, Compose refuses every command with the production file, whatever
   the profile, including the `config --services` that
   `scripts/lib/postgres.sh` runs: on a host managed by hand, the scheduled
   backups, PITR and off-site copies fail from the new checkout until the
   line is there. A host that CI deploys to is refused by the deploy before
   anything changes, and the old release keeps running
   ([ci-deploy.md](ci-deploy.md)).
2. Optionally put a webhook in `${SECRETS_DIR}/alertmanager/webhook_url`
   and the outside check's address in `heartbeat_url`
   ([monitoring.md](monitoring.md#heartbeat)).
3. Then the usual steps: backup, `migrate up`, `up -d`, smoke test
   (steps 1 to 5 of
   [Upgrading to the Cloudflare edge](#upgrading-to-the-cloudflare-edge-adr-0036);
   the backup of step 2 already needs the line), and run the delivery
   test ([monitoring.md](monitoring.md#testing-the-delivery)).

Expect a short outage of the whole stack on this rollout: PostgreSQL,
Valkey, Nginx, Prometheus and Grafana now have a bounded container log
(Prometheus also a new network), so `up -d` recreates their containers
too, not only those whose image changed. Valkey's data is lost, as on any
restart. A rollback to an earlier release recreates them once more.

### Revision sync rollout

Revision sync (ADR-0048 Phase 2B, [vpn-provisioning.md](../modules/vpn-provisioning.md#revision-sync-adr-0048-phase-2b))
is off until `NODE_SYNC_ENABLED=true`
([configuration.md](configuration.md#node-gateway-cmdnodegw)). Turn it on in this
order:

1. **Upgrade every `nodegw` replica and every worker** to a release that
   supports it, with `NODE_SYNC_ENABLED` still `false`. The worker must
   know the change log's job fallback, and every gateway must be able to
   serve a sync node, before any node syncs: an older gateway would send
   a sync node mailbox commands its jobs no longer queue.
2. **Set `NODE_SYNC_ENABLED=true`** in `.env` and recreate the gateways
   (`up -d nodegw`; with the HA overlay all replicas take the same value).
   Nothing changes yet: Agents without `peersync.v1` stay on the mailbox.
3. **Roll out Agents with `peersync.v1`** (the `awg` backend only), a few
   nodes first. Each joins on its next stream with one full snapshot.
   Watch `routevpn_nodegw_sync_membership_total`,
   `routevpn_nodegw_sync_resume_total` and the revision sync alerts
   ([monitoring.md](monitoring.md#revision-sync)).

**Disabling is safe at any time:** set `NODE_SYNC_ENABLED=false` and
recreate the gateways. Every Agent reconnects, and each node that synced
leaves revision sync on its new stream and is reconciled in full by the
mailbox (one `Reconcile` per node). The Agents can stay on their release.
A Core rollback to a release without revision sync needs this first,
while the release that knows the switch is still running.

## Upgrading to VPN connection addresses

The first release with [ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)
keeps the address and country each VPN connection comes from.

1. Say so in the privacy policy (Dashboard → App info → Pages): the
   address and country of the VPN connection are kept until
   `RETENTION_DEVICE_CONNECTIONS_DAYS` (180) after the connection ends.
2. Deploy the Core, then the Agents. An older Agent keeps working; its
   sessions show no address. Nodes on 3x-ui never report one.

## Rollback

- Application: redeploy the previous image digests (Core and edge). This is safe because
  migrations are backward compatible. If revision sync was enabled, first
  disable it ([Revision sync rollout](#revision-sync-rollout)) and let the
  nodes reconnect. If `AUDIT_RECORD_LOCATION` was turned on, a release
  from before ADR-0049 reports the audit chain broken at the first
  version-2 record and stops verifying after it
  ([audit-logs.md](../modules/audit-logs.md)); turning the switch off
  again stops new version-2 records but cannot change the ones written,
  so roll back only to a release that knows `hash_version`, or accept the
  alert until you roll forward.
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
docker compose stop api worker nodegw nginx
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom' > pre-upgrade.dump
git pull                                 # now the newer-PostgreSQL compose.yaml
docker compose down                      # keeps volumes
docker volume rm routevpn_pgdata         # only after verifying pre-upgrade.dump (pg_restore --list)
docker compose up -d postgres --wait     # fresh volume on the new major
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner --exit-on-error' < pre-upgrade.dump
docker compose up -d --wait              # migrate, api, worker, nodegw, nginx
```

Development environments can simply run `docker compose down -v` and start
again. For large production databases use `pg_upgrade --link` instead.
Always take and test a backup first ([backup-restore.md](backup-restore.md)).
