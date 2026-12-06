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
- Copy them to a different failure domain, such as object storage with
  versioning and object lock.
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
Copy `/archive` continuously to another failure domain, such as object
storage with versioning. **This is not automated.** Without it, losing the
host loses the archive too, and the RPO falls back to the newest copied
logical backup.

**Schedule:**

| When | What |
|---|---|
| Sunday 02:30 | `scripts/pitr-backup.sh full` |
| Monday–Saturday 02:30 | `scripts/pitr-backup.sh incremental` |
| Daily 03:15 | `scripts/pitr-prune.sh --keep-full 2`, then copy `/archive` off the host |
| Daily 03:45 | `scripts/backup.sh` (logical, encrypted): a second, independent copy |

### Scheduling with systemd

`deployments/systemd/` holds a service and a timer for each line of the
schedule above, except the off-host copy:

| Timer | Runs |
|---|---|
| `routevpn-pitr-full.timer` | `scripts/pitr-backup.sh full`, Sundays at 02:30 |
| `routevpn-pitr-incremental.timer` | `scripts/pitr-backup.sh incremental`, Monday to Saturday at 02:30 |
| `routevpn-pitr-prune.timer` | `scripts/pitr-prune.sh --keep-full 2`, daily at 03:15 |
| `routevpn-backup.timer` | `scripts/backup.sh /var/backups/routevpn`, daily at 03:45 |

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

**The off-host copy is not included.** It depends on where the copies go
(object storage, another host), which this repository does not choose.
Add it as your own service, for example one started after the prune
(`ExecStartPost=` in a drop-in, or a timer at 03:30), and keep its
credentials out of this repository.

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
archive survives. That is demonstrated only on one host: off-host copying of
`/archive` is not automated.
