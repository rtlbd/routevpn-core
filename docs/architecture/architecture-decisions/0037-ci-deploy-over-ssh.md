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
