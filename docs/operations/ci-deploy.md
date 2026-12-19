# Deploying from CI over SSH

A `vX.Y.Z` tag on `main` builds and pushes the images (`release.yml`) and
then deploys them to the production host over SSH
([ADR-0037](../architecture/architecture-decisions/0037-ci-deploy-over-ssh.md)).
Only the Core is deployed; nodes are upgraded separately.

**Status:** covered by a Docker test that CI runs (`make test-deploy`). Not
yet run from GitHub against a real host. The backup timers have not run
under a real systemd: the test checks the installed units and runs their
commands. A restore has not been drilled on this layout
([disaster-recovery.md](disaster-recovery.md)).

## How it works

```
release job ──► GHCR (both images, by digest)
deploy job  ──ssh (pinned host key, forced command)──► /usr/local/bin/routevpn-deploy
               stdin: tag, image digests, pull token, bundle
host: lock → gateway certificate not expired, Alertmanager can start
      → unpack releases/<tag>-<time> → Cloudflare ranges → pull by digest
      → backup → migrate up → up --wait
      → check images → current, prune
      (failure after the migration: the previous release is started again)
deploy job  ──► https://<site>/healthz through Cloudflare
```

On the host:

| Path | What |
|---|---|
| `/etc/routevpn/` | root:root, 0755. **Never change its mode:** the deploy user reads `.env` and `deploy.conf` there, and the deploy stops with "the host is not prepared" when it cannot. What is secret is protected file by file |
| `/etc/routevpn/.env` | production settings (root:deploy, 0640) |
| `/etc/routevpn/deploy.conf` | settings of the deploy command |
| `/etc/routevpn/backup.env` | settings of the scheduled backups and of the backup and restore scripts (0644, no secrets) |
| `/etc/routevpn/offsite.env` | where the off-host copies go, with the bucket's credentials (root, 0600). You write it: see [Backups](#backups) |
| `/etc/routevpn/secrets/` | `jwt_private_key.pem`, `totp_encryption_key`, `pki/` (keys: UID 65532, 0400), `alertmanager/` (what the alert delivery needs: UID 65534, 0400, [monitoring.md](monitoring.md#configuring-the-receiver)) |
| `/etc/routevpn/certs/` | `fullchain.pem`, `privkey.pem` (0640, GID 101, which may have another name on the host, such as `_ssh` on Ubuntu; add no one to it), `origin-pull-ca.pem` (copied from each release: change it in the repository, never only here) |
| `/opt/routevpn/releases/<tag>-<time>/` | the Compose files, configuration and scripts of each release |
| `/opt/routevpn/current` | link to the running release |
| `/opt/routevpn/state/images.env` | the running image digests, tag and release |
| `/opt/routevpn/state/deploys.log` | one line per deploy: time, tag, result, images |
| `/opt/routevpn/shared/agent-release/` | the Agent release served to new nodes |
| `/var/backups/routevpn/` | the daily dump and the dump taken before each deploy (deploy:deploy, 0700) |
| `/etc/systemd/system/routevpn-*.service`, `.timer` | the backup jobs, each with a drop-in (`10-routevpn-release.conf`) that runs it in `/opt/routevpn/current` |

## One-time setup

### 1. Prepare the host

Docker with the Compose plugin, systemd, `curl`, `openssl`, `age`
(`apt-get install age`; it encrypts the backups and the copy of the secrets)
and an SSH server. Clone the repository on the host (`main`, at the commit
you are about to tag), then:

```bash
sudo scripts/bootstrap-server.sh \
  --app-domain app.rtlbd.com --api-domain api.rtlbd.com \
  --gateway nodegw.rtlbd.com \
  --smtp-host smtp.example.com --smtp-user routevpn \
  --smtp-from 'RouteVPN <no-reply@example.com>' \
  --alert-email ops@example.com \
  --backup-recipient age1... \
  --origin-key origin.key \
  --pki-dir ./offline-pki \
  --ci-pubkey routevpn-deploy.pub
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
  TOTP key). They exist only on this host and no database backup holds
  them. Make [the copy of the secrets](#the-copy-of-the-secrets) before the
  service has customers.
- **Backups**: `--backup-recipient` is an age public key. Make the key pair
  on another machine (`age-keygen -o routevpn-backup.key`) and keep the
  file offline, in two places: it is the only thing that opens the backups.
  The script installs the backup jobs and turns their timers on when it
  installs them; what is left to you is in [Backups](#backups). Without
  `--backup-recipient`, `sudo make backup-setup` (it acts on the running
  release) later asks for the public key, puts it into `backup.env` and
  restarts the runner ([backup-restore.md](backup-restore.md#one-command-setup)).
- **Alerts**: `--alert-email` is who receives the alerts by e-mail, through
  the same SMTP relay (`ALERT_EMAIL_TO`,
  [monitoring.md](monitoring.md#alert-delivery)). Without it no alert is
  mailed. The alerts are how you learn that a backup stopped or that the
  gateway certificate is about to end. When the relay has a user, the
  script gives Alertmanager its own copy of the password
  (`secrets/alertmanager/smtp_password`); Alertmanager does not start
  without it.
- **Saved configurations**: the script sets `VPN_PEER_IDLE_TTL=720h`, so a
  configuration a customer saved keeps working for 30 days without use
  ([configuration.md](configuration.md), ADR-0028). An unused peer keeps
  its address that long: lower the value if the address pools are small.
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
    Issue the gateway certificate with `--days 397` there: nothing renews
    it by itself.
  - Alternatively `--generate-pki --image ghcr.io/rtlbd/routevpn-core:vX.Y.Z`
    (after `docker login ghcr.io` if the package is private) makes it on the
    host in RAM (`/dev/shm`), with a gateway certificate for 397 days. You
    copy the root key off and type `moved`. Only then is the PKI installed
    and the root key erased; if the script stops before that, nothing is
    installed.
  - Either way the certificate ends one day:
    [The gateway certificate](#the-gateway-certificate).
- **CI key**:
  - Recommended: make it on your machine
    (`ssh-keygen -t ed25519 -N '' -C routevpn-ci -f routevpn-deploy`) and
    pass the `.pub` file. The private key becomes the GitHub secret.
  - Or `--generate-ci-key`, which prints the private key once.
  - `--ci-from CIDRS` limits the key to those addresses. Use it only when
    the deploy job runs on a runner with a fixed address (`DEPLOY_RUNS_ON`
    below). The default GitHub-hosted runner has a new address at every
    run, and SSH would refuse it.

The script ends with a numbered list of what is left. Do every item. It
holds the values for GitHub, including the host key line for
`DEPLOY_KNOWN_HOSTS` (compare it with the host's key from a trusted
connection), and it says what is not protected yet, in capitals where
something is wrong now: backups without a recipient or without off-host
copies, alerts that reach nobody, the test of the alert delivery, the
heartbeat, the copy of the secrets, and the day the gateway certificate
ends.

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
   closed to everyone else and put `--ci-from` on the key; it must run no
   pull-request jobs.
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

Push a `vX.Y.Z` tag on `main`. After the first deploy:

1. Create the first administrator
   ([installation.md](installation.md#first-administrator)), with the
   release's Compose command below.
2. Take the first base backup now instead of at 02:30:
   `sudo systemctl start routevpn-pitr-full.service`.
3. Finish the off-host copies ([Backups](#backups)) and make
   [the copy of the secrets](#the-copy-of-the-secrets).
4. Test that an alert reaches you. The command is in the script's closing
   list and in [monitoring.md](monitoring.md#testing-the-delivery): it must
   end with `OK`, and the mail must be in the mailbox. Set up the
   [heartbeat](monitoring.md#heartbeat) too: without it nothing outside the
   host notices when the host or its monitoring stops.
5. Fetch an Agent release for new nodes, as the deploy user:
   `AGENT_RELEASE_DIR=/opt/routevpn/shared/agent-release scripts/fetch-agent-release.sh vX.Y.Z`.

### A host prepared by an earlier release

An earlier version of the script scheduled no backups, and the stack sent
no alerts. Before the first deploy of a release that does both:

1. Update the checkout on the host to that release and run the script
   again. It now requires `age` (`apt-get install age`). It needs no
   options (`--backup-recipient age1...` if the backups have no recipient
   yet):

   ```bash
   sudo scripts/bootstrap-server.sh
   ```

   It replaces the deploy command, writes `backup.env`, installs the backup
   units, turns their timers on (they are new on such a host) and makes
   `secrets/alertmanager/`. What it wrote before stays as it is: `.env`,
   the keys, the certificates.

   The new `backup.env` sets `BACKUP_KEEP_DAYS=14`. The daily dump job
   (03:45) then removes dumps older than that from `/var/backups/routevpn`,
   the ones earlier deploys took included. If they must stay, set another
   number there, or nothing, before the job runs. When the directory holds
   dumps already, the closing list says so too.
2. Do what its closing list says. On such a host that is at least:
   - **`ALERT_EMAIL_TO`.** Add the line to `/etc/routevpn/.env`:
     `ALERT_EMAIL_TO='you@example.com'`, or `ALERT_EMAIL_TO=` for no e-mail.
     Write it as `KEY=value` at the start of the line
     ([why](#how-the-deploy-command-reads-env)).
     `deployments/compose.production.yaml` refuses a `.env` without the
     line, and the deploy stops with "does not render" before it changes
     anything.
   - **Alertmanager's copy of the SMTP password,** when `SMTP_USERNAME` is
     set and the alerts go by e-mail
     ([monitoring.md](monitoring.md#configuring-the-receiver)):

     ```bash
     # paste the password, Enter, then Ctrl-D
     sudo install -m 0400 -o 65534 -g 65534 /dev/stdin /etc/routevpn/secrets/alertmanager/smtp_password
     ```

     Without it Alertmanager does not start. The new deploy command then
     refuses to deploy, before it changes anything. The old one would
     migrate, wait for the service in vain and put the previous release
     back, which is why the script runs first.
   - **`VPN_PEER_IDLE_TTL`.** Without the line the host keeps the default,
     24 hours: a configuration that a customer saved stops working after a
     day without use. New hosts get `VPN_PEER_IDLE_TTL=720h`
     ([configuration.md](configuration.md)).
   - The sections below: [Backups](#backups), [the copy of the
     secrets](#the-copy-of-the-secrets) and the day
     [the gateway certificate](#the-gateway-certificate) ends.
3. Push the tag. After the deploy, test that an alert reaches you
   ([monitoring.md](monitoring.md#testing-the-delivery)).

## Backups

`bootstrap-server.sh` installs the six units of `deployments/systemd` as they
are, gives each job a drop-in that runs it in `/opt/routevpn/current`, writes
`/etc/routevpn/backup.env` and enables each timer in the run that installs
its unit file (the two off-host ones only when `offsite.env` exists and
`backup.env` has a recipient). Nothing else is needed for the backups on the
host itself. The jobs do nothing until the first deploy has made
`/opt/routevpn/current`.

A later run of the script changes no timer. A timer you turned off, the
pruning one for example to keep older base backups, stays off. The closing
list shows each timer's state (`systemctl is-enabled`) and, for those that
are not enabled, the command that enables them. Without systemd (a
container) it enables nothing and prints the command.

The jobs run as root, but the scripts they run are the release's, in
`/opt/routevpn/current`, which the deploy user writes; root's Compose reads
`/opt/routevpn/state/images.env`, which the deploy command writes. While
the deploy user is in the `docker` group that gives it nothing it does not
already have. Narrowing its Docker access later must narrow this too; what
that needs is not done yet
([ADR-0037, amendment](../architecture/architecture-decisions/0037-ci-deploy-over-ssh.md)).

| Timer | When | What |
|---|---|---|
| `routevpn-pitr-full`, `routevpn-pitr-incremental` | 02:30 (full on Sunday) | a base backup into the archive volume; the first one on a new host is a full one, whatever the day |
| `routevpn-pitr-prune` | 03:15 | keeps two full backups and the WAL they need |
| `routevpn-backup` | 03:45 | a logical dump into `/var/backups/routevpn`, encrypted to the recipient, kept 14 days (`BACKUP_KEEP_DAYS`) |
| `routevpn-offsite-wal`, `routevpn-offsite` | every 5 minutes, 04:15 | the off-host copies. **Off until you set them up** |

PostgreSQL archives its WAL continuously by itself. How the backups work, how
to check them and how to restore: [backup-restore.md](backup-restore.md).

```bash
systemctl list-timers 'routevpn-*'                    # the schedule
journalctl -u routevpn-pitr-incremental.service -n 30  # the last base backup
```

The alert `RouteVPNBackupStale` fires on a new host until the first base
backup exists.

**What is not protected until you finish.** The script cannot do these two
things for you, so it says so in its closing list, the deploy command repeats
it at every deploy, and the alerts `RouteVPNOffsiteWALStale` and
`RouteVPNOffsiteBackupStale` fire until it is done:

- **Without a recipient** (`BACKUP_AGE_RECIPIENT` in `backup.env` is empty)
  the dumps are not encrypted, and nothing can be copied off the host.
- **Without off-host copies** every backup is on the same host as the
  database. If the host or its disk is lost, the database is lost.

To finish:

1. On another machine: `age-keygen -o routevpn-backup.key`. It prints the
   public key (`age1...`). Keep the file offline, in two places.
2. On the host, set the public key in `/etc/routevpn/backup.env` (unless
   `--backup-recipient` did): `BACKUP_AGE_RECIPIENT="age1..."`. The deploy
   command's backup uses it too.
3. Write `/etc/routevpn/offsite.env` with the bucket and its write-only
   credentials ([backup-restore.md](backup-restore.md#off-host-copies) lists
   the settings). It must stay root's, mode 0600: the script warns when
   another user can read it:

   ```bash
   sudo install -m 0600 /dev/null /etc/routevpn/offsite.env
   sudoedit /etc/routevpn/offsite.env
   ```

4. Turn the copies on yourself: a later run of the script does not, because
   their units are installed already. After the first deploy, run one and
   read its result:

   ```bash
   sudo systemctl enable --now routevpn-offsite-wal.timer routevpn-offsite.timer
   sudo systemctl start routevpn-offsite.service
   journalctl -u routevpn-offsite.service -n 30
   ```

   The script's last line there is `offsite-copy: done (all, N bytes, Ns) to …`
   when everything was copied, and `offsite-copy: FAILED (all): …` when
   something was not.

Do not change the owner or mode of `/etc/routevpn` or of
`/var/backups/routevpn`. The dump directory belongs to the deploy user, who
writes the dump before each deploy; the timers write there as root.

## The copy of the secrets

`/etc/routevpn` holds what no database backup holds: `.env` with the
database passwords, the JWT and TOTP keys, the issuing CA key, the gateway
certificate and the Origin Certificate's key. Without them a restored
database is of little use:

- without `secrets/totp_encryption_key`: unused scratch cards cannot be
  redeemed, staff authenticators stop working, the device configurations the
  Core keeps cannot be shown again, and the engine keys the Core manages
  are lost ([configuration.md](configuration.md), `AUTH_TOTP_ENCRYPTION_KEY`);
- without the issuing CA key the node gateway cannot start until a new
  issuing CA is made from the offline root key.

Make an encrypted copy and take it off the host:

```bash
sudo /opt/routevpn/current/scripts/secrets-backup.sh --out /root/routevpn-secrets-$(date -u +%Y%m%d).tar.age
```

Before the first deploy it is `sudo scripts/secrets-backup.sh` in the
checkout.

The script encrypts a tar stream with `age` to `BACKUP_AGE_RECIPIENT` of
`backup.env` (or `--recipient age1...`). It refuses to run without a
recipient, never writes the secrets to disk unencrypted, and prints the
names of what it packed, never the contents. It stops, and writes nothing,
when one of the keys it is made for (the JWT and TOTP keys, the PKI, the
Origin key) is or lies under a symbolic link: tar would pack the link, not
the file. The file is mode 0600. Copy it away (`scp` from your machine),
store it apart from the database backups, and remove it from the host.

**Record its SHA-256 away from the copy.** The script's last line is
`done: FILE (N bytes, SHA-256 ...)` (when the copy goes to standard output,
run `sha256sum` on the file you saved). `age` encrypts but does not sign,
and the recipient is public: anyone who can replace the stored file can
make one that restores any file as root. Keep the sum where whoever can
write the stored copies cannot change it (a password manager, a ticket),
and compare it before a restore
([disaster-recovery.md](disaster-recovery.md#secrets)).

Make a new copy after every change in `/etc/routevpn`: a rotated key
([key-rotation.md](key-rotation.md)), a renewed certificate, a changed
`.env`. An old copy restores old keys.

Restoring it on a new host:
[disaster-recovery.md](disaster-recovery.md#secrets).

## The gateway certificate

The node gateway's TLS certificate is issued once and nothing renews it by
itself. `--generate-pki` issues it for 397 days, the longest the admin CLI
allows; a certificate you issued offline lasts as long as you gave it (90
days when you gave nothing). The closing list of the script prints its last
day. To read it later:

```bash
sudo openssl x509 -in /etc/routevpn/secrets/pki/nodegw/server.crt -noout -enddate
```

Renew it before that day, on the host:

```bash
sudo /opt/routevpn/current/scripts/bootstrap-server.sh --renew-gateway-cert
```

That issues a new certificate for 397 days from the issuing CA on the host,
for the same names, and writes it into the two files that are there. nodegw
picks it up without a restart and without a deploy
([pki.md](pki.md#renewing-the-gateway-certificate)). Make a new
[copy of the secrets](#the-copy-of-the-secrets) afterwards.

If nobody renews it:

- from that day no Agent can connect again: a node refuses an expired
  certificate, so once its connection breaks it receives no commands and
  reports no usage;
- nodegw does not start again with an expired certificate, so a restart or
  a rollback leaves it down;
- the deploy command refuses to deploy until the certificate is renewed. It
  changes nothing, and says which command to run.

Before that happens the alert `RouteVPNNodeGatewayCertificateExpiring` fires
14 days ahead, and each deploy prints a warning from 30 days ahead.

## Operating the deployed stack

Use the same files the deploy used, as root (`sudo -i`; the release
directories are closed to other users):

```bash
cd -P /opt/routevpn/current
export COMPOSE="docker compose --env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml -f deployments/compose.production.yaml"
$COMPOSE ps
$COMPOSE logs --tail 100 api
```

`cd -P` matters: it enters the release directory itself, not the `current`
link. Compose then sees the directory the deploy used, and `up` or `run`
finds the containers up to date instead of making PostgreSQL and Nginx
again. The backup and restore scripts do this themselves.

For Prometheus and Alertmanager also run
`export COMPOSE_PROFILES=observability` (the value in `deploy.conf`;
`observability,grafana` where Grafana runs too), as the deploy does: without
it Compose does not know these services.

`backup.env` holds the same arguments as `COMPOSE_FILES`, for the backup and
restore scripts. To run one of them by hand, as root:

```bash
sudo -i
cd -P /opt/routevpn/current
set -a; . /etc/routevpn/backup.env; set +a
scripts/pitr-backup.sh full
```

For a backup, starting its job does the same and takes the jobs' lock:
`sudo systemctl start routevpn-pitr-full.service`.

What is deployed: `ssh deploy@host status` (the CI key can run it), or
`/opt/routevpn/state/images.env`.

### `deploy.conf`

| Key | Default | Meaning |
|---|---|---|
| `KEEP_RELEASES` | 5 | release directories kept (at least 2: the current and the previous) |
| `COMPOSE_PROFILES` | `observability` | profiles started with the stack (bundled Prometheus and Alertmanager). Without `observability` nothing evaluates the alert rules, the deploy says so every time, and Admin → System has no Application section. Add `grafana` (`observability,grafana`) for Grafana, which is optional (ADR-0047); without it the deploy removes a Grafana container an earlier release started, keeping its volume |
| `BACKUP_DIR` | `/var/backups/routevpn` | where the pre-deploy backup goes |
| `BACKUP_AGE_RECIPIENT` | empty | encrypt that backup with age to this recipient. Empty: the recipient in `backup.env`, so it is set in one place |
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
| "the node gateway certificate expired" | nothing changed | renew it ([The gateway certificate](#the-gateway-certificate)), re-run the job |
| "Alertmanager would not start" | nothing changed; `.env` has `SMTP_USERNAME` and `ALERT_EMAIL_TO`, and Alertmanager has no copy of the relay's password | create `secrets/alertmanager/smtp_password` with the command in the message ([monitoring.md](monitoring.md#configuring-the-receiver)), re-run the job |
| request, bundle, pull | nothing changed | fix the cause, re-run the job |
| "does not render with /etc/routevpn/.env" | nothing changed; a setting the release needs is missing from `.env` | Compose's message above that line names it (for example `ALERT_EMAIL_TO`); add it, re-run |
| backup | nothing changed | check disk space and that PostgreSQL runs; re-run |
| `migrate up` | api, worker, nodegw and nginx were not changed; migrations before the failing one stay applied. PostgreSQL may have been started again from the new release's directory, which is therefore kept | read the migrate output (`$COMPOSE run --rm migrate /app/migrate status`); fix forward with a new release |
| rollout or image check | the previous release's images were started again (`rolled-back`) | read `docker compose logs` of the failed services in `releases/<tag>-<time>`; fix forward. A service of the `observability` profile that cannot start counts too ([monitoring.md](monitoring.md#configuring-the-receiver)) |
| `rollback-failed` | neither release is healthy | act now: `$COMPOSE ps`, logs; restore if a migration is the cause ([backup-restore.md](backup-restore.md)) |
| first deploy | nothing to roll back to | fix the configuration (often `.env`, certificates or the PKI) and re-run |

### How the deploy command reads .env

Before it changes anything, the deploy command reads a few lines of
`/etc/routevpn/.env` itself: `APP_HOST`, `API_HOST`, `SECRETS_DIR` (where
the gateway certificate is checked) and, for the Alertmanager check,
`ALERT_EMAIL_TO` and `SMTP_USERNAME`; the bootstrap's closing list reads
them the same way. It accepts less than Compose does: each must be written
`KEY=value` at the start of a line, the value plain or in quotes, as the
bootstrap writes them. With `export KEY=value`, spaces around `=`, an
indented line or a comment after the value, Compose still reads the
setting but the deploy command sees another value or none. Then
`APP_HOST`/`API_HOST` make it refuse ("needs APP_HOST"), and the others make
it skip or misjudge a check: a missing password for Alertmanager, for
example, is then found only at `up --wait`, after the migration, and the
deploy rolls back.

Re-running a release's deploy job (GitHub: *Re-run jobs*, within 30 days of
the run) deploys the same digests again. To roll back to an older release on purpose, re-run that
release's deploy job: it is a deploy like any other (with a backup first),
and works because migrations are expand/contract. Nothing checks that
property for you: a migration that breaks the previous release also breaks
the rollback ([migration-policy.md](../database/migration-policy.md)).

Every deploy prints a `WARNING` line for each of: backups without a
recipient, no off-host copies, a stack without the `observability` profile
(no alert rule is evaluated), no alert receiver (`ALERT_EMAIL_TO` is empty
and there is no webhook, so every alert is dropped), and a gateway
certificate with under 30 days left.

## Security notes

- The CI key runs only the deploy command, but the deploy user is in the
  `docker` group (root-equivalent), and whoever can push a `v*` tag to
  `main` can deploy. Protect tags and the workflow. With a deploy runner on
  a fixed address, put `from=` on the key (`--ci-from`); with GitHub-hosted
  runners the forced command and key-only SSH are the control
  ([threat-model.md](../security/threat-model.md), T51).
- The pull token is the job's `GITHUB_TOKEN` (`packages: read`). It expires
  with the job, is used only in a temporary Docker configuration on the host,
  and is never printed or stored (tested).
- The bundle is checked before it is unpacked (size, SHA-256, paths, no
  links). It comes from the same CI run as the images.
- Update the deploy command by running `bootstrap-server.sh` again from a
  newer checkout; the deploy user cannot change it. The same run installs
  backup units a newer release added; it reports, and does not replace, a
  unit that differs from the release's.
- The secrets leave the host only as the encrypted copy you make
  ([The copy of the secrets](#the-copy-of-the-secrets)). Its age key and
  the backups' age key open everything: keep them offline.
