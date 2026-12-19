# Backup and Restore

**What to back up:** PostgreSQL only. It holds all business state, including
the job queue. Valkey holds nothing that needs a backup (by design). Also
keep, separately and encrypted: `.env` and secret files, TLS material, and
the node PKI: the issuing CA certificate and key and the gateway certificate
(`${SECRETS_DIR}/pki`), plus the offline root CA key in its own offline
storage ([pki.md](pki.md)). Losing the root key means a new hierarchy and
re-enrolling every node; losing the issuing key means a new intermediate
(existing node certificates keep working until renewal). On a host that CI
deploys to, `scripts/secrets-backup.sh` makes that encrypted copy
([ci-deploy.md](ci-deploy.md#the-copy-of-the-secrets)).

## The dashboard

Administrators manage the backups at **Admin → Backups** (`/admin/backups`,
[ADR-0042](../architecture/architecture-decisions/0042-backups-from-the-dashboard.md)).
The page:

- shows the backup runner, WAL archiving, the newest backup of each kind
  (late ones marked), the dumps and base backups on the host and every
  operation, with its log;
- starts a logical dump, a full or incremental base backup, or a copy to
  the destinations;
- manages the **off-host destinations**: up to 8 S3-compatible buckets.
  Cloudflare R2 (https), Garage (our RouteS3) and other S3 services are
  supported. The secret key is entered once and never shown again. Each
  destination can be tested (a small object under `connection-test/`) and
  listed. Every enabled destination receives every copy;
  An endpoint behind Cloudflare's proxy (RouteS3 at `s3.rtlbd.com` is one)
  works: Cloudflare rewrites `Accept-Encoding` and compresses text
  responses, so rclone leaves that header out of the signature and uploads
  every object as `application/octet-stream` (`scripts/lib/offsite.sh`).
  Each part of an upload is 16 MiB, below Cloudflare's 100 MB limit on a
  request body, and an uploaded object is not read back with a HEAD (Garage
  can refuse one sent the moment an upload completes; the base backups'
  sha256 is checked when they are fetched);
- sets the **schedule and retention**: the full-backup day, the times of
  the base backup, pruning, the dump and the daily copy, the full chains
  and days of dumps to keep, and the WAL copy interval;
- **test-restores** a dump into a scratch database, without replacing
  anything ([below](#test-restores));
- **restores** the database (below).

Permissions: `backups:read`, `backups:manage` and `backups:restore`. All
three belong to superadmin and admin; give them to other roles with care.

### The backup runner

The API only queues. `scripts/backup-runner.sh`, the service
`routevpn-backup-runner.service` on the database host, carries out one
operation at a time with the scripts below. It runs as root, from the
running release, with `/etc/routevpn/backup.env`. Its timer,
`routevpn-backup-runner.timer`, starts it again whenever it is not
running. `scripts/bootstrap-server.sh` installs and enables both on a host
that CI deploys to; on a host that runs the stack with `make up`,
[`sudo make backup-setup`](#one-command-setup) does. `make up` does not:
after it starts the stack it prints a note while the runner is not
running, and the dashboard shows the command while the runner is offline.

```bash
systemctl status routevpn-backup-runner.service
journalctl -u routevpn-backup-runner.service -n 50
```

#### One-command setup

On the database host, in the folder where you run `make up`:

```bash
sudo make backup-setup        # asks for the age public key (age1...); its private key stays off the host
sudo make backup-setup BACKUP_AGE_RECIPIENT=age1...   # the same without the question
```

`scripts/backup-setup.sh` then:

1. installs `age` with `apt-get install age` when the host does not have
   it (after `apt-get update` when the first try fails), and stops when it
   cannot (no `apt-get`, or the install fails);
2. at a terminal, when no `BACKUP_AGE_RECIPIENT` is given and
   `backup.env` names none, asks for the public key: it takes `age1...` or
   the `# public key: age1...` line that `age-keygen` prints, refuses a
   private key (`AGE-SECRET-KEY-...`) and anything age itself does not
   accept as a recipient (so a mistyped key is caught), and asks again, at
   most three times. Enter gives no recipient. Run from a script or CI
   (no terminal), it never asks;
3. checks that the stack's PostgreSQL answers, the way the backup jobs will
   call it, and stops without writing anything when it does not (start the
   stack first) or when the recipient is not an age public key;
4. writes `/etc/routevpn/backup.env` when there is none: `COMPOSE_FILES`
   with the env file and the files `make up` uses (and the images file of a
   CI deploy, when it exists), `COMPOSE_PROFILES`, `BACKUP_AGE_RECIPIENT`
   and `BACKUP_KEEP_DAYS=14`. An existing file is not replaced: it says
   when that file names another env file. Its `BACKUP_AGE_RECIPIENT` is set
   to the recipient given or asked for when it names none, or, at a
   terminal and only when you answer yes, in place of another (the backups
   made so far still need the old private key); without a terminal it says
   that the other recipient was not applied. The file's other lines, mode
   and owner stay as they are, and the runner is restarted so it encrypts
   to the new recipient;
5. installs the units of `deployments/systemd` that are not in
   `/etc/systemd/system` yet (one that is there and differs is reported,
   not replaced, unless it is exactly an earlier release's unit that this
   one corrects, see [below](#the-runner-of-v024-to-v0210)) and, for each
   service, the drop-in
   `10-routevpn-checkout.conf` with `WorkingDirectory=` this checkout. Run
   from another checkout, it points the drop-ins there;
6. enables the four local timers it installed (a timer that was there
   before keeps its state: one you turned off stays off) and always
   `routevpn-backup-runner.timer`, starts the runner and, on a first
   installation, the first full base backup;
7. waits up to 60 seconds until the runner reports to the database, says
   so, names the recipient (its start and end) and lists the timers. If it
   does not report, it fails and points at the runner's journal.

Running it again changes nothing that is in place. It does not enable the
two timers of `offsite.env`: the dashboard's destinations do not need them.
On a host that CI deploys to (`bootstrap-server.sh` installed the units),
it writes nothing but the recipient (steps 1, 2 and 4) and a corrected unit,
and only enables and starts the runner. Without systemd it stops and says so.

The age recipient: `age-keygen -o routevpn-backup.key` on a machine other
than the server prints the public key (`age1...`); keep the key file
offline, and never give it to `backup-setup` (it asks only for the public
key). The host needs the `age` program itself to encrypt: a host set up
before `backup-setup` installed it reports "age is not installed" (for
example in a destination's test) until `sudo make backup-setup` is run
again. Without a recipient the backups are not encrypted and no
destination can receive them; to add one later, run `sudo make
backup-setup` again at a terminal and give the public key (or set
`BACKUP_AGE_RECIPIENT` in `backup.env` and `sudo systemctl restart
routevpn-backup-runner.service`).

To stop it: `sudo systemctl disable --now routevpn-backup-runner.timer
routevpn-backup-runner.service`. Tested by `make test-backup-setup` with a
stand-in `docker` and `systemctl`; `make test-systemd-units` checks every
unit with `systemd-analyze verify`. That the units then run under systemd is
not tested there ([Testing](#testing)).

#### The runner of v0.2.4 to v0.2.10

The runner's unit of those releases had `ExecStart=scripts/backup-runner.sh`,
which systemd refuses ("Neither a valid executable name nor an absolute
path"): the runner never started, and `make backup-setup` failed with "Job
failed" and "could not enable ... routevpn-backup-runner.timer" (the other
timers were enabled). It is now `ExecStart=/bin/bash
scripts/backup-runner.sh`. A rerun of `sudo make backup-setup` or of
`scripts/bootstrap-server.sh` from a newer checkout or release replaces
that file (only when it is byte for byte the released one,
`scripts/lib/units.sh`), reloads systemd and starts the runner's timer.
Without updating, the same fix by hand (it made `make backup-setup` succeed
on the host where the fault was found, 2026-12-19):

```bash
sudo sed -i 's|^ExecStart=scripts/backup-runner.sh$|ExecStart=/bin/bash scripts/backup-runner.sh|' \
  /etc/systemd/system/routevpn-backup-runner.service
sudo systemctl daemon-reload
sudo make backup-setup                                      # or: sudo systemctl enable --now routevpn-backup-runner.timer
sudo systemctl start --no-block routevpn-pitr-full.service  # the first full base backup, if the failed run did not start it
```

It also:

- **reports** a heartbeat every 15 s, with the dumps and base backups on
  the host and the free space. The dashboard calls it offline after
  2 minutes without one, and RouteVPNBackupRunnerDown fires after 10;
- **applies the schedule** as drop-ins named `50-dashboard.conf` for the
  backup timers and services in `/etc/systemd/system`, then
  `systemctl daemon-reload` and restarts the timers that are running. The
  dashboard shows the version it applied, or why it could not;
- **copies WAL** to every enabled destination at the set interval, and
  **queues the daily copy** at the set time.

What the dashboard does not change:

- the age recipient: `BACKUP_AGE_RECIPIENT` in `backup.env`, shown
  read-only;
- `/etc/routevpn/offsite.env` and its two timers, which keep copying to
  their bucket as before.

The destinations' secret keys and a restore's identity are sealed in the
database under `AUTH_TOTP_ENCRYPTION_KEY`
([key-rotation.md](key-rotation.md)). The runner takes them for one
operation through `admin backup-runner secrets`, into its tmpfs
(`/run/routevpn-backup`), and removes them when the operation ends.

Settings in `backup.env` beyond those of the scripts (all optional):

| Variable | Default |
|---|---|
| `BACKUP_DIR` | `/var/backups/routevpn` |
| `BACKUP_RUNNER_POLL` | 5 (seconds between rounds) |
| `BACKUP_RUNNER_TOTP_KEY_FILE` | the file of the compose secret `totp_encryption_key` |
| `BACKUP_RUNNER_OFFSITE_STATE_DIR` | `/var/lib/routevpn/offsite` (each destination's WAL record in `dest-<id>`) |
| `BACKUP_RUNNER_SCHEDULE=0` | do not touch the timers |

### Restoring from the dashboard

**Restore database…** opens three steps:

1. **What:** a logical dump or a point in time (the newest, or a time),
   from this host or from a destination.
2. **The key:** paste the age identity (`AGE-SECRET-KEY-1…`, or
   `AGE-SECRET-KEY-PQ-1…` for the post-quantum key that age 1.4 and later
   make by default) when the backup is encrypted. A dump from a destination
   always is. A post-quantum key needs age 1.4 or later on the host.
3. **Confirm:** a reason, the database's name, your password and a fresh
   authenticator code. A recovery code is not accepted.

The runner then:

1. takes a logical dump of the current database (a failure stops the
   restore);
2. fetches the backup from the destination, if that is where it is;
3. runs `restore.sh` or `pitr-restore.sh` with `RESTORE_KEEP_EDGE=1`:
   nginx keeps serving while api, worker and nodegw are stopped;
4. records the restore in the restored database.

While the API is away, the dashboard says that a restore is running and
waits. The replaced database is kept as `routevpn_pre_restore_<UTC>`
(see [below](#restore-scriptsrestoresh)). Every active superadmin and the
requester get an e-mail when a restore is requested and when it ends. The
audit log records `backups.restore_requested` and
`backups.restore_finished`.

After a restore, do what the [restore procedure](#restore-scriptsrestoresh)
says (nodes, revocations): the dashboard does not do it.

### Test restores

A backup is only known to work once it has been restored. **Test
restore…**, on a dump on the host or in a destination's listing, proves it
without replacing anything (migration 00046):

1. It asks for the age identity when the dump is encrypted (a dump from a
   destination always is), your password and a fresh authenticator code:
   the whole database is decrypted on the host, so it needs
   `backups:restore`, as a restore does. No reason and no database name:
   nothing is replaced.
2. The runner fetches the dump from the destination, if that is where it
   is, and runs `scripts/restore.sh <dump> --verify`
   ([below](#test-restore-scriptsrestoresh---verify)). The database, the
   services and the dashboard are not touched.
3. The operation's result shows the dump, the schema version it was made
   at and the one the copy was migrated to, the row counts, the audit
   entries verified and the time it took. The Status panel shows the last
   test restore that succeeded.

One test restore waits or runs at a time; it queues behind other
operations like any of them. It needs free space beside the database for a
copy of it (`restore.sh` checks for 1.2 times the database's size) and
takes about as long as a restore. The audit log records
`backups.verify_requested`.

`RouteVPNBackupVerifyStale` fires when no test restore has succeeded for
35 days, counted from the first logical dump until the first test restore
([monitoring.md](monitoring.md#alerts-and-first-response)). Run one a month,
of the newest off-host copy if there is one: that is the copy a lost host
leaves you.

## Where the scripts run

The commands on this page are written from the top of a checkout. There are
two host layouts, and they differ only in where the scripts are and how they
find the stack.

**A host that CI deploys to** (ADR-0037, [ci-deploy.md](ci-deploy.md)). There
is no checkout. The scripts are in the running release,
`/opt/routevpn/current/scripts`, and `scripts/bootstrap-server.sh` wrote their
settings to `/etc/routevpn/backup.env`. The scheduled backups need nothing
more ([below](#on-a-host-that-ci-deploys-to)). To run a command of this page
by hand, as root:

```bash
sudo -i
cd -P /opt/routevpn/current                     # the release itself, not the link
set -a; . /etc/routevpn/backup.env; set +a      # COMPOSE_FILES, BACKUP_AGE_RECIPIENT, BACKUP_KEEP_DAYS
scripts/pitr-backup.sh full                     # for example
```

`COMPOSE_FILES` there holds the arguments the deploy gives Compose:

```
--env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml -f deployments/compose.production.yaml
```

With them the scripts act on the deployed stack, and a restore starts
`migrate` and the services again with the images that were running (by
digest, from `images.env`). Without `images.env` Compose would look for
`routevpn-core:dev`, which a production host does not have. The scripts
enter the release directory with `cd -P` themselves, so Compose sees the
directory the deploy used and finds the containers up to date. Do not change
the mode of `/etc/routevpn` or of `backup.env` (0644, no secrets): the deploy
user reads both.

**A manual checkout** ([deployment.md](deployment.md)): the scripts run from
the checkout, for example `/opt/routevpn`, with `COMPOSE_FILES` naming the
files that deployment uses
([below](#on-a-manual-checkout)).

## Logical backups: `scripts/backup.sh`

```bash
# Daily from the host, encrypted for an offline age key:
BACKUP_AGE_RECIPIENT=age1… scripts/backup.sh /var/backups/routevpn
```

The script writes, for one point in time:
- `routevpn-<UTC>.dump`, a pg_dump custom-format archive (compressed), or
  `.dump.age` when encrypted. **The plaintext never reaches the disk when
  `BACKUP_AGE_RECIPIENT` is set.**
- `routevpn-<UTC>.json`, holding the schema version, the SHA-256 of the
  file, its size, and the row counts of the key tables (users,
  subscriptions, devices, peers, audit log, transactions, usage ledger,
  jobs).

**Consistent on a live system.** The counts and the dump come from **one
snapshot**: a session exports a REPEATABLE READ snapshot, and `pg_dump
--snapshot` dumps exactly it. The counts therefore describe the dump, with
no downtime. An unencrypted archive is also checked with `pg_restore --list`.
A failed run removes its partial files and reports that no backup was
written. Files and a newly created directory are private to the user
(umask 077).

What else to do with the files:
- Copy them to a different failure domain:
  [`scripts/offsite-copy.sh`](#off-host-copies) does it daily, for
  encrypted dumps only.
- Retention on the host: with `BACKUP_KEEP_DAYS=N` the script removes, after
  a successful run, its own dumps (and their metadata) that have been in the
  directory for more than N days. `bootstrap-server.sh` sets 14. Without the
  setting nothing is ever removed, and the disk fills.
- Retention off the host is the bucket's lifecycle
  ([below](#off-host-copies)). Decide how long you must keep backups (for
  example 7 daily, 4 weekly and 12 monthly; legal requirements may say).

## Point-in-time recovery

Since Phase 8 the compose PostgreSQL archives its WAL continuously, and base
backups can be restored to any later moment. Decision and design:
[ADR-0026](../architecture/architecture-decisions/0026-native-postgresql-pitr.md).
It uses PostgreSQL's own tools (no pgBackRest).

**WAL archive.**
- `archive_mode=on` (`POSTGRES_ARCHIVE_MODE`).
- A segment is archived when it is full, or after `POSTGRES_ARCHIVE_TIMEOUT`
  seconds (default 300). That is the **RPO**.
- `configs/postgres/archive-wal.sh` compresses each segment with zstd into
  `/archive/wal` on the `pgarchive` volume. It writes atomically and never
  overwrites a different file.
- The worker exports the archiver's state (`routevpn_wal_archive_*`). The
  alerts `RouteVPNWALArchiveFailing` and `RouteVPNWALArchiveStale` cover it
  ([monitoring.md](monitoring.md)).

**Base backups.**

```bash
scripts/pitr-backup.sh full          # e.g. weekly
scripts/pitr-backup.sh incremental   # e.g. daily: only blocks changed since the newest backup
scripts/pitr-prune.sh --keep-full 2  # drop chains (and their WAL) older than the 2nd newest full backup
```

- Each backup is a plain `pg_basebackup` in `/archive/base/<id>`, checked
  with `pg_verifybackup`.
- Its metadata is in `<id>.json`, and in the `backup_runs` table (which
  `RouteVPNBackupStale` watches).
- A directory still named `<id>.partial` is incomplete. Prune removes it
  after a day.
- `incremental` takes a full backup when the archive holds no backup yet.
  The first scheduled run on a new host therefore starts the chain,
  whatever the day.

**Restore to a point in time.**

```bash
scripts/pitr-restore.sh --target-time '2026-11-28 03:45:00+00'   # asks for the database name; --yes skips
scripts/pitr-restore.sh --latest                                  # replay everything archived
```

1. The script picks the newest chain (full backup plus incrementals) that
   finished before the target. It refuses a target before every backup, or
   in the future.
2. It stops the services. If PostgreSQL still runs, it archives the newest
   WAL first, so the restore can reach the moment the services stopped.
3. It moves the data directory aside: `pre_pitr_<ts>` in the data volume.
   It is kept for inspection; remove it by hand.
4. It rebuilds the cluster with `pg_combinebackup`.
5. PostgreSQL replays the archive to the target and promotes to a new
   timeline.
6. The script resets the recovery settings, runs migrate, starts the stack
   and verifies the audit chain.
7. **If rebuilding the data directory fails** (a damaged backup, a full
   disk), the previous one is put back and the stack started again; the
   script checks that before saying nothing changed. **If recovery fails**
   (for example, a target after the end of the archive), it stops and
   prints how to put the previous data directory back.
8. After a restore to a time, backups that finished after the target
   belong to the abandoned timeline: they are moved to
   `/archive/base/superseded-<ts>/` so that a later restore cannot pick
   them. Remove them by hand when they are no longer needed.

A WAL file in the archive that cannot be decompressed **stops recovery
with an error** (`restore-wal.sh` exits 126): it is not treated as the end
of the archive, which would silently drop everything after it.

**Afterwards** (as after a logical restore):
- take a new full backup: the timeline is new;
- reconcile every node;
- re-apply revocations made after the target time;
- check that each node with peers logged `idle clocks restarted` once
  ([idle peers after a restore](#idle-peers-after-a-restore)).

With the HA overlay, the restore goes into the primary. The other node is
fenced and rebuilt as the new standby
([high-availability.md](high-availability.md#backups-and-point-in-time-recovery)).

**Off the host.** The archive volume is on the same host as the database.
[`scripts/offsite-copy.sh`](#off-host-copies) copies the WAL every 5
minutes and the base backups daily to S3-compatible object storage. Without
it, losing the host loses the archive too, and the RPO falls back to the
newest copied logical backup.

**Schedule:**

| When | What |
|---|---|
| Sunday 02:30 | `scripts/pitr-backup.sh full` |
| Monday–Saturday 02:30 | `scripts/pitr-backup.sh incremental` |
| Daily 03:15 | `scripts/pitr-prune.sh --keep-full 2` |
| Daily 03:45 | `scripts/backup.sh` (logical, encrypted): a second, independent copy |
| Every 5 minutes | `scripts/offsite-copy.sh wal`: new WAL off the host |
| Daily 04:15 | `scripts/offsite-copy.sh all`: base backups and dumps off the host |

### Scheduling with systemd

`deployments/systemd/` holds a service and a timer for each line of the
schedule above:

| Timer | Runs |
|---|---|
| `routevpn-pitr-full.timer` | `scripts/pitr-backup.sh full`, Sundays at 02:30 |
| `routevpn-pitr-incremental.timer` | `scripts/pitr-backup.sh incremental`, Monday to Saturday at 02:30 |
| `routevpn-pitr-prune.timer` | `scripts/pitr-prune.sh --keep-full 2`, daily at 03:15 |
| `routevpn-backup.timer` | `scripts/backup.sh /var/backups/routevpn`, daily at 03:45 |
| `routevpn-offsite-wal.timer` | `scripts/offsite-copy.sh wal`, every 5 minutes ([off-host copies](#off-host-copies)) |
| `routevpn-offsite.timer` | `scripts/offsite-copy.sh all`, daily at 04:15 |

How they run:
- As root, in the directory that holds `scripts/`: `/opt/routevpn` in the
  unit files, `/opt/routevpn/current` on a host that CI deploys to (a
  drop-in per service, written by `bootstrap-server.sh`). For another path,
  add a drop-in: `systemctl edit routevpn-backup.service`, then
  `[Service]` and `WorkingDirectory=<path>` (for each service).
- With the settings from `/etc/routevpn/backup.env`, if it exists:
  `COMPOSE_PROJECT_NAME`, `COMPOSE_FILES` (the arguments `docker compose`
  needs before its command: the env files and the production override, the
  HA overlay), `BACKUP_AGE_RECIPIENT`, `BACKUP_KEEP_DAYS`. It holds no
  secret.
- One at a time: each service takes the lock
  `/run/lock/routevpn-backup.lock` (`flock`), so a job that starts while
  another runs waits for it. A slow full backup therefore cannot overlap
  the prune.
- A run missed while the host was down starts after the next boot
  (`Persistent=true`), up to 5 minutes late (`RandomizedDelaySec`).

Each run's output is in the journal (`journalctl -u routevpn-backup`). A
failed run leaves the service failed (`systemctl --failed`). The
`RouteVPNBackupStale` alert fires when no base backup was recorded for 26
hours ([monitoring.md](monitoring.md)), whatever the reason; on a new host
it fires until the first base backup exists.

The two off-host timers need `/etc/routevpn/offsite.env` first: see
[Off-host copies](#off-host-copies).

#### On a host that CI deploys to

`scripts/bootstrap-server.sh` does the installation
([ci-deploy.md](ci-deploy.md#backups)). It never replaces a file that is
there and never changes a timer whose unit file it did not install in the
same run, so running it again is safe. It:

- copies the fourteen unit files to `/etc/systemd/system` as they are;
- gives each service the drop-in `10-routevpn-release.conf`:
  `WorkingDirectory=/opt/routevpn/current`, and
  `ConditionPathExists=/opt/routevpn/current/compose.yaml`, so that a job
  does nothing before the first deploy;
- writes `/etc/routevpn/backup.env` (0644) with `COMPOSE_FILES` as shown
  [above](#where-the-scripts-run), the recipient given with
  `--backup-recipient` and `BACKUP_KEEP_DAYS=14`;
- enables each timer in the run that installs its unit file: the four
  local ones, and the two off-host ones only if `/etc/routevpn/offsite.env`
  exists and a recipient is set at that moment, and
  `routevpn-backup-runner.timer` (the dashboard's
  [runner](#the-backup-runner)). A later run enables
  nothing: a timer you turned off, the pruning one for example, stays off,
  and the closing list shows each timer's state with the command for those
  that are not enabled. Where systemd is not running it prints the command
  instead.

The jobs follow the deploys by themselves: each run starts in the release
that is current at that moment. After the first deploy:

```bash
systemctl list-timers 'routevpn-*'
sudo systemctl start routevpn-pitr-full.service    # the first base backup now, not at 02:30
journalctl -u routevpn-pitr-full.service -n 20
```

The dumps go to `/var/backups/routevpn`. That directory belongs to the
deploy user (0700): the deploy command writes its pre-deploy dump there, the
daily job writes there as root. Leave its owner and mode as they are.

A release can change a unit file. The deploy does not install units (the
deploy user cannot write to `/etc/systemd/system`); run
`bootstrap-server.sh` again from the new release, which adds new units and
reports a unit that differs from the release's without replacing it.

#### On a manual checkout

[`sudo make backup-setup`](#one-command-setup) does all of this. By hand:

```bash
install -m 0644 deployments/systemd/routevpn-*.service deployments/systemd/routevpn-*.timer /etc/systemd/system/
install -d -m 0755 /etc/routevpn
# The same files the deployment uses (deployment.md), so that the scripts'
# docker compose calls see the production configuration and its images:
cat > /etc/routevpn/backup.env <<'ENV'
COMPOSE_FILES="--env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml"
BACKUP_AGE_RECIPIENT=age1...
BACKUP_KEEP_DAYS=14
ENV
systemctl daemon-reload
# One drop-in per service when the checkout is not /opt/routevpn:
#   systemctl edit routevpn-backup.service   ([Service] WorkingDirectory=<path>)
systemctl enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer \
  routevpn-pitr-prune.timer routevpn-backup.timer \
  routevpn-backup-runner.timer   # the dashboard's runner
systemctl start routevpn-backup-runner.service
systemctl start routevpn-pitr-full.service   # the first full backup now
systemctl list-timers 'routevpn-*'
```

`COMPOSE_FILES` must name every file your `docker compose` command names,
the env file with `ROUTEVPN_IMAGE` and `ROUTEVPN_WEB_IMAGE` included:
a restore starts `migrate` and the stack with it. This block is for a host
without the CI deploy. **Do not run it on a host that
`bootstrap-server.sh` prepared:** everything in it is done there already,
with other values.

**Tested:** the units pass `systemd-analyze verify`, with the drop-ins of
the CI-deploy layout too. Their commands, with the same `flock` wrapper, ran
against a Compose stack: a full and an incremental backup started together
ran one after the other, and the incremental was taken from that full
backup; then the prune and a logical backup. For the CI-deploy layout,
`make test-deploy` checks the installed units, drop-ins and `backup.env`,
and runs the dump, base-backup and prune jobs' own commands the way systemd
starts them (as root, in the drop-in's directory, with `backup.env`) against
the deployed stack. The timers themselves have not run on a host with
systemd as PID 1.

## Off-host copies

`scripts/offsite-copy.sh` copies the backups to **S3-compatible object
storage** (AWS S3, Cloudflare R2, Backblaze B2, Wasabi, MinIO, ...), and
`scripts/offsite-fetch.sh` brings them back onto a new host. Both run
rclone in a container (`rclone/rclone:1.76.0`); the host needs Docker,
`age` and GNU tar.

```bash
scripts/offsite-copy.sh wal    # new WAL archive files: every 5 minutes
scripts/offsite-copy.sh all    # WAL, base backups and logical dumps: daily
```

**Encrypted before it leaves the host.** Every object is encrypted with
`age` to `BACKUP_AGE_RECIPIENT`, the same recipient as the logical dumps;
the script refuses to run without it.
- WAL files go through GNU tar straight into `age`: no WAL is written to
  this host's disk unencrypted.
- A base backup is one `tar | age` stream per backup.
- Logical dumps are copied only when `scripts/backup.sh` already encrypted
  them (`"encrypted": true`), and only when the file still matches its
  SHA-256. An unencrypted dump stays on the host with a warning.
- Only metadata (`.json`: sizes, times, LSNs, checksums, row counts) is
  stored unencrypted.

**Add-only.** The script never overwrites or deletes an object. WAL files,
dumps and all metadata are uploaded with `rclone copy --immutable`, which
refuses to replace an object that exists. A base backup's archive is a
stream, which the S3 API cannot refuse to replace, so the script first looks
at what the bucket holds and writes only to a name that is free (see the
layout). Retention is the bucket's job; see below.

**Unfinished runs.** What is missing is decided by the bucket, not by what
this host remembers. A run that was killed, lost the network or ran out of
disk is finished by the next one, which uploads only what the bucket does
not hold yet:
- WAL: before it encrypts anything, the script asks the bucket for each file
  it has not recorded as copied (one request per file, no listing). A file
  that is already there is recorded and not uploaded again; the journal says
  `WAL: N files were already in the bucket (an earlier run did not finish)`.
- Base backups: an archive without its `.json` is what an interrupted copy
  left. It may be cut short, so it is not used, and it is not overwritten:
  the backup is uploaded again as `<id>.2.tar.age` (then `.3`, ...) and the
  `.json` names the archive that counts. The leftover stays until the
  lifecycle rule removes it.
- Dumps: when a dump is in the bucket and its `.json` is not, only the
  `.json` is uploaded.

**Independent copies.** The WAL, the base backups and the dumps are copied
one after the other, and a failure of one does not stop the others: while
the WAL copy fails, the base backups and the dumps still leave the host. A
dump that is missing, unreadable or does not match its checksum is reported
and skipped; the other dumps are copied. If anything failed, the script
exits non-zero at the end and says what (`offsite-copy: FAILED (all): WAL`),
so the systemd unit fails.

**Layout** under `OFFSITE_S3_PREFIX`:

| Object | What |
|---|---|
| `pitr/wal/<segment>.zst.age` | one archived WAL file (also `.history` and `.backup` files) |
| `pitr/base/<id>.tar.age` | one base backup: its directory and metadata |
| `pitr/base/<id>.<n>.tar.age` | the same, when an interrupted copy left an archive without `.json` under the names before it (`<n>` is 2, 3, ...) |
| `pitr/base/<id>.json` | its metadata plus `archive`, the name of the archive that belongs to it, and `archive_sha256`, that archive's SHA-256. Written last: a backup without it is incomplete, and the next run uploads it again under the next free name. Metadata written by earlier releases has no `archive`; its archive is `<id>.tar.age`. |
| `logical/routevpn-<UTC>.dump.age`, `.json` | as `scripts/backup.sh` wrote them; the dump first |

**Settings**, in `/etc/routevpn/offsite.env` (root only, `chmod 600`); the
systemd units also read `/etc/routevpn/backup.env` for
`BACKUP_AGE_RECIPIENT` and `COMPOSE_FILES`:

| Variable | Default | Meaning |
|---|---|---|
| `OFFSITE_S3_BUCKET` | (required) | Bucket name |
| `OFFSITE_S3_PREFIX` | `routevpn` | Key prefix inside the bucket |
| `OFFSITE_S3_ENDPOINT` | empty (AWS) | Endpoint URL, e.g. `https://<account>.r2.cloudflarestorage.com` |
| `OFFSITE_S3_REGION` | `us-east-1` | Region (`auto` for R2) |
| `OFFSITE_S3_PROVIDER` | `Other` | rclone's S3 provider: `AWS`, `Cloudflare`, `Wasabi`, `Minio`, `Other`, ... |
| `OFFSITE_S3_ACCESS_KEY_ID`, `OFFSITE_S3_SECRET_ACCESS_KEY` | (required) | Credentials; or `..._FILE` with a path to read them from |
| `OFFSITE_LOGICAL_DIR` | `/var/backups/routevpn` | Where `scripts/backup.sh` writes |
| `OFFSITE_STATE_DIR` | `/var/lib/routevpn/offsite` | A cache, never the truth: `wal-copied` (the names of the WAL files known to be in the bucket), `wal-copied.dest` (the bucket, prefix and endpoint it was written for) and `lock` (one copy at a time on this host). Safe to delete: it is rebuilt from one listing of `pitr/wal`, also when the bucket, prefix or endpoint changes. |
| `OFFSITE_STAGE_DIR` | `/var/tmp` | Where encrypted WAL waits for upload. It is bind-mounted into the rclone container, so it must be a path the Docker daemon sees (the same on a normal host). |
| `OFFSITE_RCLONE_IMAGE` | `rclone/rclone:1.76.0` | Pin by digest if you prefer |

The credentials reach the rclone container by variable name only, never
on a command line.

**The bucket.**
- **Give this host write-only credentials**: list, read and put objects;
  no delete. Whoever holds them should not be able to destroy the copies.
- **Turn on versioning and object lock** (compliance or governance mode),
  with a retention of at least 15 days. Without object lock, credentials
  that can delete objects can also delete the backups.
- **Lifecycle:** expire objects after N days, with N at least 15 for the
  default schedule (`--keep-full 2`, weekly full backups): a full backup
  must outlive the WAL and incrementals that depend on it. 35 days keeps
  four weeks of point-in-time recovery.
- Also abort incomplete multipart uploads after a few days: a killed copy
  of a base backup can leave one.
- Keep the age **identity** (private key) off this host, for example in a
  password manager and offline. The host holds only the recipient.

**Installation**, after the backup timers
([scheduling with systemd](#scheduling-with-systemd)). It is the same on both
layouts; on a host that CI deploys to the units are installed already, and
`BACKUP_AGE_RECIPIENT` must be set in `/etc/routevpn/backup.env` first.
Enable the two timers yourself, as below: `bootstrap-server.sh` enables them
only in the run that installs their unit files, which on this layout is its
first run, usually before `offsite.env` exists. It warns, also in its
closing list, when `offsite.env` is not mode 0600 and owned by root:

```bash
install -m 0600 /dev/null /etc/routevpn/offsite.env
cat > /etc/routevpn/offsite.env <<'ENV'
OFFSITE_S3_BUCKET=routevpn-backups
OFFSITE_S3_ENDPOINT=https://<account>.r2.cloudflarestorage.com
OFFSITE_S3_REGION=auto
OFFSITE_S3_PROVIDER=Cloudflare
OFFSITE_S3_ACCESS_KEY_ID_FILE=/etc/routevpn/offsite-access-key-id
OFFSITE_S3_SECRET_ACCESS_KEY_FILE=/etc/routevpn/offsite-secret-access-key
ENV
chmod 600 /etc/routevpn/offsite.env /etc/routevpn/offsite-*
systemctl daemon-reload
systemctl enable --now routevpn-offsite-wal.timer routevpn-offsite.timer
systemctl start routevpn-offsite.service      # the first copy now
journalctl -u routevpn-offsite.service -n 30  # the script's last line: "offsite-copy: done (all, N bytes, Ns) to ..." or "offsite-copy: FAILED (all): ..."
```

On a host that CI deploys to the jobs do nothing before the first deploy:
start the first copy after it.

Until this is done nothing leaves the host: `bootstrap-server.sh` says so in
its closing list, the deploy command at every deploy, and the two alerts
below fire. The dump directory of a bootstrapped host belongs to the deploy
user (0700). The copy job reads it as root; its rclone container is given
the capability for that (`scripts/lib/offsite.sh`).

How the units run:
- `routevpn-offsite-wal` takes the lock `/run/lock/routevpn-offsite.lock`
  only, so it does not wait behind a long base backup.
- `routevpn-offsite` takes the backup lock and then the off-host lock: a
  prune cannot remove a base backup while it is copied, and two copies
  never run together.
- Both run as root. rclone runs in its container as uid 0 with every
  capability dropped; only for the commands that read the dump directory
  (and for `offsite-fetch.sh logical`, which writes into it) it keeps
  `CAP_DAC_OVERRIDE`. On a host made by `scripts/bootstrap-server.sh` that
  directory is `/var/backups/routevpn`, mode 0700, owned by the deploy user,
  with dumps written by the deploy user (before a deploy) and by root (the
  timer): leave its owner and mode as they are. If you run the units as
  another user (`User=`), that user must own the directory and every dump in
  it and must be able to read the `..._FILE` secrets.
- The script also takes its own lock (`lock` in `OFFSITE_STATE_DIR`): a run
  started by hand waits for a running one.

**Monitoring.** Each successful copy is recorded in `backup_runs`: kind
`offsite_wal` when the WAL copy succeeded (one row per hour, moved forward
by every run) and `offsite` when a daily run copied the base backups and the
dumps (one per run), whether or not its WAL copy succeeded. Two alerts watch
them ([monitoring.md](monitoring.md)):
- `RouteVPNOffsiteWALStale`: no successful WAL copy for 30 minutes;
- `RouteVPNOffsiteBackupStale`: no daily copy of the base backups and dumps
  for 26 hours. A deployment that never set up off-host copies fires too.

**RPO for the loss of the host:** the WAL is archived after at most
`archive_timeout` (5 minutes) and copied within the next 5 minutes, so
about **10 minutes**.

### Restoring from the off-host copies

On a new host (the [host rebuild runbook](disaster-recovery.md#host-rebuild-runbook)),
with `/etc/routevpn` restored and **nothing started yet**. The commands are
for a manual checkout; on a host that CI deploys to the same steps are split
around the first deploy, in the order of
[its runbook](disaster-recovery.md#host-rebuild-on-a-host-that-ci-deploys-to):

```bash
scripts/offsite-fetch.sh list                  # dumps and base backups in the bucket

# Point-in-time recovery (preferred: everything up to about 10 minutes ago):
AGE_IDENTITY_FILE=/secure/age.key scripts/offsite-fetch.sh pitr
scripts/pitr-restore.sh --latest               # or --target-time '...'

# Or a logical dump:
scripts/offsite-fetch.sh logical routevpn-<UTC> /var/backups/routevpn
AGE_IDENTITY_FILE=/secure/age.key scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age
```

`offsite-fetch.sh pitr`:
- downloads every base backup and WAL file the `pgarchive` volume does not
  hold yet, into `OFFSITE_FETCH_DIR` (default `/var/tmp`; it needs room for
  the encrypted copies);
- reads each base backup's `.json` first and downloads the archive it names
  (`<id>.tar.age`, or `<id>.<n>.tar.age` after an interrupted copy); an
  archive without `.json` is never fetched. Use the scripts of the release
  that made the copies, or a newer one: an older `offsite-fetch.sh` refuses
  a retried copy with a checksum error;
- checks each base backup against `archive_sha256`, refuses archives with
  paths outside the backup's own directory or with links, and decrypts it
  into `/archive/base`;
- decrypts the WAL into `/archive/wal`. Plaintext WAL is written to the
  private staging directory (mode 700) on the way, and removed at the end.
- PostgreSQL need not be running. **Fetch before starting it:** a new,
  empty cluster would archive its own WAL under the same names (the
  archive refuses to overwrite them, but the fetch then skips the ones it
  finds).
- **A new cluster needs a new prefix.** After a restore from a logical dump
  (or any `initdb`) the cluster starts again at the first WAL file name. The
  copy trusts names: a WAL file whose name is already in the bucket counts
  as copied. Set a new `OFFSITE_S3_PREFIX` before turning the off-host
  timers on again. A point-in-time recovery continues on a new timeline,
  whose file names are new, and keeps the prefix.

**Integrity, not authenticity**, as for local backups: anyone who can
write to the bucket can replace an object and its checksum together. Object
lock and write-only credentials on the database host are the defence.

**Tested** by the `backups` CI workflow on every change to the scripts, on
the compose stack with an S3-compatible server (Versity Gateway): a
write A, a full backup, an encrypted dump and `offsite-copy.sh all` (twice:
the second run copies nothing). Then two unfinished runs. A run whose WAL
copy fails after its upload (the state file cannot be written) still copies
a new base backup and dump and exits non-zero; the next run records the
uploaded WAL without uploading it again (every object keeps its bytes). And
an archive and a dump, each without metadata, placed in the bucket as a
killed copy leaves them, are completed without being overwritten (the base
backup goes to `<id>.2.tar.age`). Then a write B and `offsite-copy.sh wal`;
a write C. Every object in the bucket is checked to be age-encrypted
(metadata aside). Then **every container and volume is deleted**,
`offsite-fetch.sh logical` gets back the identical dump, and
`offsite-fetch.sh pitr` with `pitr-restore.sh --latest` recovers A and B
from the newest base backup, the one stored as `<id>.2.tar.age` (C was
written after the last copy and is lost, as expected). It is not tested
against a cloud provider in CI.

## Restore: `scripts/restore.sh`

```bash
AGE_IDENTITY_FILE=/secure/age.key scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age
```

The script:
1. **Checks the file** against the metadata's SHA-256. A modified file is
   refused before anything is touched.
2. **Asks for confirmation**: type the database name, or pass `--yes`.
3. **Stops the services.** It stops api, worker, nodegw and nginx
   (nginx stays up with `RESTORE_KEEP_EDGE=1`, as the dashboard's restore
   does: the API answers 502 meanwhile), and starts PostgreSQL if needed.
4. **Restores into a scratch database.** It creates the `routevpn_app`
   group role if the cluster lacks it (a fresh cluster), restores into
   `routevpn_restore`, and compares the row counts with the metadata.
5. **Swaps the databases.** It blocks new connections to the current
   database and ends the remaining ones. Then, **in one transaction**, the
   current database becomes `routevpn_pre_restore_<utc>`, and the restored
   one takes its name.
   - The old database is kept for inspection with connections disabled:
     drop it by hand later, or re-enable connections to read it.
   - Database-level CONNECT is limited to `routevpn_app` again, because
     pg_dump does not dump it.
6. **Starts everything again.** It runs `migrate`, which re-provisions the
   application role and applies newer migrations, starts the stack, and
   runs `admin audit-verify`.

**On failure.** Before the swap, nothing has changed, and the script starts
the stopped services again. It also refuses to continue if a service is
still running after the stop. A failure after the swap prints the exact
commands to put the previous database back.

**On a host that CI deploys to**, run it (and `pitr-restore.sh`) as root from
the running release with `backup.env` loaded
([Where the scripts run](#where-the-scripts-run)), and hold the two locks so
that neither a backup job nor a deploy starts in the middle:

```bash
sudo -i
cd -P /opt/routevpn/current
set -a; . /etc/routevpn/backup.env; set +a
export AGE_IDENTITY_FILE=/root/routevpn-backup.key     # brought to the host for the restore only
flock /run/lock/routevpn-backup.lock flock /opt/routevpn/state/deploy.lock \
  scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age
shred -u /root/routevpn-backup.key
```

- `migrate` and the stack start with the deployed images, and the admin CLI
  of the same release verifies the audit chain.
- Prometheus, Alertmanager and Grafana keep running; the script does not
  touch them.
- A deploy that arrives meanwhile stops with "another deploy is running" and
  changes nothing. Re-run its job afterwards.
- `/opt/routevpn/state/deploy.lock` exists after the first deploy. Do not
  create it yourself: the deploy user must own it.

This is reasoned from the scripts and the deploy test (which checks that
`backup.env` names the deployed images and that `migrate`, `up` and the
admin CLI run with it without making a container again). A restore has not
been drilled on this layout: [disaster-recovery.md](disaster-recovery.md).

**Integrity, not authenticity.** The SHA-256 in the metadata detects
corruption, not tampering: whoever can replace a backup can replace its
metadata too, and age encryption to a public recipient is not signed.
Restoring runs the archive's SQL as the database owner, so a tampered
backup is code execution in the database.
- Keep backups where only operators can write, for example object storage
  with object lock.
- Keep a copy of the checksums elsewhere (or sign the metadata) and compare
  before restoring.

After restoring to an earlier point in time, node state may be ahead of the
database. Reconciliation converges nodes back to the database state:
- Agents reconnecting queue it on their own;
- run it for every node with `POST /api/v1/admin/nodes/{id}/reconcile`
  right after a restore.

**Revocations made after the backup are lost with the restore.** Devices
revoked, keys rotated, subscriptions ended and accounts suspended after the
backup time are live again in the restored database: their owners can
connect again, and reconciliation puts their peers back on a node whose
Agent no longer holds its tombstones for them (it keeps one for 30 days
after a removal, and loses them with its state). Before re-enabling nodes:
- re-apply those changes from the audit log and the application logs;
- disable nodes, or keep the API closed, until that is done.

### Test restore: `scripts/restore.sh --verify`

```bash
AGE_IDENTITY_FILE=/secure/age.key scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age --verify
```

The dashboard's test restore runs this; it works by hand the same way (on a
host that CI deploys to, from the running release with `backup.env`
loaded, under the backup lock, as above). It:

1. checks the file against the metadata's SHA-256;
2. checks that the database host has room for a copy (1.2 times
   `pg_database_size`), and that the compose files take the database's
   name from `POSTGRES_DB`;
3. restores into `routevpn_verify`, a scratch database beside the
   database (CONNECT for `routevpn_app` only), and compares the row counts
   with the metadata;
4. runs `migrate` and `admin audit-verify` against the copy
   (`POSTGRES_DB=routevpn_verify`, without starting anything else);
5. drops `routevpn_verify`, also when a step fails.

It asks nothing and touches neither the database nor the services. With
`RESTORE_RESULT_FILE` set it writes the outcome there as JSON, as the
operation's result shows it.

### Idle peers after a restore

Handshakes that nodes reported after the backup are lost with that part of
the data, so the restored database cannot say which peers were in use
since. The Core therefore removes no peer as idle at first:
- The idle sweep that runs when the worker starts revokes nothing. It only
  considers nodes with a heartbeat from the last 90 s, and every stored
  heartbeat is as old as the backup.
- Then the first heartbeat of each node starts the idle clocks of that
  node's peers again (`vpn_peers.last_used_at`), because its previous
  stored heartbeat is more than 5 minutes old.
- The gateway logs this once per node (`idle clocks restarted: the node
  could not report handshakes`, `cause=heartbeats_stopped`, with the gap
  and the number of peers) and counts it in
  `routevpn_node_events_total{event="idle_clocks_restarted"}`. Check that
  each node with peers logged it once.

Every peer that is live in the restored data is then kept for at least one
more `VPN_PEER_IDLE_TTL`. No manual step is needed; do not edit
`last_used_at`.

**Peers removed as idle after the restore point come back as `active`.**
They are in the restored database, their clocks restart with all others,
and the Core keeps them for at least one more TTL. Their node removed them
when they were swept, and reconciliation does not put them back while the
Agent holds its tombstone for them (30 days from the removal): it skips a
desired peer whose generation is not above the tombstone
([command reference](../grpc/command-reference.md)). Until then such a
customer's configuration does not work although the dashboard shows the
device as connected, and connecting again returns the same peer.
- Who: the peers swept between the restore point and the moment the worker
  stopped. After a point-in-time recovery to the end of the WAL that is a
  few minutes of sweeps; after a restore from a day-old dump, a day.
- The Core cannot list them. The Agent's log counts them at every
  reconciliation (`reconciled`, with `tombstoned=N`).
- A connection works again once it is replaced. The customer can choose
  another region, rotate the device's key, or remove the device and add it
  again; staff can revoke the peer
  (`POST /api/v1/admin/peers/{peerID}/revoke`). The next connect makes a
  new one. Nothing repairs them all at once
  ([known limitations](../roadmap/known-limitations.md)).

The above holds for a restore that goes back more than 5 minutes.

- If it goes back more than 90 seconds but less than 5 minutes, the sweep
  at worker start revokes nothing: it skips each node until that node has
  a fresh heartbeat and an open stream again. No idle clock restarts,
  though. Handshakes reported in the lost minutes are gone, so a peer whose
  only use in the TTL fell in them can be revoked once its node reports
  again, unless the device connects first.
- If it goes back less than 90 seconds, the stored heartbeats and stream
  confirmations still count as fresh when the worker starts, so the sweep
  at worker start runs as usual and can revoke idle peers at once. No clock
  restarts, and the same few seconds of handshakes are lost.

## Testing

Restore the latest backup into a scratch environment at least monthly.
Record the duration (RTO evidence) and the result.

**Drilled on 2026-11-27** (Phase 7), on the single-host compose stack, with
data from the e2e and load tests: 409 users, 403 devices, 201 peers, 2 863
audit records and 2 880 usage-ledger rows. The backups were taken live
while the worker was running.

| Step | Result |
|---|---|
| Backups | Plain and age-encrypted, 1.27 MB each, 0–1 s; snapshot row counts recorded |
| Host loss: the whole stack and **all volumes deleted**, then `compose up postgres valkey` and `restore.sh` of the encrypted backup | **28.6 s** until every service was healthy. Audit chain intact (2 863 records); row counts matched. A fingerprint matched exactly: last audit hash, a hash over all users, total usage bytes. A load-test customer could sign in through Nginx. The services connected as the application role, and PUBLIC had no CONNECT. |
| Same-cluster restore over a running stack (plain backup) | 23 s; checksum, counts and audit chain verified; databases swapped |
| Tampered backup (one byte appended) | Refused at the checksum step; the running stack was untouched |

**Repeated on 2026-11-27 with the final scripts**, after the security
review. The stack was fresh, holding the data of the e2e suite and a load
run: 209 users, 201 peers, 1 840 audit records and 2 880 usage-ledger
rows.

| Step | Result |
|---|---|
| Two backups started in the same second | Found a bug: they shared a name, and the second overwrote the first's metadata. Fixed: names are reserved atomically, and the second run refuses, leaving the first intact (4 trials). |
| Restore failing before the swap (metadata row count altered) | Refused at the count check ("users has 209 rows, the backup had 1"). The services were started again, and the database fingerprint was unchanged. |
| Same-cluster restore (plain) | **23 s**; counts, swap and audit chain (1 840 records) verified; fingerprint identical |
| Host loss (all containers and volumes deleted; encrypted backup) | **31 s** from deletion until every service was healthy. Fingerprint identical; a load-test customer signed in through Nginx (200). The 26 service connections use `routevpn_app_user`; PUBLIC has no CONNECT and the application role no TEMPORARY. |

These times are for a small database on one host. Larger databases scale
roughly with the dump size; repeat the drill with production-sized data.

**Test restore, run on 2026-12-19** on the development stack (198 users,
1 281 audit records), with `restore.sh --verify` of a plain dump made at
schema version 45 by an image at version 46:

| Step | Result |
|---|---|
| Test restore | **5 s**. Row counts matched; the copy was migrated from 45 to 46; audit chain intact (1 281 records); `routevpn_verify` dropped. The running containers were unchanged. |
| Altered metadata (a row count) | Refused at the count check; no result written; `routevpn_verify` dropped |
| From the dashboard | Queued with password and authenticator code; the runner's part was done by hand (the runner itself needs the host's TOTP key file, not used on the development machine); the result and "Last test restore" shown in both languages, on desktop and phone. `tests/backups` covers the whole path with the runner, from an off-host copy, in CI (not run on the development machine). |

**Point-in-time recovery, drilled on 2026-11-28** (Phase 8), on the compose
stack (`archive_timeout` 60 s for the drill):

| Step | Result |
|---|---|
| Full backup, write marker A, incremental backup, write marker B, note the time T, write marker C | Backups 52–58 MB in 0–1 s, verified with `pg_verifybackup` |
| `pitr-restore.sh --target-time T` | **28 s**. Chain full + incremental combined; recovered to timeline 2; markers A and B present, C absent; stack healthy; recovery settings reset |
| Archiving after the restore | Continued on the new timeline (`00000002.history` archived); a new full backup succeeded |
| A target before every backup, or in the future | Refused; the running stack was untouched |
| Archive failure (archive directory made unwritable) | `pg_stat_archiver` failures rose and the metrics showed them; archiving recovered once fixed |
| Two backups started in the same second | One succeeded, the other refused (names reserved atomically) |
| `pitr-prune.sh --keep-full 1` | Older chains removed; the WAL archive went from 23 to 8 segments; timeline history files kept |
| Review fixes, inside the HA topology: a restore to a time with a later backup taken from the standby | 35 s; the 40 writes before the target kept, the 24 after it absent; the standby's backup recorded on the primary and moved to `superseded-<ts>`; standby rebuilt |
| A corrupt WAL file in the archive | `restore-wal.sh` exits 126 (fatal to recovery) with no partial file left; a missing file still exits 1 |
| Rebuilding the data directory fails (a backup made unreadable) | The previous data directory was put back, the stack started again, the audit log unchanged (same rows, same newest id), the fenced standby unmarked and streaming |
| `--latest` inside the HA topology, with writes after the base backup | **35 s**; all 60 acknowledged writes present; the other node rebuilt as standby; audit chain (2 449 records) verified |

The **RPO is `archive_timeout`** (5 minutes by default), as long as the
archive survives. For the loss of the host it is about 10 minutes with the
[off-host copies](#off-host-copies) (archive, then copy).
