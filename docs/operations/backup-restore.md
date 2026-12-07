# Backup and Restore

**What to back up:** PostgreSQL only. It holds all business state, including
the job queue. Valkey holds nothing that needs a backup (by design). Also
keep, separately and encrypted: `.env` and secret files, TLS material, and
the node PKI: the issuing CA certificate and key and the gateway certificate
(`${SECRETS_DIR}/pki`), plus the offline root CA key in its own offline
storage ([pki.md](pki.md)). Losing the root key means a new hierarchy and
re-enrolling every node; losing the issuing key means a new intermediate
(existing node certificates keep working until renewal).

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
- Retention: 7 daily, 4 weekly and 12 monthly (adjust to legal
  requirements).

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
- re-apply revocations made after the target time.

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
- As root, from the checkout in `/opt/routevpn`. For another path, add a
  drop-in: `systemctl edit routevpn-backup.service`, then
  `[Service]` and `WorkingDirectory=<path>` (for each service).
- With the settings from `/etc/routevpn/backup.env`, if it exists:
  `COMPOSE_PROJECT_NAME`, `COMPOSE_FILES` (the arguments `docker compose`
  needs before its command: the production env file and override, the HA
  overlay), `BACKUP_AGE_RECIPIENT`. Make it readable by root only.
- One at a time: each service takes the lock
  `/run/lock/routevpn-backup.lock` (`flock`), so a job that starts while
  another runs waits for it. A slow full backup therefore cannot overlap
  the prune.
- A run missed while the host was down starts after the next boot
  (`Persistent=true`), up to 5 minutes late (`RandomizedDelaySec`).

Installation:

```bash
install -m 0644 deployments/systemd/routevpn-*.service deployments/systemd/routevpn-*.timer /etc/systemd/system/
install -d -m 0700 /etc/routevpn
# The same files the deployment uses (deployment.md), so that the scripts'
# docker compose calls see the production configuration:
cat > /etc/routevpn/backup.env <<'ENV'
COMPOSE_FILES="--env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml"
BACKUP_AGE_RECIPIENT=age1...
ENV
chmod 600 /etc/routevpn/backup.env
systemctl daemon-reload
systemctl start routevpn-pitr-full.service   # the first full backup now: incrementals need one
systemctl enable --now routevpn-pitr-full.timer routevpn-pitr-incremental.timer \
  routevpn-pitr-prune.timer routevpn-backup.timer
systemctl list-timers 'routevpn-*'
```

Each run's output is in the journal (`journalctl -u routevpn-backup`). A
failed run leaves the service failed (`systemctl --failed`). The
`RouteVPNBackupStale` alert fires when no base backup was recorded for 26
hours ([monitoring.md](monitoring.md)), whatever the reason.

**Tested:** the units pass `systemd-analyze verify`. Their commands, with
the same `flock` wrapper, ran against a Compose stack: a full and an
incremental backup started together ran one after the other, and the
incremental was taken from that full backup; then the prune and a logical
backup. The timers themselves have not run on a host with systemd as
PID 1.

The two off-host timers need `/etc/routevpn/offsite.env` first: see
[Off-host copies](#off-host-copies).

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

**Add-only.** The script never overwrites or deletes an object (`rclone
copy --immutable`). Retention is the bucket's job; see below.

**Layout** under `OFFSITE_S3_PREFIX`:

| Object | What |
|---|---|
| `pitr/wal/<segment>.zst.age` | one archived WAL file (also `.history` and `.backup` files) |
| `pitr/base/<id>.tar.age` | one base backup: its directory and metadata |
| `pitr/base/<id>.json` | its metadata plus `archive_sha256`, the SHA-256 of the `.tar.age`. Written last: a backup without it is incomplete and is copied again on the next run. |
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
| `OFFSITE_STATE_DIR` | `/var/lib/routevpn/offsite` | The names of the WAL files already copied (rebuilt from the bucket when missing) |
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
- Keep the age **identity** (private key) off this host, for example in a
  password manager and offline. The host holds only the recipient.

**Installation**, after the backup timers
([scheduling with systemd](#scheduling-with-systemd)):

```bash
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
systemctl start routevpn-offsite.service      # the first copy now; check its journal
systemctl enable --now routevpn-offsite-wal.timer routevpn-offsite.timer
```

How the units run:
- `routevpn-offsite-wal` takes the lock `/run/lock/routevpn-offsite.lock`
  only, so it does not wait behind a long base backup.
- `routevpn-offsite` takes the backup lock and then the off-host lock: a
  prune cannot remove a base backup while it is copied, and two copies
  never run together.

**Monitoring.** Each run is recorded in `backup_runs`: kind `offsite_wal`
(one row per hour, moved forward by every run) and `offsite` (one per daily
run). Two alerts watch them ([monitoring.md](monitoring.md)):
- `RouteVPNOffsiteWALStale`: no successful WAL copy for 30 minutes;
- `RouteVPNOffsiteBackupStale`: no daily copy for 26 hours. A deployment
  that never set up off-host copies fires too.

**RPO for the loss of the host:** the WAL is archived after at most
`archive_timeout` (5 minutes) and copied within the next 5 minutes, so
about **10 minutes**.

### Restoring from the off-host copies

On a new host (the [host rebuild runbook](disaster-recovery.md#host-rebuild-runbook)),
with `/etc/routevpn` restored and **nothing started yet**:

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
- checks each base backup against `archive_sha256`, refuses archives with
  paths outside the backup's own directory or with links, and decrypts it
  into `/archive/base`;
- decrypts the WAL into `/archive/wal`. Plaintext WAL is written to the
  private staging directory (mode 700) on the way, and removed at the end.
- PostgreSQL need not be running. **Fetch before starting it:** a new,
  empty cluster would archive its own WAL under the same names (the
  archive refuses to overwrite them, but the fetch then skips the ones it
  finds).

**Integrity, not authenticity**, as for local backups: anyone who can
write to the bucket can replace an object and its checksum together. Object
lock and write-only credentials on the database host are the defence.

**Tested** by the `backups` CI workflow on every change to the scripts, on
the compose stack with an S3-compatible server (Versity Gateway): a
write A, a full backup, an encrypted dump and `offsite-copy.sh all` (twice:
the second run copies nothing); a write B and `offsite-copy.sh wal`; a
write C. Every object in the bucket is checked to be age-encrypted
(metadata aside). Then **every container and volume is deleted**,
`offsite-fetch.sh logical` gets back the identical dump, and
`offsite-fetch.sh pitr` with `pitr-restore.sh --latest` recovers A and B
(C was written after the last copy and is lost, as expected). It is not
tested against a cloud provider in CI.

## Restore: `scripts/restore.sh`

```bash
AGE_IDENTITY_FILE=/secure/age.key scripts/restore.sh /var/backups/routevpn/routevpn-<UTC>.dump.age
```

The script:
1. **Checks the file** against the metadata's SHA-256. A modified file is
   refused before anything is touched.
2. **Asks for confirmation**: type the database name, or pass `--yes`.
3. **Stops the services.** It stops api, worker, nodegw and nginx, and
   starts PostgreSQL if needed.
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
backup time are live again in the restored database, and reconciliation
would put their peers back on the nodes. Before re-enabling nodes:
- re-apply those changes from the audit log and the application logs;
- disable nodes, or keep the API closed, until that is done.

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
