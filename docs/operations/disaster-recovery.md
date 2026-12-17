# Disaster Recovery

**Status:** procedures defined and drilled on one host.
- **Host-loss restore** (logical), drilled in Phase 7: 28.6 s, then 31 s
  with the final scripts ([backup-restore.md](backup-restore.md#testing)).
- **Point-in-time recovery**, drilled in Phase 8: 28 s, and 35 s inside the
  HA topology.
- **Database and Valkey failover, and the loss of an application replica**,
  drilled in Phase 8 with the HA overlay
  ([high-availability.md](high-availability.md#drill-results)).
- **Host rebuild on a host that CI deploys to** (ADR-0037): written from the
  scripts, **not drilled**. `make test-deploy` runs what a restore ends with
  (`migrate`, `up`, `admin audit-verify`) with the host's `backup.env` against
  the deployed stack. It restores nothing.
- Design: [high-availability.md](../architecture/high-availability.md).

## Failure scenarios

| Scenario | Impact | Response |
|---|---|---|
| API container crash | Requests fail until restart | `restart: unless-stopped`. Stateless, so no data loss. |
| Worker crash mid-job | Job stalls until its lease expires | Reaper requeues it (`lease_expired`), and another worker retries. Handlers are idempotent. *Verified by `TestRunnerRecoversJobsFromCrashedWorker`.* |
| Valkey loss | Rate limiting and caches reset. API readiness fails until Valkey is back. | Restart Valkey. No data restore needed. *Verified manually: readiness 503 → recovers automatically.* |
| PostgreSQL crash | API not ready (`503`), worker cannot claim | Single instance: restart; data is durable on the volume. HA overlay: `scripts/ha-failover.sh`, then `scripts/ha-rebuild-standby.sh <old primary>` ([high-availability.md](high-availability.md#postgresql-failover)). |
| PostgreSQL data loss or corruption (a bad migration, a mistaken `DELETE`) | Full outage, or wrong data | `scripts/pitr-restore.sh --target-time` just before the damage ([backup-restore.md](backup-restore.md#point-in-time-recovery)), or the latest dump; then reconcile all nodes |
| Host loss | Full control-plane outage. **Existing VPN tunnels keep working**, because nodes hold their peer config locally. | Provision a new host, restore the secrets and the DB, deploy the same release, repoint DNS: the runbooks below |
| Host loss, and no copy of the secrets | As above. What the TOTP key protected is lost for good | [Secrets](#secrets) |
| Node gateway certificate expired | A node whose connection breaks cannot connect again; nodegw does not start again; deploys are refused. Tunnels keep working | Renew it ([pki.md](pki.md#renewing-the-gateway-certificate)) |
| VPN node loss | Users on that node disconnected | Mark the node disabled. The scheduler reassigns devices on reconnect. Re-provision affected peers. |
| CA key compromise (Phase 4+) | Node trust compromised | [certificate-management.md](../security/certificate-management.md#compromise-response) |

## Host rebuild runbook

For a manual checkout ([deployment.md](deployment.md)). For a host that CI
deploys to, use [the runbook below](#host-rebuild-on-a-host-that-ci-deploys-to):
the steps are the same, but their order and commands differ.

1. Provision the host (same OS baseline), install Docker and Compose.
2. Restore `/etc/routevpn` (env, secrets, TLS) from the encrypted copy of
   the secrets ([Secrets](#secrets)).
3. Pull the last known-good image digest.
4. Restore the database from the off-host copies
   ([backup-restore.md](backup-restore.md#restoring-from-the-off-host-copies)):
   - point in time (preferred), **before starting PostgreSQL**:
     `scripts/offsite-fetch.sh pitr`, then
     `scripts/pitr-restore.sh --latest --yes`;
   - or a logical dump: `scripts/offsite-fetch.sh logical <name>`, start
     `postgres` and `valkey` only (`compose up -d --wait postgres valkey`),
     then `scripts/restore.sh <backup> --yes`.

   Both recreate what they need, verify the audit chain and start the
   stack.
5. `migrate version`: it must not be ahead of the image. If it is, deploy the
   matching newer image.
6. `up -d --wait`, smoke tests, DNS cutover.
7. Reconcile every node: Agents reconnecting queue it on their own (`agent_connected`); for a node that stays connected use `POST /api/v1/admin/nodes/{id}/reconcile`. Review dead jobs.

### Host rebuild on a host that CI deploys to

The layout of [ci-deploy.md](ci-deploy.md): no checkout runs the stack, the
deploy command does. The stack therefore starts once on an empty database,
and the restore replaces that database. **This order is reasoned from the
scripts and has not been drilled.** Read the output of each step before the
next one.

You need:
- the copy of the secrets and the age key that opens it ([Secrets](#secrets));
- the age key of the backups (the same key, unless you chose another);
- the public key of the CI deploy key (`routevpn-deploy.pub`);
- the release that was running: the last successful deploy job in GitHub.

1. **Host.** Install Docker with Compose, `curl`, `openssl` and `age`. Clone
   the repository at the tag that was running. Leave DNS as it is until
   step 10, and keep the gateway port closed: until the database is back,
   neither customers nor nodes should reach this host.
2. **Secrets**, as root, before anything else. First compare the copy's
   SHA-256 with the one you recorded when it was made
   ([Secrets](#secrets)); stop if they differ. Then bring the age key to
   the host for this runbook only (`/root/routevpn-backup.key` below):

   ```bash
   sha256sum routevpn-secrets-<date>.tar.age      # must equal the recorded sum
   age -d -i /root/routevpn-backup.key routevpn-secrets-<date>.tar.age | tar -xpf - --numeric-owner -C /
   ```

   That puts `/etc/routevpn` back with its modes and numeric owners.
3. **Bootstrap:** `sudo scripts/bootstrap-server.sh --ci-pubkey routevpn-deploy.pub`.
   It keeps every file of step 2 and asks nothing about them. It makes the
   deploy user, gives `.env` and the directories to that user's group again
   (the group's number can differ on a new host), and installs the deploy
   command and the backup units. Its closing list holds the new host key
   line for `DEPLOY_KNOWN_HOSTS`.
4. **Stop the backup jobs** until the database is back. They would back up
   the empty database and copy it off the host:

   ```bash
   sudo systemctl disable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer \
     routevpn-pitr-prune.timer routevpn-backup.timer \
     routevpn-offsite-wal.timer routevpn-offsite.timer
   ```

5. **Fetch the backups, before PostgreSQL has ever started on this host.** A
   new, empty cluster archives WAL under the names of the old one, and the
   fetch skips names it finds. From the checkout, as root:

   ```bash
   sudo -i
   cd /path/to/routevpn-core
   set -a; . /etc/routevpn/offsite.env; set +a
   # Not backup.env yet: it names images.env, which the first deploy writes.
   export COMPOSE_FILES="--env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml"
   export AGE_IDENTITY_FILE=/root/routevpn-backup.key
   scripts/offsite-fetch.sh list
   scripts/offsite-fetch.sh pitr
   shred -u /root/routevpn-backup.key    # the restore itself does not need it
   ```

   The fetch fills the archive volume and starts nothing
   ([backup-restore.md](backup-restore.md#restoring-from-the-off-host-copies)).
6. **GitHub:** in the environment `production`, set `DEPLOY_HOST` and
   `DEPLOY_KNOWN_HOSTS` to the new host.
7. **First deploy:** re-run the deploy job of the release that was running
   (GitHub allows it for 30 days), or push a newer tag. Never deploy a
   release older than the one the database last ran with. The stack starts
   on an empty database. Expect:
   - the job's last step, the smoke test through Cloudflare, fails while DNS
     points elsewhere. The step "Deploy over SSH" is the one that must
     succeed;
   - the alert `RouteVPNWALArchiveFailing` can fire: the empty cluster cannot
     archive its WAL over the fetched files. That is intended;
   - with an old copy of the secrets, the deploy may stop because the
     gateway certificate in it has expired. Nothing was started then.
     Renew it from the checkout (after `docker login ghcr.io` if the package
     is private) and re-run the job:
     `sudo scripts/bootstrap-server.sh --renew-gateway-cert --image ghcr.io/rtlbd/routevpn-core:vX.Y.Z`
     ([pki.md](pki.md#renewing-the-gateway-certificate)).
8. **Restore,** as root, from the running release, holding the locks of the
   backup jobs and of the deploy:

   ```bash
   sudo -i
   cd -P /opt/routevpn/current
   set -a; . /etc/routevpn/backup.env; set +a
   flock /run/lock/routevpn-backup.lock flock /opt/routevpn/state/deploy.lock \
     scripts/pitr-restore.sh --latest
   ```

   The script may first wait 60 seconds and warn that a WAL file "was not
   archived": that is the empty database's own WAL (step 7), and nothing of
   value is in it. It then rebuilds the data directory from the newest
   fetched backup, replays the WAL, runs `migrate`, starts the stack with
   the deployed images and verifies the audit chain.
9. **Backups on again.** A full base backup first (the restored database is
   on a new timeline), then the timers, then one off-host copy, and read how
   it ended:

   ```bash
   sudo systemctl start routevpn-pitr-full.service
   sudo systemctl enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer \
     routevpn-pitr-prune.timer routevpn-backup.timer \
     routevpn-offsite-wal.timer routevpn-offsite.timer
   sudo systemctl start routevpn-offsite.service
   journalctl -u routevpn-offsite.service -n 30
   ```

   The copy went well when the script's last line there is
   `offsite-copy: done (all, N bytes, Ns) to …`, and not when it is
   `offsite-copy: FAILED (all): …`.
10. **Traffic.** Point the two proxied names and the gateway's record at the
    new host and open the firewall as before
    ([ci-deploy.md](ci-deploy.md#3-network-and-cloudflare)). If the gateway
    certificate names an address (`--gateway-ip`) and the address changed,
    renew it with the new one. Then check `https://<API_HOST>/healthz` and
    sign in to the dashboard. Test that an alert reaches you from the new
    host ([monitoring.md](monitoring.md#testing-the-delivery)); the
    heartbeat check, if there is one, stops alarming by itself.
11. **Nodes.** Reconcile every node as in step 7 of the runbook above, and
    re-apply the revocations made after the last copied WAL
    ([backup-restore.md](backup-restore.md#restore-scriptsrestoresh)). Fetch
    the Agent release again
    ([ci-deploy.md](ci-deploy.md#4-first-release)).

**From a logical dump instead** (the bucket holds no base backup): skip
step 5. In step 8, load `offsite.env` too, fetch the dump and restore it:

```bash
set -a; . /etc/routevpn/offsite.env; set +a
export AGE_IDENTITY_FILE=/root/routevpn-backup.key
scripts/offsite-fetch.sh list
scripts/offsite-fetch.sh logical routevpn-<UTC>
flock /run/lock/routevpn-backup.lock flock /opt/routevpn/state/deploy.lock \
  scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age
shred -u /root/routevpn-backup.key
```

Choose one of the two before step 5. Once `offsite-fetch.sh pitr` has filled
the archive, the empty cluster may be unable to archive its own WAL
(step 7), and a dump restored into that cluster would run without a working
WAL archive.

## Secrets

No database backup holds the secrets, and a restored database needs them.

- **On a host that CI deploys to** they are all under `/etc/routevpn`.
  `scripts/secrets-backup.sh` packs that directory into one age-encrypted
  file ([ci-deploy.md](ci-deploy.md#the-copy-of-the-secrets)). Nothing makes
  the copy for you: make it after the bootstrap and after every change
  there.
- **On a manual checkout** name the paths:
  `sudo scripts/secrets-backup.sh --recipient age1... --out FILE /path/.env /path/secrets /path/certs`.
- **Record the SHA-256** that the script prints when it makes the copy
  (`done: FILE (N bytes, SHA-256 ...)`; for a copy sent to standard output,
  `sha256sum` of the saved file). Keep it away from the copy, where whoever
  can write the stored copies cannot change it: a password manager, a
  ticket. The copy is encrypted, not signed, and the recipient is public:
  a file made by someone else opens just as well, and restoring it writes
  whatever it holds, anywhere, as root.

**Restoring it**, as root on the new host, before `bootstrap-server.sh`.
Compare the sum first, and stop if it differs:

```bash
sha256sum FILE                                               # must equal the recorded sum
age -d -i IDENTITY FILE | tar -tvf -                         # look first: names, modes, owners
age -d -i IDENTITY FILE | tar -xpf - --numeric-owner -C /
```

The files come back under the paths they had, with their modes and numeric
owners (the containers read their keys as UID 65532, Nginx's group is 101).
`bootstrap-server.sh` then keeps the content of every one of them. It gives
`.env` and the directories to the group of the deploy user it makes on the
new host, whose number can differ. Bring the identity to the host for this
only, and remove it afterwards.

What the copy holds, and what it costs to lose it:

| In the copy | Without it |
|---|---|
| `secrets/totp_encryption_key` | **Lost for good.** Unused scratch cards cannot be redeemed. Authenticators stop working, those of the staff included. Device configurations the Core keeps cannot be shown again: those devices need a new one. The server keys of Core-managed engines cannot be given back to a reinstalled node. The dashboard's backup destinations must get their secret keys again (the backups in them are not affected: they open with the age identity) ([configuration.md](configuration.md), `AUTH_TOTP_ENCRYPTION_KEY`) |
| `.env` | New passwords and settings from the bootstrap. A point-in-time restore brings the old cluster back with its old role passwords, and `migrate` cannot connect until the owner's new password is set in it by hand (`ALTER ROLE`, from inside the PostgreSQL container). A dump restore does not have this problem |
| `secrets/pki/issuing/` | A new issuing CA from the offline root key ([certificate-management.md](../security/certificate-management.md#rotation-of-the-issuing-ca)). Until then nodegw cannot start. Node certificates stay valid |
| `secrets/pki/nodegw/` | A new gateway certificate from the issuing CA: issue it as in [pki.md](pki.md#production-setup) (`issue-server --days 397`) and give `server.key` to UID 65532 with mode 0400. `--renew-gateway-cert` replaces a pair that is there; it does not make a missing one |
| `secrets/jwt_private_key.pem` | A new key from the bootstrap. Access tokens signed with the old one stop being accepted; sessions continue |
| `certs/privkey.pem` | A new Origin Certificate from Cloudflare |
| `offsite.env` and its credentials, `secrets/alertmanager/` | New credentials from the storage provider and the mail relay, and the webhook and heartbeat addresses again ([monitoring.md](monitoring.md#configuring-the-receiver)) |

Not in the copy, on purpose:
- the root CA key: offline since the PKI was made ([pki.md](pki.md)).
  Without it and without the issuing CA key, every node must be enrolled
  again under a new hierarchy;
- the age keys that open the backups and this copy. Keep them offline, in
  two places: without them neither can be read.

## Objectives

- **RTO ≤ 1 hour** for host loss. The restore itself took 28.6 s and 31 s in
  the two drills; provisioning a host and restoring secrets add to that.
  The rebuild of a host that CI deploys to has not been timed.
- **RPO ≤ 5 minutes** (`archive_timeout`) since Phase 8, as long as the WAL
  archive survives. The archive is on the database host: for a host loss
  the RPO is about **10 minutes** with the off-host WAL copy
  (`scripts/offsite-copy.sh wal` every 5 minutes,
  [backup-restore.md](backup-restore.md#off-host-copies)). Without it, a
  host loss falls back to the newest off-host logical backup.
