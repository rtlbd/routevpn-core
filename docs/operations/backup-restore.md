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

## Point-in-time recovery (recommended for production)

Use WAL archiving with a tool such as pgBackRest or WAL-G against object
storage, or a managed PostgreSQL service with PITR. Targets: **RPO ≤ 5 min,
RTO ≤ 1 h** (to be validated in Phase 7).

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
**PITR (WAL archiving) has not been set up or drilled**, so the 5-minute
RPO is not demonstrated: with daily dumps, the RPO is up to a day.
