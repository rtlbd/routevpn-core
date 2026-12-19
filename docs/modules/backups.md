# Backups from the Dashboard

- **Status:** Implemented: the tables, the admin API, the backup runner on
  the database host and the dashboard page `/admin/backups`. The runner's
  end-to-end test runs in CI (`.github/workflows/backups.yml`) against an
  S3-compatible test server, not against R2 or Garage.
- **Code:** `internal/backups` (`Manager` for the API, `SecretBox` for the
  sealed secrets, the runner's side in `runner.go`), the handlers in
  `internal/app/api/v1/backup_handlers.go`, the runner's commands in
  `cmd/admin/backuprunner.go`, the runner itself in
  `scripts/backup-runner.sh` with `deployments/systemd/routevpn-backup-runner.*`,
  and the page in `web/src/pages/admin/Backups.tsx` and
  `web/src/pages/admin/backups/`.
- **Design:**
  [ADR-0042](../architecture/architecture-decisions/0042-backups-from-the-dashboard.md).
- **Operation:**
  [backup-restore.md](../operations/backup-restore.md#the-dashboard).
- **Purpose:** Administrators see the backups, start them, manage the
  off-host destinations (Cloudflare R2, our Garage "RouteS3", any S3),
  set the schedule and restore the database, without a shell on the host.

## How it works

The API never runs a script. It validates a request, checks the permission,
and inserts a row into `backup_operations` (with an audit entry in the same
transaction). The runner, a root service on the database host, polls the
database as its owner every 5 seconds, claims one queued operation
(`FOR UPDATE SKIP LOCKED`; one runs at a time), validates every value again
with fixed patterns, and runs the existing scripts (`backup.sh`,
`pitr-backup.sh`, `offsite-copy.sh`, `offsite-fetch.sh`, `restore.sh`,
`pitr-restore.sh`). It writes the step, the last lines of the output and the
result back to the row.

The runner also writes a heartbeat with what it sees on the host
(`backup_runner_state`), applies the schedule as systemd drop-ins, copies
WAL to every enabled destination and queues the daily copy.

## Data

| Table | What |
|---|---|
| `backup_destinations` | Up to 8 S3-compatible destinations; the secret key sealed |
| `backup_operations` | The runner's queue and the history of operations |
| `backup_runner_state` | One row: the runner's heartbeat and the host's backups |
| `backup_settings` | One row: the schedule and the retention |
| `backup_runs.destination_id` | The destination of an off-host copy |

Details: [schema reference, 00043](../database/schema-reference.md#00043_backup_management).

## API

All under `/api/v1/admin/backups` ([OpenAPI](../api/openapi.yaml)):

| Method and path | Permission | What |
|---|---|---|
| `GET /admin/backups` | `backups:read` | The page: archiving, newest backups, runner, schedule, destinations, recent operations, the database's name |
| `GET /admin/backups/operations`, `GET …/{operationID}` | `backups:read` | Operations, newest first; one with its log |
| `POST /admin/backups/operations` | `backups:manage` | Start `backup_logical`, `backup_full`, `backup_incremental`, `offsite_copy`, `destination_test` or `destination_list` |
| `POST /admin/backups/operations/{operationID}/cancel` | `backups:manage` (`backups:restore` for a restore or a test restore) | Cancel a queued operation |
| `POST /admin/backups/restores` | `backups:restore` | Queue a restore (step-up below) |
| `POST /admin/backups/verifications` | `backups:restore` | Queue a test restore of a dump (password and authenticator code) |
| `POST /admin/backups/destinations`, `PUT`/`DELETE …/{destinationID}` | `backups:manage` | Manage destinations; `version` guards against lost updates; the secret key is write-only |
| `PUT /admin/backups/settings` | `backups:manage` | The schedule and the retention, with `version` |

No operation can be started while the runner is offline (no heartbeat for
2 minutes): `409 conflict`.

## Restores

A restore needs `backups:restore`, a reason, the database's name, the
password and a current authenticator code (`auth.ConfirmStaffAction`: no
recovery code, the time step is consumed, 10 attempts per 15 minutes). An
encrypted backup also needs the age identity, which is sealed in the row and
wiped when the runner takes it. Only one restore can wait or run.

The runner takes a dump of the current database first, then restores with
`RESTORE_KEEP_EDGE=1` (nginx keeps serving), keeps the replaced database as
`routevpn_pre_restore_<UTC>`, and records the result in the restored
database (`admin backup-runner restore-finished`), with the outcomes of the
operations the restored database still shows as running. Every active
superadmin and the requester get the `database_restore` e-mail when the
restore is requested and when it ends.

## Test restores

`verify_logical` (migration 00046, ADR-0042 amendment) restores one dump,
from the host or a destination, into a scratch database `routevpn_verify`,
compares the row counts, migrates it, verifies its audit chain and drops it
(`scripts/restore.sh --verify`). Nothing else is touched. It needs
`backups:restore`, the password and a current authenticator code, and the
age identity for an encrypted dump; there is no reason or database name.
One waits or runs at a time (`ErrVerifyPending`, `409 conflict`). The
result (`dump`, `bytes`, `seconds`, `schema_version`, `migrated_to`,
`row_counts`, `audit_entries`) is the operation's; `GET /admin/backups`
returns the newest success as `last_verified`. Audited as
`backups.verify_requested`.

## Security

- The runner is the only thing that runs as root, and it accepts only the
  fixed operation kinds with validated parameters.
- Destination keys and a restore's identity are sealed with AES-256-GCM
  under HKDF(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn backup secrets v1`),
  bound to the table and the row, never returned or logged, and re-sealed
  by `admin rotate-totp-key`
  ([key-rotation.md](../operations/key-rotation.md)). The runner gets them
  for one operation through a one-off admin container, in its tmpfs.
- The age recipient is set only on the host.
- The application role cannot write the runner's state or delete
  operations.

Threat model: T61 and A23 in
[threat-model.md](../security/threat-model.md).

## Monitoring

`routevpn_backup_runner_heartbeat_timestamp_seconds`,
`routevpn_backup_destination_last_success_timestamp_seconds` and
`routevpn_backup_verify_last_success_timestamp_seconds`, with the alerts
`RouteVPNBackupRunnerDown`, `RouteVPNBackupDestinationStale`,
`RouteVPNBackupDestinationWALStale` and `RouteVPNBackupVerifyStale`
([monitoring.md](../operations/monitoring.md#alerts-and-first-response)).

## Tests

| Test | What |
|---|---|
| `internal/backups` (`manage_db_test.go`, `verify_db_test.go`, `backups_test.go`) | Validation, permissions, sealing, key rotation, the queue, test restores, metrics (PostgreSQL) |
| `internal/auth` `TestConfirmStaffAction` | The step-up |
| `internal/app/api` `TestBackupsHTTPFlow` | The API end to end, including forbidden and unauthenticated requests |
| `tests/backups` (tag `e2e`, `ROUTEVPN_BACKUPS_RUNNER_TEST=1`) | The real runner against the compose stack and an S3 test server: backups, copies, a test restore and a restore from a destination |
| `configs/prometheus/alerts_days_test.yml` | `RouteVPNBackupVerifyStale` (promtool, hourly evaluation) |
| `web/src/lib/backups.test.ts`, `web/src/pages/admin/backups/VerifyDialog.test.tsx`, `web/e2e/backups.spec.ts` | The page's logic and the test-restore dialog; the page on desktop and phone |

Limits: [known-limitations.md](../roadmap/known-limitations.md#operations).
