# ADR-0037: A release deploys the Core to production over SSH

- **Status:** Accepted
- **Date:** 2026-12-12

## Context

`release.yml` builds, scans and pushes the Core and edge images on a
`vX.Y.Z` tag (ADR-0024). Deploying them was a manual procedure
([deployment.md](../../operations/deployment.md)): log in to the host, set
the digests, pull, back up, migrate, roll out. The operator wants a version
release to deploy the Core by itself, over SSH from CI. Only the Core is
deployed this way: nodes keep their own Agent upgrade path.

The deploy needs the host to hold its own configuration and secrets
(`.env`, keys, the Cloudflare Origin Certificate, the node PKI), which
should not pass through CI, and it must not widen what a stolen CI
credential can do more than necessary.

## Decision

1. **The deploy job in `release.yml`** runs after the release job, only when
   the repository variable `DEPLOY_ENABLED` is `true`, in the GitHub
   Environment `production` (deployment tags `v*`; secret `DEPLOY_SSH_KEY`;
   variables `DEPLOY_HOST`, `DEPLOY_PORT`, `DEPLOY_USER`,
   `DEPLOY_KNOWN_HOSTS`, `PUBLIC_URL`). One deploy at a time
   (`concurrency: deploy-production`, never cancelled). It sends the host
   exactly the digests the release job scanned and pushed, a bundle of the
   tag's `compose.yaml`, `deployments/`, `configs/`, `scripts/` and `certs/`
   (`git archive`), and a `packages: read` token for the pull. The host key
   is pinned (`DEPLOY_KNOWN_HOSTS`, `StrictHostKeyChecking=yes`). Then it
   checks `PUBLIC_URL/healthz` through Cloudflare.
2. **The CI key can run one command.** Its `authorized_keys` line is
   `restrict,command="/usr/local/bin/routevpn-deploy"` (optionally
   `from=`): no shell, no forwarding, no PTY. The command
   (`scripts/deploy-remote.sh`, installed root-owned) reads a small request
   on stdin, refuses anything but a `vX.Y.Z` tag and the configured
   repository's images by digest, checks the bundle's size, checksum and
   paths (regular files and directories under the expected top-level names
   only), and answers only `deploy` and `status`.
3. **The deploy is the documented procedure, automated**, under a lock:
   unpack into a new `releases/<tag>-<time>` directory, fetch Cloudflare's
   ranges (keep the previous ones if that fails), pull both images by digest
   with a registry login that lives in a temporary directory, back up the
   database (not on the first deploy; a failed backup stops the deploy),
   `migrate up`, `up -d --no-build --wait`, and check that api, worker,
   nodegw and nginx run the requested images. Then it records the images
   (`state/images.env`), moves `current`, and prunes old releases.
4. **A failed rollout rolls back** to the previous release's images and
   directory, without down-migrations: migrations are expand/contract
   (migration policy), so the previous release runs on the newer schema.
   The job fails either way.
5. **The host is prepared once** by `scripts/bootstrap-server.sh`, run by an
   operator as root: random passwords and keys, `/etc/routevpn/.env`, the
   Origin Certificate (checked to be a matching, unexpired pair), the node
   PKI (from an offline machine, or made on the host with the root key
   handed off from RAM and erased before anything is installed), the
   deploy user and its key, and the deploy command. It never overwrites what
   it created before. Secrets stay on the host; CI never sees them.

## Consequences

- A release is deployed within minutes of the tag, with a backup and an
  automatic rollback; the run's summary and `/opt/routevpn/state/deploys.log`
  record what was deployed.
- **The CI key is as strong as Docker on the host.** The forced command only
  deploys images from the configured repository, but those images run as
  the operator configured them, and the deploy user is in the `docker`
  group, which is root-equivalent. Whoever can push a `v*` tag to `main`
  (or change the workflow) can deploy code to production. Mitigations: the
  Environment's tag rule and optional required reviewers, a tag ruleset,
  `from=` on the key, SSH reachable only from the runners and admins
  (threat model T51).
- The deploy job runs on the release runner, by default a fresh
  GitHub-hosted VM (ADR-0024, second amendment), whose address changes:
  SSH must then accept connections from GitHub-hosted runners, and `from=`
  on the key cannot name them. `DEPLOY_RUNS_ON` can move it to a dedicated
  runner with a fixed address that runs no pull-request jobs.
- A rollback does not undo a migration. A migration that breaks the
  previous release (contrary to the policy) needs a restore.
- The first administrator, the Agent release for node setup and Cloudflare's
  settings stay manual ([ci-deploy.md](../../operations/ci-deploy.md)).
- Tested end to end in Docker (`make test-deploy`): bootstrap, forced
  command, bad requests, first deploy, upgrade with backup, lock, rollback,
  pruning, and that the registry token is never written or printed. Not yet
  run from GitHub against a real host.

## Amendment (2026-12-13): backups, the copy of the secrets, the gateway certificate

A review of the host this ADR creates found that it backed nothing up on a
schedule, that its secrets existed nowhere else, and that the gateway
certificate ended after 90 days with nothing to renew it. Points 3 and 5 of
the decision are extended:

- **Bootstrap schedules the backups.** It installs the units of
  `deployments/systemd` unchanged, gives each job a drop-in that runs it in
  `/opt/routevpn/current`, writes `/etc/routevpn/backup.env` with the Compose
  arguments the deploy uses (`.env` and `state/images.env`), and enables
  each timer in the run that installs its unit file. A later run changes no
  timer, so one the operator turned off (the pruning one, to keep older base
  backups) stays off; it prints each timer's state and the command for those
  that are not enabled. The backup and restore scripts enter the release
  with `cd -P`, so Compose sees the project directory the deploy used and a
  restore starts `migrate` and the stack with the deployed images. Rejected:
  a project directory through the `current` link (Compose would then take
  PostgreSQL and Nginx as changed and make them again), and units changed
  to run as the deploy user (they are installed as they are and run as
  root; the off-host credentials are root's).
- **Root runs what the deploy user owns.** On a manual checkout the scripts
  that root's units and an operator's `sudo` run are root's. On this host
  they are not: the timers run the release's scripts from
  `/opt/routevpn/current`, whose content comes from the CI bundle and whose
  directories belong to the deploy user; root's Compose reads
  `state/images.env`, which the deploy command writes; the gateway
  certificate renewal (`--renew-gateway-cert`) takes the Core image from
  that file and mounts the issuing CA directory into it; `backup.sh` as root
  writes into the deploy user's dump directory; and the procedures tell
  operators to run release scripts with `sudo`. While the deploy user is in
  the `docker` group this gives it nothing it does not already have (that
  group is root on the host). It must be narrowed together with any
  narrowing of Docker access, or the deploy user keeps a way to root.
  Not done, and needed then: root-owned copies of the job scripts (as the
  bootstrap already makes for `/usr/local/bin/routevpn-deploy`), a
  root-owned directory for the scheduled dumps, and a check that the image
  the renewal runs is `IMAGE_REPO@sha256:...`.
- **"Secrets stay on the host" becomes: they leave it only as an encrypted
  copy that the operator makes** (`scripts/secrets-backup.sh`: a tar stream
  into `age`, to a recipient whose private key is not on the host). CI still
  never sees them. Without the copy, the loss of the host loses the TOTP key
  and everything it seals (ADR-0031, ADR-0034, ADR-0035). Making the copy is
  a manual step.
- **The gateway certificate** is issued by bootstrap for 397 days, the
  longest the admin CLI allows (its default stays 90), and
  `bootstrap-server.sh --renew-gateway-cert` renews it in place, without a
  restart. Renewing stays a manual step. The deploy command refuses to
  deploy with an expired certificate, before it changes anything: nodegw
  would not start, and the rollback would fail in the same way.
- **Alerts.** Bootstrap writes who receives them (`ALERT_EMAIL_TO`) and,
  when the relay has a user, Alertmanager's copy of its password. The
  deploy command refuses to deploy when Alertmanager could not start for
  lack of that copy, again before it changes anything: otherwise the deploy
  would fail after the migration and roll back.
- **A failed `migrate up` keeps its release directory.** Compose may have
  made PostgreSQL again from it by then, and that container needs the
  directory's configuration files.
- `/etc/routevpn` stays mode 0755 and `/var/backups/routevpn` stays with the
  deploy user: the deploy command reads the one and writes its dump to the
  other. Nothing in the procedures changes them.

What stays manual is said in bootstrap's closing list: off-host copies of
the backups (a bucket and its credentials), the copy of the secrets, the
renewal of the gateway certificate, the test of the alert delivery and the
heartbeat. The deploy command warns at every deploy while there are no
off-host copies, while no alert rule is evaluated or no alert has a
receiver, and, from 30 days ahead, about the certificate.

The Docker test (`make test-deploy`) also covers the installed units,
drop-ins and `backup.env`, the modes above, the backup jobs' own commands
and what a restore ends with (`migrate`, `up`, `admin audit-verify`) against
the deployed stack, the renewal, the refusals (an expired certificate,
Alertmanager without the relay's password) and a failed migration. Not
covered: the timers under a real systemd, the delivery of an alert (`make
test-alerting` covers that, without this host layout), and a restore on
this layout
([disaster-recovery.md](../../operations/disaster-recovery.md)).
