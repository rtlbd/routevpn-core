<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: backups and restores

Backups, off-host destinations, the backup runner, the schedule and restores (ADR-0042).

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/backups` | [Backups, off-host destinations, the backup runner and recent operations](#backups-off-host-destinations-the-backup-runner-and-recent-operations) |
| `GET` | `/api/v1/admin/backups/operations` | [Backup and restore operations](#backup-and-restore-operations) |
| `POST` | `/api/v1/admin/backups/operations` | [Start a backup, an off-host copy, or a test or listing of a destination](#start-a-backup-an-off-host-copy-or-a-test-or-listing-of-a-destination) |
| `GET` | `/api/v1/admin/backups/operations/{operationID}` | [One backup or restore operation](#one-backup-or-restore-operation) |
| `POST` | `/api/v1/admin/backups/operations/{operationID}/cancel` | [Cancel a queued operation](#cancel-a-queued-operation) |
| `POST` | `/api/v1/admin/backups/restores` | [Restore the database from a backup](#restore-the-database-from-a-backup) |
| `POST` | `/api/v1/admin/backups/verifications` | [Test-restore a dump without touching the database](#test-restore-a-dump-without-touching-the-database) |
| `POST` | `/api/v1/admin/backups/destinations` | [Add an off-host destination](#add-an-off-host-destination) |
| `PUT` | `/api/v1/admin/backups/destinations/{destinationID}` | [Change an off-host destination](#change-an-off-host-destination) |
| `DELETE` | `/api/v1/admin/backups/destinations/{destinationID}` | [Remove an off-host destination](#remove-an-off-host-destination) |
| `PUT` | `/api/v1/admin/backups/settings` | [Change the backup schedule and retention](#change-the-backup-schedule-and-retention) |

## Backups, off-host destinations, the backup runner and recent operations

`GET /api/v1/admin/backups`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:read` |
| Operation ID | `adminBackupOverview` |

Permission: `backups:read` (ADR-0042). The state of WAL archiving and
the newest recorded backup of each kind (as the backup alerts see
them), what the backup runner on the database host last reported (its
heartbeat, the dumps and base backups on the host), the schedule and
retention, the off-host destinations (never their secret key) and the
ten newest operations. `runner` is `null` until the runner has run
once; `runner.online` is false when it has not reported for two
minutes, and then no operation can be started. `database` is the
name a restore must be confirmed with.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/backups" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The backups page.

```json
{
  "data": {
    "database": "routevpn",
    "archive": {
      "archiving": false,
      "last_archive_at": "2026-12-11T09:28:41Z",
      "last_failure_at": "2026-12-11T09:28:41Z",
      "failures": 1,
      "last_backup_at": {
        "example": "2026-12-11T09:30:00Z"
      }
    },
    "runner": {
      "online": false,
      "heartbeat_at": "2026-12-11T09:30:00Z",
      "started_at": "2026-12-11T09:30:00Z",
      "hostname": "db-1",
      "version": "1",
      "age_recipient": "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p",
      "settings_version": 1,
      "settings_error": null,
      "inventory": {
        "logical": [
          {
            "name": "routevpn-20261216T034500Z",
            "bytes": 52428800,
            "encrypted": false,
            "modified_at": "2026-12-11T09:30:00Z"
          }
        ],
        "base": [
          {
            "id": "20261213T023000Z-full",
            "kind": "full",
            "modified_at": "2026-12-11T09:30:00Z"
          }
        ],
        "backup_dir_free_bytes": 10737418240,
        "archive_free_bytes": 10737418240
      }
    },
    "settings": {
      "logical_keep_days": 14,
      "pitr_keep_full": 2,
      "full_weekday": 0,
      "pitr_time": "02:30",
      "prune_time": "03:15",
      "logical_time": "03:45",
      "offsite_time": "04:15",
      "offsite_wal_minutes": 5,
      "version": 1,
      "updated_at": "2026-12-11T09:30:00Z",
      "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
    },
    "destinations": [
      {
        "id": "01932ad4-fbc6-7f88-814a-08c767b8b4e7",
        "name": "RouteS3",
        "provider": "cloudflare_r2",
        "endpoint": "https://s3.example.net",
        "bucket": "routevpn-backups",
        "prefix": "routevpn",
        "region": "garage",
        "access_key_id": "GK31c2f218a2e44f485b94239e",
        "enabled": false,
        "version": 1,
        "created_at": "2026-12-11T09:30:00Z",
        "updated_at": "2026-12-11T09:30:00Z",
        "last_copy_at": "2026-12-11T09:28:41Z",
        "last_wal_copy_at": "2026-12-11T09:28:41Z"
      }
    ],
    "active": {
      "id": "01931771-a2f0-7833-8810-eef0bfea0784",
      "kind": "backup_logical",
      "params": {
        "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
        "source": "local",
        "dump": "routevpn-20261216T034500Z",
        "target": "latest",
        "target_time": "2026-12-11T09:30:00Z",
        "pre_backup": false
      },
      "status": "queued",
      "step": "fetching from the destination",
      "log_tail": "example log tail",
      "result": {},
      "error": null,
      "reason": "Requested by the account holder",
      "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
      "requested_by_email": "customer@example.com",
      "created_at": "2026-12-11T09:30:00Z",
      "started_at": "2026-12-11T09:30:00Z",
      "finished_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
    },
    "recent": [
      {
        "id": "01931771-a2f0-7833-8810-eef0bfea0784",
        "kind": "backup_logical",
        "params": {
          "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
          "source": "local",
          "dump": "routevpn-20261216T034500Z",
          "target": "latest",
          "target_time": "2026-12-11T09:30:00Z",
          "pre_backup": false
        },
        "status": "queued",
        "step": "fetching from the destination",
        "log_tail": "example log tail",
        "result": {},
        "error": null,
        "reason": "Requested by the account holder",
        "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
        "requested_by_email": "customer@example.com",
        "created_at": "2026-12-11T09:30:00Z",
        "started_at": "2026-12-11T09:30:00Z",
        "finished_at": "2026-12-11T09:30:00Z",
        "updated_at": "2026-12-11T09:30:00Z"
      }
    ],
    "last_verified": {
      "id": "01931771-a2f0-7833-8810-eef0bfea0784",
      "kind": "backup_logical",
      "params": {
        "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
        "source": "local",
        "dump": "routevpn-20261216T034500Z",
        "target": "latest",
        "target_time": "2026-12-11T09:30:00Z",
        "pre_backup": false
      },
      "status": "queued",
      "step": "fetching from the destination",
      "log_tail": "example log tail",
      "result": {},
      "error": null,
      "reason": "Requested by the account holder",
      "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
      "requested_by_email": "customer@example.com",
      "created_at": "2026-12-11T09:30:00Z",
      "started_at": "2026-12-11T09:30:00Z",
      "finished_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
    }
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Backup and restore operations

`GET /api/v1/admin/backups/operations`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:read` |
| Operation ID | `adminListBackupOperations` |

Permission: `backups:read`. Newest first; `before` is the last ID of the previous page.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `before` | query | string (uuid) | no | Keyset cursor, the last ID of the previous page. |
| `limit` | query | integer | no | Page size. |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/backups/operations" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): Operations.

```json
{
  "data": [
    {
      "id": "01931771-a2f0-7833-8810-eef0bfea0784",
      "kind": "backup_logical",
      "params": {
        "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
        "source": "local",
        "dump": "routevpn-20261216T034500Z",
        "target": "latest",
        "target_time": "2026-12-11T09:30:00Z",
        "pre_backup": false
      },
      "status": "queued",
      "step": "fetching from the destination",
      "log_tail": "example log tail",
      "result": {},
      "error": null,
      "reason": "Requested by the account holder",
      "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
      "requested_by_email": "customer@example.com",
      "created_at": "2026-12-11T09:30:00Z",
      "started_at": "2026-12-11T09:30:00Z",
      "finished_at": "2026-12-11T09:30:00Z",
      "updated_at": "2026-12-11T09:30:00Z"
    }
  ],
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Start a backup, an off-host copy, or a test or listing of a destination

`POST /api/v1/admin/backups/operations`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:manage` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminStartBackupOperation` |

Permission: `backups:manage`. Queues the operation for the backup
runner, which runs one operation at a time with the backup scripts
(`backup_logical`: scripts/backup.sh; `backup_full` and
`backup_incremental`: scripts/pitr-backup.sh; `offsite_copy`:
scripts/offsite-copy.sh to `destination_id`, or to every enabled
destination when it is omitted; `destination_test`: writes a small
object to the destination; `destination_list`: lists the backups in
it, into `result`). `destination_id` is required for a test or a
listing. `409` when the runner is not running. Audited as
`backups.operation_queued`. Accepts `Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `kind` | enum: `backup_logical`, `backup_full`, `backup_incremental`, `offsite_copy`, `destination_test`, `destination_list` | yes |  |
| `destination_id` | string (uuid) | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/backups/operations" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "kind": "backup_logical",
  "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e"
}'
```

### Example response

`202 Accepted` (`application/json`): A backup or restore operation.

```json
{
  "data": {
    "id": "01931771-a2f0-7833-8810-eef0bfea0784",
    "kind": "backup_logical",
    "params": {
      "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
      "source": "local",
      "dump": "routevpn-20261216T034500Z",
      "target": "latest",
      "target_time": "2026-12-11T09:30:00Z",
      "pre_backup": false
    },
    "status": "queued",
    "step": "fetching from the destination",
    "log_tail": "example log tail",
    "result": {},
    "error": null,
    "reason": "Requested by the account holder",
    "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
    "requested_by_email": "customer@example.com",
    "created_at": "2026-12-11T09:30:00Z",
    "started_at": "2026-12-11T09:30:00Z",
    "finished_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## One backup or restore operation

`GET /api/v1/admin/backups/operations/{operationID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:read` |
| Operation ID | `adminGetBackupOperation` |

Permission: `backups:read`. The operation with its step and the end of its log, for following it while it runs.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `operationID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/backups/operations/01936964-baa9-702a-8450-6a4e2118cd62" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): A backup or restore operation.

```json
{
  "data": {
    "id": "01931771-a2f0-7833-8810-eef0bfea0784",
    "kind": "backup_logical",
    "params": {
      "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
      "source": "local",
      "dump": "routevpn-20261216T034500Z",
      "target": "latest",
      "target_time": "2026-12-11T09:30:00Z",
      "pre_backup": false
    },
    "status": "queued",
    "step": "fetching from the destination",
    "log_tail": "example log tail",
    "result": {},
    "error": null,
    "reason": "Requested by the account holder",
    "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
    "requested_by_email": "customer@example.com",
    "created_at": "2026-12-11T09:30:00Z",
    "started_at": "2026-12-11T09:30:00Z",
    "finished_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Cancel a queued operation

`POST /api/v1/admin/backups/operations/{operationID}/cancel`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:read` |
| Operation ID | `adminCancelBackupOperation` |

Permission: `backups:manage`, or `backups:restore` for a restore (the
route needs `backups:read`; the service checks which). Only a
`queued` operation can be cancelled (`409` otherwise); a restore's
one-time identity is wiped with it. Audited as
`backups.operation_cancelled`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `operationID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/backups/operations/01936964-baa9-702a-8450-6a4e2118cd62/cancel" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): A backup or restore operation.

```json
{
  "data": {
    "id": "01931771-a2f0-7833-8810-eef0bfea0784",
    "kind": "backup_logical",
    "params": {
      "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
      "source": "local",
      "dump": "routevpn-20261216T034500Z",
      "target": "latest",
      "target_time": "2026-12-11T09:30:00Z",
      "pre_backup": false
    },
    "status": "queued",
    "step": "fetching from the destination",
    "log_tail": "example log tail",
    "result": {},
    "error": null,
    "reason": "Requested by the account holder",
    "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
    "requested_by_email": "customer@example.com",
    "created_at": "2026-12-11T09:30:00Z",
    "started_at": "2026-12-11T09:30:00Z",
    "finished_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Restore the database from a backup

`POST /api/v1/admin/backups/restores`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:restore` |
| Operation ID | `adminStartRestore` |

Permission: `backups:restore` (ADR-0042). Replaces the whole database:
everything written after the backup's point in time is lost, and the
service stops while the runner restores. Queued for the backup
runner, which first takes a logical backup of the current database,
keeps the database being replaced (renamed, or its data directory
moved aside) and starts the stack again.

- `method` `logical` restores the dump `dump` (as
  scripts/restore.sh); `pitr` replays the WAL archive to
  `target_time`, or to its end with `target` `latest` (as
  scripts/pitr-restore.sh).
- `source` `local` uses the backups on the database host (a dump
  must be in the runner's inventory); `destination` first fetches
  them from the off-host destination `destination_id`.
- `age_identity` (`AGE-SECRET-KEY-1...`, or `AGE-SECRET-KEY-PQ-1...` for a post-quantum key) opens encrypted backups:
  required for an off-host source and an encrypted dump. It is
  sealed, given to the runner once and wiped; it is never stored in
  clear, logged or returned.

The caller confirms with their `password`, a current authenticator
`code` (not a recovery code; it is used up), the name of the
database in `confirm_database` (`GET /admin/backups` gives it) and a
`reason`. Everything else is checked before the code is used. `401`
with `invalid_credentials` or `invalid_mfa_code` for a wrong password
or code (the access token stays valid); `409` when the runner is not
running or another restore is waiting or running. Audited as
`backups.restore_requested`; every superadmin and the caller are
e-mailed (`database_restore`) now and when the restore ends.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `method` | enum: `logical`, `pitr` | yes |  |
| `source` | enum: `local`, `destination` | yes |  |
| `destination_id` | string (uuid) | no |  |
| `dump` | string | no |  |
| `target` | enum: `latest`, `time` | no |  |
| `target_time` | string (date-time) | no | With `target` `time`: in the past; whole seconds. |
| `reason` | string | yes |  |
| `confirm_database` | string | yes |  |
| `password` | string (password) | yes |  |
| `code` | string | yes |  |
| `age_identity` | string (password) | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/backups/restores" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "method": "logical",
  "source": "local",
  "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
  "dump": "routevpn-20261216T034500Z",
  "target": "latest",
  "target_time": "2026-12-11T09:30:00Z",
  "reason": "Restore drill",
  "confirm_database": "routevpn",
  "password": "correct horse battery staple",
  "code": "123456",
  "age_identity": "AGE-SECRET-KEY-1EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEX"
}'
```

### Example response

`202 Accepted` (`application/json`): A backup or restore operation.

```json
{
  "data": {
    "id": "01931771-a2f0-7833-8810-eef0bfea0784",
    "kind": "backup_logical",
    "params": {
      "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
      "source": "local",
      "dump": "routevpn-20261216T034500Z",
      "target": "latest",
      "target_time": "2026-12-11T09:30:00Z",
      "pre_backup": false
    },
    "status": "queued",
    "step": "fetching from the destination",
    "log_tail": "example log tail",
    "result": {},
    "error": null,
    "reason": "Requested by the account holder",
    "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
    "requested_by_email": "customer@example.com",
    "created_at": "2026-12-11T09:30:00Z",
    "started_at": "2026-12-11T09:30:00Z",
    "finished_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Test-restore a dump without touching the database

`POST /api/v1/admin/backups/verifications`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:restore` |
| Operation ID | `adminStartVerify` |

Permission: `backups:restore` (migration 00046, ADR-0042). Proves that
the logical dump `dump` can be restored. The backup runner checks the
file against its metadata, restores it into a separate scratch
database (`routevpn_verify`) beside the database, compares the row
counts with the metadata, migrates the copy to the running release's
schema, verifies its audit chain and drops it
(`scripts/restore.sh --verify`). The database, the services and the
dashboard keep running; the host needs free space for a second copy
of the database, which the runner checks first.

- `source` `local` uses a dump on the database host (it must be in
  the runner's inventory); `destination` first fetches it from the
  off-host destination `destination_id`.
- `age_identity` (`AGE-SECRET-KEY-1...`, or `AGE-SECRET-KEY-PQ-1...`)
  opens an encrypted dump: required for an off-host source and an
  encrypted dump. It is sealed, given to the runner once and wiped;
  it is never stored in clear, logged or returned.

The whole database is decrypted on the host, so the caller confirms
with their `password` and a current authenticator `code` (not a
recovery code; it is used up), as for a restore. Everything else is
checked before the code is used. `401` with `invalid_credentials` or
`invalid_mfa_code` for a wrong password or code; `409` when the
runner is not running or another test restore is waiting or running.
Audited as `backups.verify_requested`. The operation's `result`
holds what was checked; `GET /admin/backups` gives the newest that
succeeded in `last_verified`.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `source` | enum: `local`, `destination` | yes |  |
| `destination_id` | string (uuid) | no |  |
| `dump` | string | yes |  |
| `password` | string (password) | yes |  |
| `code` | string | yes |  |
| `age_identity` | string (password) | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/backups/verifications" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "source": "local",
  "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
  "dump": "routevpn-20261216T034500Z",
  "password": "correct horse battery staple",
  "code": "123456",
  "age_identity": "AGE-SECRET-KEY-1EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEX"
}'
```

### Example response

`202 Accepted` (`application/json`): A backup or restore operation.

```json
{
  "data": {
    "id": "01931771-a2f0-7833-8810-eef0bfea0784",
    "kind": "backup_logical",
    "params": {
      "destination_id": "01930876-e35a-70ab-83f5-0a725bd7a49e",
      "source": "local",
      "dump": "routevpn-20261216T034500Z",
      "target": "latest",
      "target_time": "2026-12-11T09:30:00Z",
      "pre_backup": false
    },
    "status": "queued",
    "step": "fetching from the destination",
    "log_tail": "example log tail",
    "result": {},
    "error": null,
    "reason": "Requested by the account holder",
    "requested_by": "01935630-7eba-71e4-86ef-1cfc2babdd11",
    "requested_by_email": "customer@example.com",
    "created_at": "2026-12-11T09:30:00Z",
    "started_at": "2026-12-11T09:30:00Z",
    "finished_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | `unauthenticated` (missing or invalid access token), `invalid_credentials` (the password in the body is wrong) or `invalid_mfa_code` (the code in the body is wrong, or missing while two-factor authentication is enabled). The access token is still valid in the last two cases. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |
| `429 Too Many Requests` | Too many requests. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Add an off-host destination

`POST /api/v1/admin/backups/destinations`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:manage` |
| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |
| Operation ID | `adminCreateBackupDestination` |

Permission: `backups:manage`. An S3-compatible bucket the runner
copies the encrypted backups to: `cloudflare_r2`, `garage` (such as
our own RouteS3) or any other `s3`. At most 8. The secret access key
is sealed at rest and never returned; give the bucket's write
credentials (listing is needed for `destination_list` and restores).
`region` defaults to `auto` for R2, `garage` for Garage and
`us-east-1` otherwise; `prefix` to `routevpn`. Audited as
`backups.destination_created` (without the secret). Accepts
`Idempotency-Key`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `Idempotency-Key` | header | string | no | Client-generated unique key (UUID recommended, 8-200 printable ASCII characters) making a POST safe to retry. The first request runs and its response is stored for 24 hours, scoped to the caller, method and path; a repeat with the same body returns the stored response with `Idempotent-Replayed: true`. The same key with a different body, or while the first request is still running (or its outcome is unknown), returns 409 `conflict`. After a 5xx response a retry runs the request again if nothing was carried out. If it was carried out and its response was lost, the answer is 409 `already_done`: read the current state instead of sending the request with a new key. Only operations that list this parameter honour it. A key with spaces or other characters outside printable ASCII is rejected with 400 `invalid_request`. |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `provider` | enum: `cloudflare_r2`, `garage`, `s3` | yes |  |
| `endpoint` | string | yes | `http(s)://host[:port]`, without a path; `https` for R2. |
| `bucket` | string | yes |  |
| `prefix` | string | no | Key prefix in the bucket (default `routevpn`). |
| `region` | string | no |  |
| `access_key_id` | string | yes |  |
| `secret_access_key` | string (password) | no | Required when creating; omit to keep the stored key. Never returned. |
| `enabled` | boolean | no |  |

### Example request

```bash
curl -sS -X POST "$API/api/v1/admin/backups/destinations" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "RouteS3",
  "provider": "cloudflare_r2",
  "endpoint": "https://s3.example.net",
  "bucket": "routevpn-backups",
  "prefix": "routevpn",
  "region": "garage",
  "access_key_id": "GK31c2f218a2e44f485b94239e",
  "secret_access_key": "example-secret-key-0123456789",
  "enabled": true
}'
```

### Example response

`201 Created` (`application/json`): An off-host destination (never its secret key).

```json
{
  "data": {
    "id": "01932ad4-fbc6-7f88-814a-08c767b8b4e7",
    "name": "RouteS3",
    "provider": "cloudflare_r2",
    "endpoint": "https://s3.example.net",
    "bucket": "routevpn-backups",
    "prefix": "routevpn",
    "region": "garage",
    "access_key_id": "GK31c2f218a2e44f485b94239e",
    "enabled": false,
    "version": 1,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "last_copy_at": "2026-12-11T09:28:41Z",
    "last_wal_copy_at": "2026-12-11T09:28:41Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Change an off-host destination

`PUT /api/v1/admin/backups/destinations/{destinationID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:manage` |
| Operation ID | `adminUpdateBackupDestination` |

Permission: `backups:manage`. Replaces every field; omit
`secret_access_key` to keep the stored one. `base_version` is the
`version` the edit started from (`409` if it changed meanwhile).
Audited as `backups.destination_updated`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `destinationID` | path | string (uuid) | yes |  |

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes |  |
| `provider` | enum: `cloudflare_r2`, `garage`, `s3` | yes |  |
| `endpoint` | string | yes | `http(s)://host[:port]`, without a path; `https` for R2. |
| `bucket` | string | yes |  |
| `prefix` | string | no | Key prefix in the bucket (default `routevpn`). |
| `region` | string | no |  |
| `access_key_id` | string | yes |  |
| `secret_access_key` | string (password) | no | Required when creating; omit to keep the stored key. Never returned. |
| `enabled` | boolean | no |  |
| `base_version` | integer | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/backups/destinations/01930876-e35a-70ab-83f5-0a725bd7a49e" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "name": "RouteS3",
  "provider": "cloudflare_r2",
  "endpoint": "https://s3.example.net",
  "bucket": "routevpn-backups",
  "prefix": "routevpn",
  "region": "garage",
  "access_key_id": "GK31c2f218a2e44f485b94239e",
  "secret_access_key": "example-secret-key-0123456789",
  "enabled": true,
  "base_version": 1
}'
```

### Example response

`200 OK` (`application/json`): An off-host destination (never its secret key).

```json
{
  "data": {
    "id": "01932ad4-fbc6-7f88-814a-08c767b8b4e7",
    "name": "RouteS3",
    "provider": "cloudflare_r2",
    "endpoint": "https://s3.example.net",
    "bucket": "routevpn-backups",
    "prefix": "routevpn",
    "region": "garage",
    "access_key_id": "GK31c2f218a2e44f485b94239e",
    "enabled": false,
    "version": 1,
    "created_at": "2026-12-11T09:30:00Z",
    "updated_at": "2026-12-11T09:30:00Z",
    "last_copy_at": "2026-12-11T09:28:41Z",
    "last_wal_copy_at": "2026-12-11T09:28:41Z"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Remove an off-host destination

`DELETE /api/v1/admin/backups/destinations/{destinationID}`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:manage` |
| Operation ID | `adminDeleteBackupDestination` |

Permission: `backups:manage`. Nothing in the bucket is deleted; the
copies recorded for it stay in the catalogue. Audited as
`backups.destination_deleted`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `destinationID` | path | string (uuid) | yes |  |

### Example request

```bash
curl -sS -X DELETE "$API/api/v1/admin/backups/destinations/01930876-e35a-70ab-83f5-0a725bd7a49e" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`204 No Content`: Removed. No body.

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `404 Not Found` | Resource or route not found. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Change the backup schedule and retention

`PUT /api/v1/admin/backups/settings`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `backups:manage` |
| Operation ID | `adminSaveBackupSettings` |

Permission: `backups:manage`. Times are `HH:MM` in the database
host's time zone. The weekly full base backup runs on `full_weekday`
(0 = Sunday) at `pitr_time`, incremental ones on the other days; then
the base backup retention (`pitr_keep_full` full chains) at
`prune_time`, the logical dump at `logical_time` (dumps older than
`logical_keep_days` are removed), the daily off-host copy at
`offsite_time`, and the WAL copy every `offsite_wal_minutes`. The
runner applies them to the systemd timers within a minute
(`runner.settings_version`, `runner.settings_error`).
`base_version` is the `version` the edit started from (`409` if it
changed meanwhile). Audited as `backups.settings_changed`.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `base_version` | integer | yes |  |
| `logical_keep_days` | integer | yes |  |
| `pitr_keep_full` | integer | yes |  |
| `full_weekday` | integer | yes |  |
| `pitr_time` | string | yes |  |
| `prune_time` | string | yes |  |
| `logical_time` | string | yes |  |
| `offsite_time` | string | yes |  |
| `offsite_wal_minutes` | integer | yes |  |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/backups/settings" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "base_version": 1,
  "logical_keep_days": 14,
  "pitr_keep_full": 2,
  "full_weekday": 0,
  "pitr_time": "02:30",
  "prune_time": "03:15",
  "logical_time": "03:45",
  "offsite_time": "04:15",
  "offsite_wal_minutes": 5
}'
```

### Example response

`200 OK` (`application/json`): The saved settings.

```json
{
  "data": {
    "logical_keep_days": 14,
    "pitr_keep_full": 2,
    "full_weekday": 0,
    "pitr_time": "02:30",
    "prune_time": "03:15",
    "logical_time": "03:45",
    "offsite_time": "04:15",
    "offsite_wal_minutes": 5,
    "version": 1,
    "updated_at": "2026-12-11T09:30:00Z",
    "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
