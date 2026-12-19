# ADR-0042: Backups and restores from the dashboard, carried out by a runner on the database host

- **Status:** Accepted
- **Date:** 2026-12-17

## Context

Backups are scripts on the database host (`scripts/backup.sh`,
`pitr-backup.sh`, `offsite-copy.sh`, `restore.sh`, `pitr-restore.sh`,
[backup-restore.md](../../operations/backup-restore.md)). systemd timers
run them, configured through files in `/etc/routevpn`. A restore means a
root shell on the host. The off-host copy goes to one S3 bucket, set in
`/etc/routevpn/offsite.env`.

The product decided (2026-12-17) that everything for backup and restore is
managed from the admin dashboard. That includes the schedule, starting a
backup, off-host destinations, and restoring. Destinations must cover
Cloudflare R2 and RouteS3, our own S3 service, which runs Garage. Their
credentials are entered in the dashboard. Admins and superadmins may
restore.

The API containers cannot do this themselves. They run unprivileged,
without the Docker socket, and a restore stops them (ADR-0001, ADR-0022).
The host scripts need root, Docker and the archive volume.

## Decision

**The API queues, a runner on the host carries out.** The admin API writes
operations to `backup_operations` (migration 00043). It never runs
anything. `scripts/backup-runner.sh` takes them one at a time, oldest
first, with `FOR UPDATE SKIP LOCKED`. It runs as the systemd service
`routevpn-backup-runner.service` (root, on the database host), and its
timer starts it again whenever it is not running. The runner connects as
the database owner through `docker compose exec`, like the other backup
scripts.

The runner runs only the existing scripts, and only for these operation
kinds:

- logical dump, full base backup, incremental base backup;
- copy to the destinations;
- connection test and listing of a destination;
- logical restore and point-in-time restore.

**Nothing from the database becomes a command.** The runner matches every
value against a fixed pattern before it uses it:

- kinds, UUIDs, dump names `routevpn-YYYYMMDDTHHMMSSZ`, times;
- endpoint, bucket, prefix, region and key ID.

The API applies the same patterns. Anything else is refused and the
operation fails.

**Secrets are sealed in the database and handed over as files.**

- A destination's secret access key is sealed with AES-256-GCM under a key
  derived (HKDF, label `routevpn backup secrets v1`) from
  `AUTH_TOTP_ENCRYPTION_KEY`. The additional data binds it to its row.
- A restore's age identity is sealed the same way onto its operation and
  wiped when the operation ends or is cancelled.
- `admin backup-runner secrets` (cmd/admin) holds the key and writes the
  plain values as 0600 files into a directory of the runner's tmpfs
  (`RuntimeDirectory`). The runner mounts the key into that one-off
  container explicitly; the admin service is not given it otherwise.
- The runner takes only regular files from there, reads the `.env` file
  line by line against its patterns (it never sources it), and removes the
  directory when the operation ends.
- The key appears on no command line and in no log. The API returns a
  destination without its secret, and `admin rotate-totp-key` re-seals
  both kinds of value.

**Destinations.** Up to 8 S3-compatible destinations, kept in
`backup_destinations`:

- `cloudflare_r2`: rclone provider Cloudflare, https only;
- `garage` and `s3`: rclone provider Other, path-style.

Every enabled destination receives every copy. Each keeps its own record
of the WAL it holds (`/var/lib/routevpn/offsite/dest-<id>`), and its runs
are recorded in `backup_runs.destination_id`. The legacy
`/etc/routevpn/offsite.env` and its timers keep working unchanged, next to
these.

**A restore**

1. **Checks before anything is queued.** `backups:restore` is required
   (superadmin and admin), and so are:
   - a reason;
   - the database's name, typed;
   - the account's password and a fresh authenticator code
     (`auth.ConfirmStaffAction`: an authenticator code only, never a
     recovery code, each code once);
   - the age identity when the backup is encrypted.

   The runner must be online, no other restore may be waiting, and the
   chosen backup must be on the host or at the destination.
2. **On the host, the runner:**
   1. takes a logical dump of the current database (a failure stops the
      restore);
   2. fetches the backup from the destination if it is there;
   3. saves the operation's record;
   4. runs `restore.sh` or `pitr-restore.sh` with `RESTORE_KEEP_EDGE=1`.
      nginx keeps serving the dashboard while the API is stopped, and the
      replaced database is kept (`routevpn_pre_restore_<time>`).
3. **Afterwards**, `admin backup-runner restore-finished`:
   - writes the operation into the restored database;
   - fails the operations the old database still held as queued or
     running;
   - audits `backups.restore_finished`;
   - e-mails every active superadmin and the requester.

   The runner then writes back the outcome of operations it finished that
   the restored database holds as running (above all, the dump that was
   restored).

**The schedule.** `backup_settings` holds the times, the full-backup day,
retention, and the WAL copy interval. The runner applies it as systemd
drop-ins (`50-dashboard.conf`) to the existing backup timers and
services, and reports which version it applied. It also:

- copies WAL to the dashboard's destinations every few minutes;
- queues the daily off-host copy as an operation.

**What the dashboard cannot change.** The age recipient stays in
`/etc/routevpn/backup.env` and is shown read-only. Whoever can change the
recipient can make every later backup readable to them. So can whoever
controls the dashboard, but the private key would then be needed only
once.

**Visibility.**

- The runner reports a heartbeat every 15 s, together with what is on the
  host (dumps, base backups, free space).
- The worker exports
  `routevpn_backup_runner_heartbeat_timestamp_seconds` and
  `routevpn_backup_destination_last_success_timestamp_seconds{destination,kind}`.
- Three alerts watch them: RouteVPNBackupRunnerDown,
  RouteVPNBackupDestinationStale and RouteVPNBackupDestinationWALStale.

## Consequences

- Operators manage backups from the dashboard, phone included, without a
  shell. The host scripts stay the one implementation, and the CLI way
  still works.
- The dashboard can now cause root actions on the database host, within
  the fixed set above. A compromised admin account with its password and
  authenticator can:
  - restore an older database: data loss, but the replaced database is
    kept and a dump is taken first;
  - point copies at a bucket of its choosing. The copies are encrypted to
    the host's recipient, so they cannot be read without its key.

  Every such action is audited and a restore is e-mailed to every
  superadmin (`docs/security/threat-model.md`).
- `AUTH_TOTP_ENCRYPTION_KEY` now also protects the destinations' keys.
  Losing it means entering the destinations' secret keys again.
- While a restore runs the API is down. The dashboard waits for it rather
  than fail, and a refresh that meets a stopped API keeps the session.
  Live progress of the restore itself is not shown until the API is back
  (known limitation).
- The restore's "requested" e-mail is queued in the database that is about
  to be replaced. It is lost if the worker has not sent it before the
  swap. The "restored" or "failed" e-mail always goes out.
- The runner restarts by itself when a deploy moves
  `/opt/routevpn/current`.

## Alternatives considered

- **Run the scripts from the API or worker container** (Docker socket
  mounted): it gives every API bug root on the host and breaks the
  unprivileged containers of ADR-0022. Rejected.
- **An HTTP agent on the host that the API calls**: a new listening
  service, with its own authentication and TLS, for what a queue in the
  database already provides, and it cannot answer while the database it
  restores is away. Rejected in favour of the runner polling the database.
- **One destination, edited in the dashboard**: the product asked for R2
  and RouteS3 together. Several destinations, each with its own WAL
  record, cost little more.
- **Secrets in host files only** (as `offsite.env`): the product asked for
  credentials to be entered in the dashboard. They are sealed like the
  TOTP secrets and device keys, under the same key.
- **The age identity kept on the host for restores**: a key that can read
  every backup would sit next to them. It is pasted for each restore and
  wiped afterwards.

## Amendment (2026-12-19): test restores

Nothing showed that a backup could be restored until someone restored it,
and the drills in [backup-restore.md](../../operations/backup-restore.md#testing)
were by hand. The owner chose a test restore from the dashboard, for
logical dumps first, with a monthly alert rather than a schedule:

- **A ninth operation kind, `verify_logical`** (migration 00046). The
  runner restores one dump, local or fetched from a destination, into a
  scratch database `routevpn_verify` beside the database, compares the row
  counts, runs `migrate` and `admin audit-verify` against it and drops it
  (`scripts/restore.sh --verify`). The database and the services are not
  touched, so the API stays up.
- **The same gate as a restore.** The whole database is decrypted on the
  host: `backups:restore`, the password and a fresh authenticator code,
  the age identity sealed in the row and wiped when the runner takes it.
  No reason or database name, since nothing is replaced. One test restore
  waits or runs at a time (`backup_operations_one_verify`); it does not
  block a restore, and the runner runs one operation at a time anyway.
- **Not scheduled.** The age identity is not kept on the host (see
  "Alternatives considered"), so the runner cannot open an encrypted dump
  by itself. Instead `routevpn_backup_verify_last_success_timestamp_seconds`
  and `RouteVPNBackupVerifyStale` (35 days, counted from the first dump
  until the first test restore) remind the operator.
- **Point-in-time chains are not test-restored** yet: replaying them needs
  a second PostgreSQL instance (known limitation).
