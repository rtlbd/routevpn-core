# Schema Reference

One section per migration, in order. Every migration added to `migrations/`
**must** add its section here in the same change.

---

## 00001_foundation

File: `migrations/00001_foundation.sql`

| Object | Kind | Description |
|---|---|---|
| `set_updated_at()` | trigger function (plpgsql) | Sets `NEW.updated_at := now()`. Attach as `BEFORE UPDATE … FOR EACH ROW`. |

Down: drops the function.

---

## 00002_background_jobs

File: `migrations/00002_background_jobs.sql`. Design: [ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md).

### `jobs`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `kind` | text | no | | `^[a-z][a-z0-9_.]{0,99}$`, e.g. `vpn.provision_peer` |
| `queue` | text | no | `'default'` | `^[a-z][a-z0-9_-]{0,62}$` |
| `payload` | jsonb | no | `'{}'` | Must be an object. ≤ 64 KiB as text. Never put secrets here. |
| `status` | text | no | `'pending'` | `pending`, `running`, `succeeded`, `dead`, `cancelled` |
| `priority` | smallint | no | 0 | −100…100, higher first |
| `attempts` | integer | no | 0 | Attempts started (incremented on claim). ≤ `max_attempts`. |
| `max_attempts` | integer | no | 10 | 1…100 |
| `timeout_seconds` | integer | no | 300 | 1…86400, per-attempt execution timeout |
| `run_at` | timestamptz | no | `now()` | Earliest time the job may be claimed |
| `idempotency_key` | text | yes | | 1…200 chars, unique per `kind` |
| `correlation_id` | text | yes | | ≤ 128 chars, propagated to the handler context |
| `locked_by` | text | yes | | Worker ID while running |
| `locked_until` | timestamptz | yes | | Lease deadline = claim time + timeout + `WORKER_LEASE_GRACE` |
| `last_error` | text | yes | | ≤ 4000 chars (truncated on a UTF-8 boundary) |
| `started_at` | timestamptz | yes | | Start of the most recent attempt |
| `finished_at` | timestamptz | yes | | Set exactly when the status is terminal |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `jobs_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `jobs_kind_format`, `jobs_queue_format` | Name formats above |
| `jobs_payload_object`, `jobs_payload_size` | Object, ≤ 65536 bytes |
| `jobs_status_valid` | Status enum |
| `jobs_priority_range`, `jobs_max_attempts_range`, `jobs_timeout_range`, `jobs_attempts_nonnegative` | Ranges |
| `jobs_attempts_within_max` | `attempts <= max_attempts` |
| `jobs_idempotency_key_length`, `jobs_correlation_id_length`, `jobs_last_error_length` | Lengths |
| `jobs_lease_consistency` | `running` ⇔ (`locked_by` and `locked_until` both set). They are always set or cleared together. |
| `jobs_terminal_finished` | `succeeded`/`dead`/`cancelled` ⇔ `finished_at IS NOT NULL` |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `jobs_pkey` | `(id)` | lookups, fencing updates |
| `jobs_kind_idempotency_key_uq` | UNIQUE `(kind, idempotency_key) WHERE idempotency_key IS NOT NULL` | idempotent enqueue (`ON CONFLICT … DO NOTHING`) |
| `jobs_claim_idx` | `(queue, priority DESC, run_at, id) WHERE status = 'pending'` | claim query |
| `jobs_lease_idx` | `(locked_until) WHERE status = 'running'` | reaper |
| `jobs_prune_idx` | `(finished_at) WHERE status IN ('succeeded','cancelled')` | retention |
| `jobs_dead_idx` | `(kind, finished_at DESC) WHERE status = 'dead'` | operator inspection |

### `job_attempts`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK |
| `job_id` | uuid | no | | FK → `jobs(id)` **ON DELETE CASCADE** (history is pruned with its job) |
| `attempt` | integer | no | | ≥ 1. `UNIQUE (job_id, attempt)`. |
| `worker_id` | text | no | | 1…200 chars |
| `started_at` | timestamptz | no | `now()` | |
| `finished_at` | timestamptz | yes | | NULL ⇔ outcome `running` |
| `outcome` | text | no | `'running'` | `running`, `succeeded`, `failed`, `timed_out`, `lease_expired`, `interrupted` |
| `error` | text | yes | | ≤ 4000 chars |

Down: drops `job_attempts`, then `jobs`.

### Useful operator queries

```sql
-- Dead jobs in the last 24h by kind
SELECT kind, count(*) FROM jobs
WHERE status = 'dead' AND finished_at > now() - interval '24 hours'
GROUP BY kind ORDER BY 2 DESC;

-- History of one job
SELECT attempt, worker_id, outcome, started_at, finished_at, error
FROM job_attempts WHERE job_id = $1 ORDER BY attempt;

-- Requeue a dead job after fixing the cause (resets attempts)
UPDATE jobs SET status = 'pending', attempts = 0, run_at = now(),
       finished_at = NULL, last_error = NULL
WHERE id = $1 AND status = 'dead';
```

---

## 00003_identity

File: `migrations/00003_identity.sql`. Design: [auth](../modules/auth.md),
[users](../modules/users.md).

No secret is stored in plaintext: refresh, e-mail verification, password
reset and MFA challenge tokens and recovery codes are stored as SHA-256 hashes
(`bytea`, exactly 32 bytes), passwords as Argon2id PHC strings, TOTP secrets
as AES-256-GCM ciphertext.

### `users`

Accounts. Never hard-deleted: deletion anonymises the row and sets
`status = 'deleted'` (table comment).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `email` | text | no | | Lower-case (normalised by the application), 3…254 chars. Unique. |
| `email_verified_at` | timestamptz | yes | | Required for `active`, must be NULL for `pending_verification` |
| `password_hash` | text | no | | Argon2id PHC string (`$argon2id$…`), or `'!'` for an account with no usable password (admin-invited or deleted) |
| `status` | text | no | `'pending_verification'` | `pending_verification`, `active`, `suspended`, `deleted` |
| `metadata` | jsonb | no | `'{}'` | Must be an object. ≤ 16 KiB as text. |
| `last_login_at` | timestamptz | yes | | |
| `suspended_at` | timestamptz | yes | | Set exactly when `status = 'suspended'` |
| `suspended_reason` | text | yes | | ≤ 500 chars |
| `deleted_at` | timestamptz | yes | | Set exactly when `status = 'deleted'` |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `users_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `users_email_lowercase` | `email = lower(email)`, so uniqueness cannot be bypassed by letter case |
| `users_email_length` | `length(email)` 3…254 |
| `users_status_valid` | Status enum |
| `users_password_hash_format` | `password_hash = '!' OR password_hash LIKE '$argon2id$%'` |
| `users_active_requires_verified` | `active` ⇒ `email_verified_at IS NOT NULL` |
| `users_pending_is_unverified` | `pending_verification` ⇒ `email_verified_at IS NULL` |
| `users_suspended_consistency` | `suspended` ⇔ `suspended_at IS NOT NULL` |
| `users_suspended_reason_length` | ≤ 500 chars |
| `users_deleted_consistency` | `deleted` ⇔ `deleted_at IS NOT NULL` |
| `users_metadata_object`, `users_metadata_size` | Object, ≤ 16384 bytes |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `users_pkey` | `(id)` | lookups |
| `users_email_uq` | UNIQUE `(email)` | login, uniqueness |
| `users_email_prefix_idx` | `(email text_pattern_ops)` | admin search by e-mail prefix (`LIKE 'abc%'`) |
| `users_created_idx` | `(created_at DESC, id DESC)` | admin listing, newest first |
| `users_status_created_idx` | `(status, created_at DESC, id DESC)` | admin listing filtered by status |

### `user_profiles`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `user_id` | uuid | no | | PK. FK → `users(id)` **ON DELETE CASCADE** |
| `display_name` | text | yes | | 1…100 chars |
| `locale` | text | no | `'en'` | ≤ 35 chars, `^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$` |
| `timezone` | text | no | `'UTC'` | 1…64 chars |
| `updated_at` | timestamptz | no | `now()` | Maintained by trigger `user_profiles_set_updated_at` |

Constraints: `user_profiles_display_name_length`, `user_profiles_locale_format`,
`user_profiles_timezone_length` (rules above).

### `user_sessions`

One login on one device. The session is the refresh-token *family* used for
reuse detection.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `created_at` | timestamptz | no | `now()` | |
| `last_seen_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | Absolute session lifetime; refresh tokens never outlive it. `> created_at`. |
| `revoked_at` | timestamptz | yes | | Set together with `revoked_reason` |
| `revoked_reason` | text | yes | | `logout`, `user_revoked`, `admin_revoked`, `password_changed`, `password_reset`, `refresh_token_reuse`, `account_suspended`, `account_deleted`, `mfa_enabled`, `mfa_disabled` |
| `user_agent` | text | yes | | ≤ 512 chars |
| `ip` | inet | yes | | |

Constraints:

| Name | Rule |
|---|---|
| `user_sessions_expiry_after_creation` | `expires_at > created_at` |
| `user_sessions_revocation_consistency` | `revoked_at` and `revoked_reason` both NULL or both set |
| `user_sessions_revoked_reason_valid` | Reason enum |
| `user_sessions_user_agent_length` | ≤ 512 chars |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `user_sessions_user_active_idx` | `(user_id, created_at DESC) WHERE revoked_at IS NULL` | a user's active sessions |
| `user_sessions_expires_idx` | `(expires_at)` | expiry cleanup |

### `refresh_tokens`

Rotating refresh tokens. Single use; a used token presented again revokes its
session.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `session_id` | uuid | no | | FK → `user_sessions(id)` **ON DELETE CASCADE** |
| `token_hash` | bytea | no | | SHA-256 of the token, exactly 32 bytes. Unique. |
| `created_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | `> created_at` |
| `used_at` | timestamptz | yes | | Set when the token is rotated |

Constraints: `refresh_tokens_hash_length` (32 bytes),
`refresh_tokens_expiry_after_creation`.

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `refresh_tokens_hash_uq` | UNIQUE `(token_hash)` | token lookup |
| `refresh_tokens_one_unused_per_session_uq` | UNIQUE `(session_id) WHERE used_at IS NULL` | rotation invariant: at most one unused token per session |
| `refresh_tokens_session_idx` | `(session_id)` | FK cascade from `user_sessions`, cleanup join |
| `refresh_tokens_expires_idx` | `(expires_at)` | expiry cleanup |

### `email_verification_tokens`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `token_hash` | bytea | no | | SHA-256, exactly 32 bytes. Unique. |
| `created_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | `> created_at` |
| `used_at` | timestamptz | yes | | Single use |

Constraints: `email_verification_tokens_hash_length`,
`email_verification_tokens_expiry_after_creation`.

Indexes: `email_verification_tokens_hash_uq` UNIQUE `(token_hash)`;
`email_verification_tokens_one_unused_uq` UNIQUE `(user_id) WHERE used_at IS NULL`
(issuing a new token replaces the previous unused one);
`email_verification_tokens_user_idx` `(user_id)` (FK, credential purge);
`email_verification_tokens_expires_idx` `(expires_at)`.

### `password_reset_tokens`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `purpose` | text | no | | `reset` (forgotten password) or `invite` (first password for an admin-created account) |
| `token_hash` | bytea | no | | SHA-256, exactly 32 bytes. Unique. |
| `created_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | `> created_at` |
| `used_at` | timestamptz | yes | | Single use |

Constraints: `password_reset_tokens_purpose_valid`,
`password_reset_tokens_hash_length`, `password_reset_tokens_expiry_after_creation`.

Indexes: `password_reset_tokens_hash_uq` UNIQUE `(token_hash)`;
`password_reset_tokens_one_unused_uq` UNIQUE `(user_id) WHERE used_at IS NULL`
(one unused token per user, whatever its purpose);
`password_reset_tokens_user_idx` `(user_id)` (FK, credential purge);
`password_reset_tokens_expires_idx` `(expires_at)`.

### `mfa_challenges`

Second step of a login for accounts with two-factor authentication.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `token_hash` | bytea | no | | SHA-256, exactly 32 bytes. Unique. |
| `created_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | `> created_at` |
| `attempts` | integer | no | 0 | 0…10 |
| `used_at` | timestamptz | yes | | |
| `user_agent` | text | yes | | ≤ 512 chars |
| `ip` | inet | yes | | |

Constraints: `mfa_challenges_hash_length`, `mfa_challenges_expiry_after_creation`,
`mfa_challenges_attempts_range`, `mfa_challenges_user_agent_length`.

Indexes: `mfa_challenges_hash_uq` UNIQUE `(token_hash)`;
`mfa_challenges_user_idx` `(user_id)` (FK, credential purge);
`mfa_challenges_expires_idx` `(expires_at)`.

### `user_totp`

TOTP (RFC 6238) secret per user, AES-256-GCM encrypted. `enabled_at IS NULL`
means enrolment has not been confirmed yet.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `user_id` | uuid | no | | PK. FK → `users(id)` **ON DELETE CASCADE** |
| `secret_ciphertext` | bytea | no | | 48…256 bytes (minimum = 12-byte nonce + 20-byte secret + 16-byte GCM tag) |
| `enabled_at` | timestamptz | yes | | |
| `last_used_step` | bigint | no | 0 | ≥ 0. Highest accepted TOTP time step; codes for this or earlier steps are rejected (replay protection). |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `user_totp_set_updated_at` |

Constraints: `user_totp_ciphertext_length`, `user_totp_last_used_step_nonnegative`.

### `user_recovery_codes`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `code_hash` | bytea | no | | SHA-256 of the normalised code with a fixed domain prefix (`auth.HashRecoveryCode`), exactly 32 bytes |
| `created_at` | timestamptz | no | `now()` | |
| `used_at` | timestamptz | yes | | |

Constraints: `user_recovery_codes_hash_length` (32 bytes),
`user_recovery_codes_user_code_uq` UNIQUE `(user_id, code_hash)` (its index
also serves lookups by `user_id`).

Triggers: `users_set_updated_at`, `user_profiles_set_updated_at`,
`user_totp_set_updated_at` (all `BEFORE UPDATE … FOR EACH ROW EXECUTE FUNCTION set_updated_at()`).

Seeded rows: none.

Down: drops `user_recovery_codes`, `user_totp`, `mfa_challenges`,
`password_reset_tokens`, `email_verification_tokens`, `refresh_tokens`,
`user_sessions`, `user_profiles`, then `users` (triggers go with their tables).

---

## 00004_rbac

File: `migrations/00004_rbac.sql`. Design: [admin-rbac](../modules/admin-rbac.md).

Permissions are a fixed catalogue defined in code
(`internal/admin/permissions.go`) and seeded here; a test keeps both equal.
System roles are seeded and cannot be edited or deleted through the API.

### `permissions`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `name` | text | no | | PK. `^[a-z]+(:[a-z_]+)+$`, e.g. `users:read` |
| `description` | text | no | | 1…200 chars |

Constraints: `permissions_name_format`, `permissions_description_length`.

### `roles`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `name` | text | no | | `^[a-z][a-z0-9_-]{1,49}$` (2…50 chars). Unique. |
| `description` | text | no | `''` | ≤ 200 chars |
| `is_system` | boolean | no | `false` | Seeded system role |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `roles_set_updated_at` |

Constraints: `roles_name_format`, `roles_description_length`.
Indexes: `roles_name_uq` UNIQUE `(name)`.

### `role_permissions`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `role_id` | uuid | no | | FK → `roles(id)` **ON DELETE CASCADE** |
| `permission` | text | no | | FK → `permissions(name)` **ON DELETE RESTRICT** |

PK `(role_id, permission)`. Index `role_permissions_permission_idx` `(permission)`.

### `user_roles`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `role_id` | uuid | no | | FK → `roles(id)` **ON DELETE RESTRICT**: a role that is still assigned cannot be deleted |
| `granted_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `granted_at` | timestamptz | no | `now()` | |

PK `(user_id, role_id)`. Indexes `user_roles_role_idx` `(role_id)` and
`user_roles_granted_by_idx` `(granted_by) WHERE granted_by IS NOT NULL` (FK `ON DELETE SET NULL`).

Triggers: `roles_set_updated_at` (`BEFORE UPDATE … set_updated_at()`).

Seeded permissions (11):

| Permission | Description |
|---|---|
| `users:read` | View user accounts, profiles and roles |
| `users:create` | Create (invite) user accounts |
| `users:write` | Edit user profiles and admin metadata |
| `users:suspend` | Suspend and reactivate user accounts |
| `users:delete` | Delete (anonymise) user accounts |
| `roles:read` | View roles and permissions |
| `roles:write` | Create, edit and delete custom roles |
| `roles:assign` | Assign roles to users |
| `sessions:read` | View a user's sessions |
| `sessions:revoke` | Revoke a user's sessions |
| `audit:read` | View the audit log |

Seeded system roles (`is_system = true`):

| Role | Description | Permissions |
|---|---|---|
| `superadmin` | Full access, including role management | all 11 |
| `admin` | Full user administration; cannot edit roles | all except `roles:write` (i.e. `users:read`, `users:create`, `users:write`, `users:suspend`, `users:delete`, `roles:read`, `roles:assign`, `sessions:read`, `sessions:revoke`, `audit:read`) |
| `support` | Read users and manage their sessions | `users:read`, `sessions:read`, `sessions:revoke` |
| `reseller` | Reseller account (permissions added in Phase 6) | none |
| `customer` | Regular VPN customer | none |

Down: drops `user_roles`, `role_permissions`, `roles`, then `permissions`
(seeded rows go with them).

---

## 00005_audit_logs

File: `migrations/00005_audit_logs.sql`. Design: [audit-logs](../modules/audit-logs.md).

### `audit_logs`

Append-only, hash-chained audit trail.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK. Chain order. |
| `occurred_at` | timestamptz | no | | Set by the application (UTC, microsecond precision) |
| `actor_type` | text | no | | `user`, `system`, `anonymous` |
| `actor_id` | uuid | yes | | Set exactly when `actor_type = 'user'`. **No foreign key**, deliberately: the audit trail must not depend on mutable tables and outlives the user rows it refers to. |
| `action` | text | no | | `^[a-z]+(\.[a-z_]+)+$`, ≤ 100 chars, e.g. `auth.login_succeeded`, `admin.user_suspended` |
| `target_type` | text | yes | | `^[a-z_]{1,50}$` |
| `target_id` | text | yes | | 1…200 chars |
| `request_id` | text | yes | | ≤ 128 chars |
| `correlation_id` | text | yes | | ≤ 128 chars |
| `client_ip` | inet | yes | | |
| `user_agent` | text | yes | | ≤ 512 chars |
| `metadata` | jsonb | no | `'{}'` | Must be an object. ≤ 16 KiB as text. The application replaces values of sensitive keys before writing. |
| `prev_hash` | bytea | no | | Exactly 32 bytes: `hash` of the preceding record (32 zero bytes for the first record) |
| `hash` | bytea | no | | Exactly 32 bytes: SHA-256(`prev_hash` ‖ canonical record). Unique. |

Constraints:

| Name | Rule |
|---|---|
| `audit_logs_actor_type_valid` | Actor type enum |
| `audit_logs_actor_consistency` | `actor_type = 'user'` ⇔ `actor_id IS NOT NULL` |
| `audit_logs_action_format` | Action format and length above |
| `audit_logs_target_type_format`, `audit_logs_target_id_length` | Formats above |
| `audit_logs_request_id_length`, `audit_logs_correlation_id_length`, `audit_logs_user_agent_length` | Lengths |
| `audit_logs_metadata_object`, `audit_logs_metadata_size` | Object, ≤ 16384 bytes |
| `audit_logs_prev_hash_length`, `audit_logs_hash_length` | `octet_length = 32` |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `audit_logs_pkey` | `(id)` | chain walk (`ORDER BY id`) |
| `audit_logs_hash_uq` | UNIQUE `(hash)` | integrity |
| `audit_logs_occurred_idx` | `(occurred_at DESC, id DESC)` | listing, newest first |
| `audit_logs_actor_idx` | `(actor_id, id DESC) WHERE actor_id IS NOT NULL` | filter by actor |
| `audit_logs_target_idx` | `(target_type, target_id, id DESC) WHERE target_type IS NOT NULL` | filter by target |
| `audit_logs_action_idx` | `(action, id DESC)` | filter by action |

Triggers (append-only enforcement):

| Name | Fires | Effect |
|---|---|---|
| `audit_logs_no_update_delete` | `BEFORE UPDATE OR DELETE … FOR EACH ROW` | Raises `audit_logs is append-only: <op> is not allowed` with SQLSTATE `42501` (`insufficient_privilege`) |
| `audit_logs_no_truncate` | `BEFORE TRUNCATE … FOR EACH STATEMENT` | Same |

Both call the trigger function `audit_logs_reject_change()` (plpgsql), created
by this migration.

Hash chain: computed by the application, not the database
(`internal/audit/audit.go`). `audit.Record` writes inside the caller's
transaction: it takes the transaction-scoped advisory lock
`pg_advisory_xact_lock(0x524F555445415544)` (`"ROUTEAUD"`), which serialises
audit writers so the chain is linear, reads the `hash` of the row with the
highest `id` as `prev_hash`, and inserts the new row with
`hash = SHA-256(prev_hash ‖ canonical JSON of the record)`. The canonical
record is a versioned (`"v":1`) JSON object of the columns `occurred_at`
through `metadata` in fixed order, with NULLs as empty strings, `client_ip` in
PostgreSQL `host()` form and metadata re-encoded with sorted keys, so it can
be recomputed from the stored row. `admin audit-verify` (`audit.Verify`)
recomputes every hash in `id` order and reports the first record whose
`prev_hash` or `hash` does not match (modification, deletion or reordering).

Seeded rows: none.

Down: drops `audit_logs` (with its triggers), then the function
`audit_logs_reject_change()`.

---

## 00006_idempotency_keys

File: `migrations/00006_idempotency_keys.sql`. Design:
[api-conventions](../api/api-conventions.md#idempotency),
[ADR-0015](../architecture/architecture-decisions/0015-idempotency-key-store.md).

### `idempotency_keys`

One row per (principal, method, path, key). The first request inserts the row
as `in_progress`; on completion the response (status, selected headers, body)
is stored and replayed for repeats until `expires_at` (the application sets
24 hours). Kept in PostgreSQL, not Valkey, because the rows guard against
duplicate side effects. Written by `internal/platform/idempotency`.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK |
| `principal_id` | uuid | no | | FK → `users(id)` **ON DELETE CASCADE** |
| `method` | text | no | | `POST`, `PUT`, `PATCH`, `DELETE` |
| `path` | text | no | | Request path, 1…512 chars |
| `key` | text | no | | The `Idempotency-Key` header: 8…200 printable ASCII characters without spaces (`^[\x21-\x7e]{8,200}$`) |
| `request_hash` | bytea | no | | Exactly 32 bytes: HMAC-SHA256 of the query string and body under a key derived from `AUTH_TOTP_ENCRYPTION_KEY` (ADR-0045; plain SHA-256 before), computed by the application |
| `status` | text | no | `'in_progress'` | `in_progress`, `completed` |
| `response_status` | integer | yes | | 200…499. 5xx responses are never stored, so a retry can succeed. |
| `response_headers` | jsonb | yes | | Must be an object |
| `response_body` | bytea | yes | | ≤ 1048576 bytes (1 MiB) |
| `created_at` | timestamptz | no | `now()` | |
| `completed_at` | timestamptz | yes | | |
| `expires_at` | timestamptz | no | | `> created_at` |
| `applied_at` | timestamptz | yes | | 00079: set in the transaction of the operation itself, so it is set exactly when the operation committed (ADR-0057). NULL: not carried out, or an operation that does not record it |

Constraints:

| Name | Rule |
|---|---|
| `idempotency_keys_method_valid` | Method enum |
| `idempotency_keys_path_length` | `length(path)` 1…512 |
| `idempotency_keys_key_format` | `key ~ '^[\x21-\x7e]{8,200}$'` |
| `idempotency_keys_hash_length` | `octet_length(request_hash) = 32` |
| `idempotency_keys_status_valid` | Status enum |
| `idempotency_keys_completed_consistency` | `completed` ⇔ (`response_status`, `response_body`, `response_headers` and `completed_at` all NOT NULL) |
| `idempotency_keys_response_status_range` | `response_status IS NULL OR` 200…499 |
| `idempotency_keys_response_headers_object` | `jsonb_typeof = 'object'` when set |
| `idempotency_keys_response_body_size` | `octet_length(response_body) <= 1048576` when set |
| `idempotency_keys_expiry_after_creation` | `expires_at > created_at` |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `idempotency_keys_pkey` | `(id)` | completion, release |
| `idempotency_keys_scope_uq` | UNIQUE `(principal_id, method, path, key)` | claim (`ON CONFLICT … DO NOTHING`), lookup; also the FK cascade from `users` |
| `idempotency_keys_expires_idx` | `(expires_at)` | expiry cleanup |

Triggers: none. Seeded rows: none.

Down: drops `idempotency_keys`.

---

## 00007_plans

File: `migrations/00007_plans.sql`. Design: [plans](../modules/plans.md).

A plan defines what a subscription grants. Plans are archived, not deleted,
once referenced (`subscriptions.plan_id` is `ON DELETE RESTRICT`, migration
00008). Subscriptions snapshot the plan's limits at activation, so editing a
plan never changes existing contracts. Money is stored as integer minor units
(`bigint`) with an ISO 4217 code.

### Function `plan_regions_valid(regions text[]) → boolean`

`LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE`. True when the array has at most
50 elements, contains no NULL element, and every element matches
`^[a-z]{2}(-[a-z0-9]{1,16})?$` (e.g. `sg`, `us-east`); an empty array is
valid, and has no duplicate elements. Used by `plans_regions_valid` and
`subscriptions_regions_valid` (00008). The application also de-duplicates and
sorts before writing.

### `plans`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `code` | text | no | | `^[a-z0-9][a-z0-9-]{1,49}$` (2…50 chars). Unique. |
| `name` | text | no | | 1…100 chars |
| `description` | text | no | `''` | ≤ 1000 chars |
| `status` | text | no | `'active'` | `active`, `archived` |
| `public` | boolean | no | `true` | Listed in the public catalogue |
| `duration_days` | integer | no | | 1…3660 |
| `device_limit` | integer | no | | 1…100 |
| `bandwidth_limit_bytes` | bigint | yes | | NULL = unlimited; otherwise > 0. Applies per subscription term. |
| `tier` | text | no | `'standard'` | `^[a-z][a-z0-9_-]{0,31}$` |
| `allowed_regions` | text[] | no | `'{}'` | Empty = every region. `plan_regions_valid(allowed_regions)`. |
| `sort_order` | integer | no | 0 | −1000…1000 |
| `archived_at` | timestamptz | yes | | Set exactly when `status = 'archived'` |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `plans_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `plans_code_format` | Code format above |
| `plans_name_length` | `length(name)` 1…100 |
| `plans_description_length` | `length(description) <= 1000` |
| `plans_status_valid` | Status enum |
| `plans_archived_consistency` | `archived` ⇔ `archived_at IS NOT NULL` |
| `plans_duration_range` | `duration_days` 1…3660 |
| `plans_device_limit_range` | `device_limit` 1…100 |
| `plans_bandwidth_positive` | `bandwidth_limit_bytes IS NULL OR > 0` |
| `plans_tier_format` | Tier format above |
| `plans_regions_valid` | `plan_regions_valid(allowed_regions)` |
| `plans_sort_order_range` | `sort_order` −1000…1000 |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `plans_pkey` | `(id)` | lookups |
| `plans_code_uq` | UNIQUE `(code)` | uniqueness (mapped to "code taken" by the application) |
| `plans_catalogue_idx` | `(sort_order, name, id) WHERE status = 'active' AND public` | public catalogue (same order as the query) |

### `plan_prices`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `plan_id` | uuid | no | | FK → `plans(id)` **ON DELETE CASCADE** |
| `currency` | text | no | | ISO 4217 code, `^[A-Z]{3}$` |
| `amount_minor` | bigint | no | | Integer minor units (cents, paisa), 0…1000000000000 |

PK `(plan_id, currency)` (one price per currency; its index also serves
lookups by `plan_id`). Constraints: `plan_prices_currency_format`,
`plan_prices_amount_range` (rules above).

Triggers: `plans_set_updated_at` (`BEFORE UPDATE … FOR EACH ROW EXECUTE FUNCTION set_updated_at()`).

Seeded rows: none.

Down: drops `plan_prices`, `plans`, then the function `plan_regions_valid(text[])`.

---

## 00008_subscriptions

File: `migrations/00008_subscriptions.sql`. Design: [subscriptions](../modules/subscriptions.md).

A subscription is an entitlement to VPN service for a period. Its status is
derived only from server-side records, never from client input. At most one
current (`active` or `suspended`) subscription exists per user. Every state
change appends a row to `subscription_history` in the same transaction.

### `subscriptions`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE RESTRICT** |
| `plan_id` | uuid | no | | FK → `plans(id)` **ON DELETE RESTRICT** (a referenced plan cannot be deleted) |
| `status` | text | no | | `active`, `suspended`, `expired`, `cancelled` |
| `source` | text | no | | `admin`; since 00015 also `payment`, `voucher`, `reseller` |
| `plan_code` | text | no | | Snapshot of `plans.code` at activation |
| `plan_name` | text | no | | Snapshot of `plans.name` |
| `duration_days` | integer | no | | Snapshot. 1…3660. |
| `device_limit` | integer | no | | Snapshot. 1…100. |
| `bandwidth_limit_bytes` | bigint | yes | | Snapshot. NULL = unlimited; otherwise > 0. |
| `tier` | text | no | | Snapshot (no format CHECK here) |
| `allowed_regions` | text[] | no | | Snapshot (no default). `plan_regions_valid(allowed_regions)`. |
| `starts_at` | timestamptz | no | | |
| `ends_at` | timestamptz | no | | `> starts_at`. Moved by extensions. |
| `cancel_at_period_end` | boolean | no | `false` | Cancellation scheduled for `ends_at` |
| `suspended_at` | timestamptz | yes | | Set exactly when `status = 'suspended'` |
| `suspend_reason` | text | yes | | Set exactly when `suspended_at` is set. 1…500 chars. |
| `ended_at` | timestamptz | yes | | Set exactly when `status` is `expired` or `cancelled` |
| `end_reason` | text | yes | | Set exactly when `ended_at` is set. `expired`, `cancelled`, `cancelled_at_period_end`, `account_deleted`. |
| `granted_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `terms_from` | timestamptz | yes | | 00078: since a plan change, full traffic terms count from here (it can be in the future). NULL: from `starts_at` |
| `terms_base` | integer | no | `0` | 00078: number of the traffic term that starts at `terms_from` |
| `terms_first_bytes` | bigint | yes | | 00078: data of the term before `terms_from`, number `terms_base - 1`. NULL: unlimited |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `subscriptions_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `subscriptions_status_valid` | Status enum |
| `subscriptions_source_valid` | `source IN ('admin')`; 00015: `source IN ('admin', 'payment', 'voucher', 'reseller')` |
| `subscriptions_period_valid` | `ends_at > starts_at` |
| `subscriptions_device_limit_range` | `device_limit` 1…100 |
| `subscriptions_duration_range` | `duration_days` 1…3660 |
| `subscriptions_bandwidth_positive` | `bandwidth_limit_bytes IS NULL OR > 0` |
| `subscriptions_regions_valid` | `plan_regions_valid(allowed_regions)` |
| `subscriptions_suspended_consistency` | `suspended` ⇔ `suspended_at IS NOT NULL`, and `suspended_at` and `suspend_reason` both NULL or both set |
| `subscriptions_ended_consistency` | (`expired` or `cancelled`) ⇔ `ended_at IS NOT NULL`, and `ended_at` and `end_reason` both NULL or both set |
| `subscriptions_end_reason_valid` | End-reason enum |
| `subscriptions_end_reason_matches_status` | `expired` ⇒ `end_reason = 'expired'`; `cancelled` ⇒ `end_reason IN ('cancelled', 'cancelled_at_period_end', 'account_deleted')` |
| `subscriptions_plan_code_format` | Snapshot `plan_code ~ '^[a-z0-9][a-z0-9-]{1,49}$'` (same rule as `plans.code`) |
| `subscriptions_plan_name_length` | Snapshot `plan_name` 1…100 characters |
| `subscriptions_tier_format` | Snapshot `tier ~ '^[a-z][a-z0-9_-]{0,31}$'` (same rule as `plans.tier`) |
| `subscriptions_terms_consistency` | 00078: `terms_base >= 0`, and `terms_from` set exactly when `terms_base > 0`; `terms_first_bytes` NULL, or above 0 with `terms_base > 0` (`NOT VALID`) |
| `subscriptions_suspend_reason_length` | `suspend_reason IS NULL OR length` 1…500 |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `subscriptions_pkey` | `(id)` | lookups, `FOR UPDATE` locking |
| `subscriptions_one_current_per_user_uq` | UNIQUE `(user_id) WHERE status IN ('active', 'suspended')` | invariant: at most one current subscription per user (violation mapped to "already has a current subscription"); current-subscription lookup |
| `subscriptions_user_idx` | `(user_id, created_at DESC, id DESC)` | a user's subscriptions, newest first; FK from `users` |
| `subscriptions_list_idx` | `(created_at DESC, id DESC)` | admin listing, newest first |
| `subscriptions_due_idx` | `(ends_at) WHERE status IN ('active', 'suspended')` | expiry sweep |
| `subscriptions_plan_idx` | `(plan_id)` | FK `RESTRICT` check on plan deletion |
| `subscriptions_granted_by_idx` | `(granted_by) WHERE granted_by IS NOT NULL` | FK `ON DELETE SET NULL` |

### `subscription_history`

Append-only log of state changes.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK. Event order. |
| `subscription_id` | uuid | no | | FK → `subscriptions(id)` **ON DELETE RESTRICT** |
| `event` | text | no | | `activated`, `extended`, `suspended`, `reactivated`, `cancellation_scheduled`, `cancellation_withdrawn`, `cancelled`, `expired`; 00078: `plan_changed` |
| `from_status` | text | yes | | Subscription status enum; NULL for activation |
| `to_status` | text | no | | Subscription status enum |
| `ends_at_before` | timestamptz | yes | | |
| `ends_at_after` | timestamptz | no | | |
| `actor_type` | text | no | | `user`, `system` |
| `actor_id` | uuid | yes | | Set exactly when `actor_type = 'user'`. **No foreign key**, as in `audit_logs`: history records who acted and must not depend on the actor's account row. |
| `reason` | text | yes | | 1…500 chars |
| `occurred_at` | timestamptz | no | `now()` | |

Constraints:

| Name | Rule |
|---|---|
| `subscription_history_event_valid` | Event enum |
| `subscription_history_status_valid` | `to_status` in the status enum; `from_status` NULL or in the status enum |
| `subscription_history_actor_valid` | `actor_type IN ('user', 'system')` and `actor_type = 'user'` ⇔ `actor_id IS NOT NULL` |
| `subscription_history_reason_length` | `reason IS NULL OR length` 1…500 |

Indexes: `subscription_history_subscription_idx` `(subscription_id, id)` (a
subscription's history in order; FK from `subscriptions`).

Triggers:

| Name | Table | Fires | Effect |
|---|---|---|---|
| `subscriptions_set_updated_at` | `subscriptions` | `BEFORE UPDATE … FOR EACH ROW` | `set_updated_at()` |
| `subscription_history_no_update_delete` | `subscription_history` | `BEFORE UPDATE OR DELETE … FOR EACH ROW` | Raises `subscription_history is append-only: <op> is not allowed` with SQLSTATE `42501` (`insufficient_privilege`) |
| `subscription_history_no_truncate` | `subscription_history` | `BEFORE TRUNCATE … FOR EACH STATEMENT` | Same |

The two append-only triggers call the trigger function
`subscription_history_reject_change()` (plpgsql), created by this migration.

Seeded rows: none.

Down: drops `subscription_history` (with its triggers), the function
`subscription_history_reject_change()`, then `subscriptions`.

---

## 00009_devices

File: `migrations/00009_devices.sql`. Design: [devices](../modules/devices.md),
[ADR-0007](../architecture/architecture-decisions/0007-client-generated-keys.md).

The Core stores public keys: 32-byte canonical X25519 u-coordinates,
validated in `internal/devices` (the database checks only the length). Since
00034 it can also hold a Core-generated key's private key, sealed (see
[00034](#00034_device_private_keys)). A public key is never reused, not even after revocation. A device has
at most one active key.

### `devices`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE RESTRICT** |
| `name` | text | no | | 1…64 chars |
| `platform` | text | no | | `android`, `ios`, `windows`, `macos`, `linux` |
| `app_version` | text | yes | | `^[0-9A-Za-z.+_-]{1,32}$` |
| `status` | text | no | `'active'` | `active`, `revoked` |
| `revoked_at` | timestamptz | yes | | Set exactly when `status = 'revoked'` |
| `revoked_reason` | text | yes | | Set exactly when `revoked_at` is set. `user`, `admin`, `account_deleted`. |
| `revoked_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `last_seen_at` | timestamptz | yes | | |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `devices_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `devices_name_length` | `length(name)` 1…64 |
| `devices_platform_valid` | Platform enum |
| `devices_app_version_format` | `app_version IS NULL` or the format above |
| `devices_status_valid` | Status enum |
| `devices_revoked_consistency` | `revoked` ⇔ `revoked_at IS NOT NULL`, and `revoked_at` and `revoked_reason` both NULL or both set |
| `devices_revoked_reason_valid` | Reason enum |
| `devices_revoked_by_only_when_revoked` | `revoked_by IS NULL OR status = 'revoked'` |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `devices_pkey` | `(id)` | lookups, `FOR UPDATE` locking |
| `devices_user_active_idx` | `(user_id) WHERE status = 'active'` | counting a user's active devices (device limit) |
| `devices_user_idx` | `(user_id, created_at DESC, id DESC)` | a user's devices, newest first; FK from `users` |
| `devices_revoked_by_idx` | `(revoked_by) WHERE revoked_by IS NOT NULL` | FK `ON DELETE SET NULL` |

### `device_keys`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `device_id` | uuid | no | | FK → `devices(id)` **ON DELETE RESTRICT** |
| `public_key` | bytea | no | | Exactly 32 bytes. Unique across all rows, revoked or not. |
| `created_at` | timestamptz | no | `now()` | |
| `revoked_at` | timestamptz | yes | | NULL = the device's active key |
| `revoked_reason` | text | yes | | Set exactly when `revoked_at` is set. `rotated`, `device_revoked`. |

Constraints:

| Name | Rule |
|---|---|
| `device_keys_public_key_length` | `octet_length(public_key) = 32` |
| `device_keys_revoked_consistency` | `revoked_at` and `revoked_reason` both NULL or both set |
| `device_keys_revoked_reason_valid` | Reason enum |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `device_keys_pkey` | `(id)` | lookups |
| `device_keys_public_key_uq` | UNIQUE `(public_key)`, **not partial** | a key is unique forever: a revoked key is never accepted again (violation mapped to "key already registered") |
| `device_keys_one_active_per_device_uq` | UNIQUE `(device_id) WHERE revoked_at IS NULL` | invariant: at most one active key per device; active-key join |
| `device_keys_device_idx` | `(device_id, created_at DESC)` | a device's keys, newest first; FK from `devices` |

Triggers: `devices_set_updated_at` (`BEFORE UPDATE … FOR EACH ROW EXECUTE FUNCTION set_updated_at()`).
`device_keys` has no `updated_at`.

Seeded rows: none.

Down: drops `device_keys`, then `devices`.

---

## 00010_entitlement_permissions

File: `migrations/00010_entitlement_permissions.sql`. Design:
[admin-rbac](../modules/admin-rbac.md), [plans](../modules/plans.md),
[subscriptions](../modules/subscriptions.md), [devices](../modules/devices.md).

No schema change. Extends the permission catalogue seeded in 00004 (kept equal
to `internal/admin/permissions.go` by `TestCatalogueMatchesDatabase`) and
grants the new permissions to system roles.

Seeded permissions (6, 17 in total):

| Permission | Description |
|---|---|
| `plans:read` | View all plans, including archived and non-public ones |
| `plans:write` | Create and edit plans and their prices |
| `subscriptions:read` | View users' subscriptions and their history |
| `subscriptions:write` | Grant, extend, suspend, reactivate and cancel subscriptions |
| `devices:read` | View users' devices |
| `devices:revoke` | Revoke users' devices |

Grants (`role_permissions`):

| Role | Receives |
|---|---|
| `superadmin` | all six |
| `admin` | all six |
| `support` | `plans:read`, `subscriptions:read`, `devices:read`, `devices:revoke` |
| `reseller`, `customer` | none |

Down: deletes the `role_permissions` rows for the six permissions first (the
FK from `role_permissions.permission` is `ON DELETE RESTRICT`), then the six
`permissions` rows.

---

## 00011_vpn_nodes

File: `migrations/00011_vpn_nodes.sql`. Design: [nodes](../modules/nodes.md),
[node-registration](../grpc/node-registration.md),
[ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md).

A node is created by an operator (`pending` enrolment, administratively
`disabled`), enrolled with a single-use token stored only as a SHA-256 hash,
and then authenticates to the node gateway with client certificates issued by
the RouteVPN issuing CA. Every certificate uses a fresh key pair. Live state
(health, last heartbeat, agent version) lives in `vpn_node_status`, so
heartbeats never rewrite the inventory row. Written only by `internal/nodes`.

Locking order (`internal/nodes/nodes.go`): the `vpn_nodes` row
(`SELECT … FOR NO KEY UPDATE`) first, then the node's enrolment-token or
certificate rows, then its `vpn_node_status` row, `audit.Record` last.
Heartbeats lock the status row (`FOR UPDATE OF s`) and re-check their
certificate under that lock; the health sweep uses `FOR UPDATE SKIP LOCKED`
on status rows. Every INSERT into a child table (a heartbeat, a token, a
certificate) takes `FOR KEY SHARE` on the parent `vpn_nodes` row through its
foreign-key check. `FOR KEY SHARE` conflicts with `FOR UPDATE` but not with
`FOR NO KEY UPDATE`, which is why node writers use the latter: with
`FOR UPDATE`, a heartbeat (status row, then the node row via the foreign
key) deadlocked against enrolment (node row, then status row). Found in
review, reproduced by `TestConcurrentHeartbeatsAndAdminWrites`.

### `vpn_nodes`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. |
| `name` | text | no | | `^[a-z0-9][a-z0-9-]{1,62}$` (2…63 chars). Unique. |
| `country_code` | text | no | | ISO 3166-1 alpha-2, `^[A-Z]{2}$` |
| `city` | text | no | | 1…100 chars |
| `region_code` | text | no | | `^[a-z]{2}(-[a-z0-9]{1,16})?$`, the same format as `plans.allowed_regions` elements |
| `public_host` | text | no | | `^[A-Za-z0-9.:-]{1,253}$`. The application stores a lower-case DNS name without trailing dot or an IP literal without brackets or zone (`nodes.NormalizeHost`). |
| `vpn_port` | integer | no | | 1…65535 |
| `max_peers` | integer | no | | 1…20000 (1…100000 before 00013) |
| `bandwidth_mbps` | integer | no | | 1…1000000 |
| `tiers` | text[] | no | `'{standard}'` | Added by [00023](#00023_engines_ipv6_tiers) |
| `enrolment_status` | text | no | `'pending'` | `pending`, `enrolled`. Never returns to `pending`. |
| `enrolled_at` | timestamptz | yes | | Set exactly when `enrolment_status = 'enrolled'`; first enrolment time (kept on re-enrolment) |
| `admin_state` | text | no | `'disabled'` | `enabled`, `disabled`, `maintenance`, `draining`. `enabled` only when enrolled. |
| `admin_state_reason` | text | yes | | 1…500 chars |
| `admin_state_changed_at` | timestamptz | no | `now()` | |
| `created_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `created_at` / `updated_at` | timestamptz | no | `now()` | `updated_at` maintained by trigger `vpn_nodes_set_updated_at` |

Constraints:

| Name | Rule |
|---|---|
| `vpn_nodes_name_format` | `name ~ '^[a-z0-9][a-z0-9-]{1,62}$'` |
| `vpn_nodes_country_format` | `country_code ~ '^[A-Z]{2}$'` |
| `vpn_nodes_city_length` | `length(city)` 1…100 |
| `vpn_nodes_region_format` | `region_code ~ '^[a-z]{2}(-[a-z0-9]{1,16})?$'` |
| `vpn_nodes_public_host_format` | `public_host ~ '^[A-Za-z0-9.:-]{1,253}$'` |
| `vpn_nodes_vpn_port_range` | `vpn_port` 1…65535 |
| `vpn_nodes_max_peers_range` | `max_peers` 1…20000 (changed by 00013) |
| `vpn_nodes_bandwidth_range` | `bandwidth_mbps` 1…1000000 |
| `vpn_nodes_enrolment_status_valid` | `enrolment_status IN ('pending', 'enrolled')` |
| `vpn_nodes_enrolled_consistency` | `enrolled` ⇔ `enrolled_at IS NOT NULL` |
| `vpn_nodes_admin_state_valid` | Admin-state enum |
| `vpn_nodes_enabled_requires_enrolment` | `admin_state <> 'enabled' OR enrolment_status = 'enrolled'` |
| `vpn_nodes_admin_state_reason_length` | `admin_state_reason IS NULL OR length` 1…500 |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_nodes_pkey` | `(id)` | lookups, `FOR NO KEY UPDATE` locking of the node row |
| `vpn_nodes_name_active_uq` | UNIQUE `(name) WHERE decommissioned_at IS NULL` (00067) | a name is unique among the nodes that are not decommissioned (violation mapped to `nodes.ErrNameTaken`); a decommissioned node keeps its name and a new node may reuse it. 00068 dropped the all-time `vpn_nodes_name_uq` (00011); the admin listing's `ORDER BY name` sorts the small table without an index |
| `vpn_nodes_region_idx` | `(region_code)` | admin listing filtered by region |
| `vpn_nodes_created_by_idx` | `(created_by) WHERE created_by IS NOT NULL` | FK `ON DELETE SET NULL` |

### `vpn_node_status`

Live state, one row per node, inserted in the same transaction as the node.
Written by heartbeats, by (re-)enrolment (reset to `unknown`) and by the
health sweep.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `node_id` | uuid | no | | PK. FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `health` | text | no | `'unknown'` | `unknown`, `healthy`, `unhealthy` |
| `health_reason` | text | yes | | `heartbeat_missed`, `engine_degraded`, `engine_down`. Set exactly when `health = 'unhealthy'`. |
| `health_changed_at` | timestamptz | no | `now()` | |
| `consecutive_ok` | integer | no | 0 | 0…1000000. Consecutive heartbeats reporting a working engine; reset by a bad heartbeat, a missed heartbeat window or re-enrolment. Three make an unhealthy node healthy again. |
| `last_heartbeat_at` | timestamptz | yes | | NULL before the first heartbeat after (re-)enrolment |
| `agent_version` | text | yes | | `^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]{1,32})?$` |
| `capabilities` | text[] | no | `'{}'` | At most 32 elements (the application sorts and de-duplicates them) |
| `os_name`, `kernel_release`, `architecture`, `cpu_model` | text | yes | | the latest heartbeat's host facts (`host_info`), ≤ 200 characters; NULL when not reported (00040) |
| `cpu_cores` | integer | yes | | 1–4096; NULL when not reported (00040) |
| `panel_version`, `xray_version` | text | yes | | the 3x-ui and Xray versions the Agent's panel reports, ≤ 200 characters (00040) |
| `engine_backend` | text | yes | | the engine backend the Agent drives (`host_info.engine_backend`): `xui` (3x-ui) or `awg` (direct AmneziaWG engines, ADR-0048); other values from newer Agents are stored as reported; ≤ 200 characters; NULL when not reported (00047) |
| `awg_version` | text | yes | | with `engine_backend` `awg`, the pinned amneziawg-go release (`host_info.awg_version`), ≤ 200 characters; NULL when not reported (00047) |
| `sync_snapshot_started_at` | timestamptz | yes | | when the node gateway last started a revision sync snapshot of the node (written with `vpn_node_sync.last_full_at`); kept when the node leaves revision sync, so the per-node snapshot build limit survives a leave and a new join; NULL before the first (00049) |

Constraints:

| Name | Rule |
|---|---|
| `vpn_node_status_health_valid` | Health enum |
| `vpn_node_status_reason_valid` | `health_reason IS NULL OR` reason enum |
| `vpn_node_status_reason_consistency` | `(health = 'unhealthy') = (health_reason IS NOT NULL)`: `unhealthy` always says why, `unknown` and `healthy` never carry a reason |
| `vpn_node_status_consecutive_ok_range` | `consecutive_ok` 0…1000000 |
| `vpn_node_status_agent_version_format` | `agent_version IS NULL` or the format above |
| `vpn_node_status_capabilities_count` | `cardinality(capabilities) <= 32` |
| `vpn_node_status_host_text_length` | the six host texts ≤ 200 characters (00040) |
| `vpn_node_status_cpu_cores_valid` | `cpu_cores IS NULL OR cpu_cores BETWEEN 1 AND 4096` (00040) |
| `vpn_node_status_engine_text_length` | `engine_backend` and `awg_version` ≤ 200 characters (00047) |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_node_status_pkey` | `(node_id)` | join from `vpn_nodes`, heartbeat `FOR UPDATE`; also the FK cascade |
| `vpn_node_status_heartbeat_idx` | `(last_heartbeat_at) WHERE last_heartbeat_at IS NOT NULL` | health sweep (`last_heartbeat_at < now() - 45 s`) |

### `vpn_node_enrolment_tokens`

Single-use enrolment tokens (`rvn_enrol_` + 43 base64url characters; the
plaintext is returned once and never stored). Issuing a token revokes the
node's previous unused one. A token for an enrolled node allows re-enrolment.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `node_id` | uuid | no | | FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `token_hash` | bytea | no | | SHA-256 of the token, exactly 32 bytes. Unique. |
| `created_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `created_at` | timestamptz | no | `now()` | |
| `expires_at` | timestamptz | no | | `> created_at`. The application sets `now() + 1 hour`. |
| `used_at` | timestamptz | yes | | Set when an enrolment consumes the token |
| `revoked_at` | timestamptz | yes | | Set when a newer token replaces it |

Constraints:

| Name | Rule |
|---|---|
| `vpn_node_enrolment_tokens_hash_length` | `octet_length(token_hash) = 32` |
| `vpn_node_enrolment_tokens_expiry_valid` | `expires_at > created_at` |
| `vpn_node_enrolment_tokens_single_outcome` | `used_at IS NULL OR revoked_at IS NULL` (a token is used or revoked, never both) |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_node_enrolment_tokens_pkey` | `(id)` | consuming the token (`UPDATE … WHERE id`) |
| `vpn_node_enrolment_tokens_hash_uq` | UNIQUE `(token_hash)` | token lookup at registration |
| `vpn_node_enrolment_tokens_one_live_uq` | UNIQUE `(node_id) WHERE used_at IS NULL AND revoked_at IS NULL` | invariant: at most one unused, unrevoked token per node (expired ones count until revoked or pruned); revoking the previous token when a new one is issued |
| `vpn_node_enrolment_tokens_node_idx` | `(node_id)` | FK `ON DELETE CASCADE` from `vpn_nodes` |
| `vpn_node_enrolment_tokens_created_by_idx` | `(created_by) WHERE created_by IS NOT NULL` | FK `ON DELETE SET NULL` |
| `vpn_node_enrolment_tokens_expires_idx` | `(expires_at)` | retention (`node_heartbeat_prune`) |

There is no full index on `node_id`: the cascade from `vpn_nodes` scans the
table (it is small and pruned).

### `vpn_node_certificates`

Client certificates issued to nodes. Revocation sets `revoked_at`, and
`Authenticate` checks the row on every gateway call. Rows are deleted only
with their node, by `DELETE /admin/nodes/{id}`, which accepts only a node
that never enrolled or is decommissioned (its certificates revoked) and that
no customer used ([nodes.md](../modules/nodes.md#deleting-an-unused-node)).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `node_id` | uuid | no | | FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `serial` | text | no | | Lower-case hex serial number, `^[0-9a-f]{1,64}$` (random 127-bit values). Unique per `issuer`. |
| `fingerprint` | bytea | no | | SHA-256 of the certificate DER, exactly 32 bytes. Unique (identity lookup on every call). |
| `spki_fingerprint` | bytea | no | | SHA-256 of the SubjectPublicKeyInfo, exactly 32 bytes. Unique across all rows, revoked or not: every certificate needs a new key. |
| `issuer` | text | no | | Issuer DN (`pkix.Name.String()`), 1…500 chars |
| `not_before` | timestamptz | no | | |
| `not_after` | timestamptz | no | | `> not_before` |
| `issued_via` | text | no | | `enrolment`, `renewal` |
| `created_at` | timestamptz | no | `now()` | |
| `revoked_at` | timestamptz | yes | | Set together with `revoked_reason` |
| `revoked_reason` | text | yes | | `admin`, `superseded` (renewal), `re_enrolled` |
| `revoked_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL**. Only on a revoked row (set by the admin revocation). |

Constraints:

| Name | Rule |
|---|---|
| `vpn_node_certificates_serial_format` | `serial ~ '^[0-9a-f]{1,64}$'` |
| `vpn_node_certificates_fingerprint_length` | `octet_length(fingerprint) = 32` |
| `vpn_node_certificates_spki_length` | `octet_length(spki_fingerprint) = 32` |
| `vpn_node_certificates_issuer_length` | `length(issuer)` 1…500 |
| `vpn_node_certificates_validity` | `not_after > not_before` |
| `vpn_node_certificates_issued_via_valid` | `issued_via IN ('enrolment', 'renewal')` |
| `vpn_node_certificates_revoked_consistency` | `revoked_at` and `revoked_reason` both NULL or both set |
| `vpn_node_certificates_revoked_reason_valid` | `revoked_reason IS NULL OR` reason enum |
| `vpn_node_certificates_revoked_by_only_when_revoked` | `revoked_by IS NULL OR revoked_at IS NOT NULL` |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_node_certificates_pkey` | `(id)` | renewal and admin revocation (`FOR UPDATE`) |
| `vpn_node_certificates_fingerprint_uq` | UNIQUE `(fingerprint)` | `Authenticate` on every gateway call |
| `vpn_node_certificates_spki_uq` | UNIQUE `(spki_fingerprint)`, **not partial** | a key is used for one certificate only (violation mapped to `nodes.ErrKeyReused`) |
| `vpn_node_certificates_serial_uq` | UNIQUE `(issuer, serial)` | serial uniqueness per issuing CA |
| `vpn_node_certificates_node_idx` | `(node_id, created_at DESC, id DESC)` | a node's certificates, newest first (same order as the query); revoking a node's active certificates on renewal and re-enrolment; FK from `vpn_nodes` |
| `vpn_node_certificates_revoked_by_idx` | `(revoked_by) WHERE revoked_by IS NOT NULL` | FK `ON DELETE SET NULL` |

### `vpn_node_heartbeats`

Heartbeat samples (time series). Pruned after 7 days (see Retention below).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK (`GENERATED ALWAYS`) |
| `node_id` | uuid | no | | FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `received_at` | timestamptz | no | `now()` | Also written to `vpn_node_status.last_heartbeat_at` |
| `engine_status` | text | no | | `ok`, `degraded`, `down` |
| `engine_message` | text | yes | | 1…200 chars (empty messages are stored as NULL) |
| `cpu_percent` | real | no | | 0…100 |
| `memory_used_bytes` | bigint | no | | ≥ 0, ≤ `memory_total_bytes` |
| `memory_total_bytes` | bigint | no | | |
| `rx_bytes_per_sec` | bigint | no | | ≥ 0 |
| `tx_bytes_per_sec` | bigint | no | | ≥ 0 |
| `active_peers` | integer | no | | ≥ 0 |
| `uptime_seconds` | bigint | no | | ≥ 0 |
| `round_trip_ms` | integer | yes | | the node's latency: how long the Agent's previous Heartbeat call took; NULL when not reported; 0–60000 (00038) |
| `load_1m`, `load_5m`, `load_15m` | real | yes | | load averages, 0–10000 (00040) |
| `swap_used_bytes`, `swap_total_bytes` | bigint | yes | | swap; total 0 when the host has none (00040) |
| `disk_used_bytes`, `disk_total_bytes` | bigint | yes | | the root filesystem as df shows it (00040). The seven host columns are all NULL (not reported) or all set |

Constraints:

| Name | Rule |
|---|---|
| `vpn_node_heartbeats_engine_status_valid` | `engine_status IN ('ok', 'degraded', 'down')` |
| `vpn_node_heartbeats_engine_message_length` | `engine_message IS NULL OR length` 1…200 |
| `vpn_node_heartbeats_cpu_range` | `cpu_percent BETWEEN 0 AND 100` |
| `vpn_node_heartbeats_memory_valid` | `memory_used_bytes >= 0 AND memory_total_bytes >= memory_used_bytes` |
| `vpn_node_heartbeats_rates_valid` | `rx_bytes_per_sec >= 0 AND tx_bytes_per_sec >= 0` |
| `vpn_node_heartbeats_peers_valid` | `active_peers >= 0` |
| `vpn_node_heartbeats_uptime_valid` | `uptime_seconds >= 0` |
| `vpn_node_heartbeats_round_trip_valid` | `round_trip_ms IS NULL OR round_trip_ms BETWEEN 0 AND 60000` (`NOT VALID`, 00038) |
| `vpn_node_heartbeats_host_complete` | the seven host columns are all NULL or all set (`NOT VALID`, 00040) |
| `vpn_node_heartbeats_load_valid` | loads 0–10000 (`NOT VALID`, 00040) |
| `vpn_node_heartbeats_swap_valid` | `0 <= swap_used_bytes <= swap_total_bytes` (`NOT VALID`, 00040) |
| `vpn_node_heartbeats_disk_valid` | `disk_total_bytes > 0`, `0 <= disk_used_bytes <= disk_total_bytes` (`NOT VALID`, 00040) |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_node_heartbeats_pkey` | `(id)` | batched prune (`DELETE … WHERE id IN (…)`) |
| `vpn_node_heartbeats_node_idx` | `(node_id, received_at DESC, id DESC)` | latest sample per node (`LEFT JOIN LATERAL … ORDER BY received_at DESC, id DESC LIMIT 1`); a node's recent heartbeats (same order, no sort); FK from `vpn_nodes` |
| `vpn_node_heartbeats_received_idx` | `(received_at)` | retention |

### Foreign keys

| Name | Column | References | ON DELETE |
|---|---|---|---|
| `vpn_nodes_created_by_fkey` | `vpn_nodes.created_by` | `users(id)` | SET NULL |
| `vpn_node_status_node_id_fkey` | `vpn_node_status.node_id` | `vpn_nodes(id)` | CASCADE |
| `vpn_node_enrolment_tokens_node_id_fkey` | `vpn_node_enrolment_tokens.node_id` | `vpn_nodes(id)` | CASCADE |
| `vpn_node_enrolment_tokens_created_by_fkey` | `vpn_node_enrolment_tokens.created_by` | `users(id)` | SET NULL |
| `vpn_node_certificates_node_id_fkey` | `vpn_node_certificates.node_id` | `vpn_nodes(id)` | CASCADE |
| `vpn_node_certificates_revoked_by_fkey` | `vpn_node_certificates.revoked_by` | `users(id)` | SET NULL |
| `vpn_node_heartbeats_node_id_fkey` | `vpn_node_heartbeats.node_id` | `vpn_nodes(id)` | CASCADE |

The names are PostgreSQL's defaults (the migration does not name its foreign
keys). The application never deletes nodes; the cascades only matter for
manual deletion.

Triggers: `vpn_nodes_set_updated_at` (`BEFORE UPDATE … FOR EACH ROW EXECUTE FUNCTION set_updated_at()`).
The other four tables have no `updated_at` and no triggers.

### Retention

The worker task `node_heartbeat_prune` (`nodes.Service.Prune`, hourly):

- deletes `vpn_node_heartbeats` rows with `received_at` older than 7 days, in
  batches of 10 000 rows (`DELETE … WHERE id IN (SELECT id … LIMIT 10000)`,
  repeated until a batch is short);
- deletes `vpn_node_enrolment_tokens` rows whose `expires_at` is more than
  7 days in the past, used or not, in one statement.

`vpn_nodes`, `vpn_node_status` and `vpn_node_certificates` are not pruned.

Seeded rows: none.

Down: drops `vpn_node_heartbeats`, `vpn_node_certificates`,
`vpn_node_enrolment_tokens`, `vpn_node_status`, then `vpn_nodes` (indexes and
the trigger go with their tables).

### Useful operator queries

```sql
-- Fleet by health and administrative state
SELECT s.health, s.health_reason, n.admin_state, count(*)
FROM vpn_nodes n JOIN vpn_node_status s ON s.node_id = n.id
GROUP BY 1, 2, 3 ORDER BY 1, 2, 3;

-- Active certificates of one node
SELECT serial, issued_via, not_before, not_after
FROM vpn_node_certificates
WHERE node_id = $1 AND revoked_at IS NULL AND not_after > now()
ORDER BY created_at DESC;
```

---

## 00012_node_permissions

File: `migrations/00012_node_permissions.sql`. Design:
[admin-rbac](../modules/admin-rbac.md), [nodes](../modules/nodes.md).

No schema change. Extends the permission catalogue (kept equal to
`internal/admin/permissions.go` by `TestCatalogueMatchesDatabase`) and grants
the new permissions to system roles.

Seeded permissions (3, 20 in total):

| Permission | Description |
|---|---|
| `nodes:read` | View VPN nodes, their certificates and health |
| `nodes:write` | Create and edit VPN nodes and change their administrative state |
| `nodes:enrol` | Issue node enrolment tokens and revoke node certificates |

Grants (`role_permissions`):

| Role | Receives |
|---|---|
| `superadmin` | all three |
| `admin` | all three |
| `support` | `nodes:read` |
| `reseller`, `customer` | none |

Down: deletes the `role_permissions` rows for the three permissions first (the
FK from `role_permissions.permission` is `ON DELETE RESTRICT`), then the three
`permissions` rows.

---

## 00013_provisioning

File: `migrations/00013_provisioning.sql`. Design:
[vpn-provisioning](../modules/vpn-provisioning.md), [ipam](../modules/ipam.md),
[sessions](../modules/sessions.md), [scheduler](../modules/scheduler.md),
[ADR-0019](../architecture/architecture-decisions/0019-agent-command-mailbox.md).

**Changes to existing tables:**
- `vpn_nodes_max_peers_range` becomes `max_peers BETWEEN 1 AND 20000`
  (was 100000), so a full `Reconcile` fits one 4 MiB message. **Up fails**
  if a node has `max_peers > 20000`; lower it first.
- `vpn_node_status` gains `stream_gateway` (text, 1…200 characters) and
  `stream_seen_at` (timestamptz). They are set together, both or neither
  (`vpn_node_status_stream_consistency`): the gateway holding the node's
  `Connect` stream, refreshed every 20 s while it is open.

### `vpn_node_engines`

What the Agent last reported about its VPN engine (heartbeat `EngineInfo`).
Since [00023](#00023_engines_ipv6_tiers): one row per engine, with
`engine_id`, `ipv6_subnet` and `withdrawn_at`.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `node_id` | uuid | no | | PK (`(node_id, engine_id)` since 00023). FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `kind` | text | no | | `amneziawg` |
| `server_public_key` | bytea | no | | exactly 32 bytes |
| `listen_port` | integer | no | | 1…65535 |
| `ipv4_subnet` | cidr | no | | IPv4 (`vpn_node_engines_subnet_v4`); the scheduler requires the node's pool to equal it |
| `params` | jsonb | no | `'{}'` | JSON object of AmneziaWG parameters, validated by the application (`internal/nodes/amneziawg.go`); at most 8192 bytes as text |
| `reported_at` | timestamptz | no | `now()` | |

### `ip_pools`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `node_id` | uuid | no | | FK → `vpn_nodes(id)` **ON DELETE CASCADE**. Unique with `family` (`ip_pools_node_family_uq`; with `engine_id` and `family` since 00023). |
| `family` | smallint | no | | `4` only (`ip_pools_family_supported`; `4` or `6` since 00023); equals `family(cidr)` |
| `cidr` | cidr | no | | `/16`…`/29` (`ip_pools_prefix_range`; IPv6 `/64`…`/120` since 00023). The private-range rule is checked by the application. |
| `created_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `ip_pools_set_updated_at` |

### `vpn_peers`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK. The application supplies a UUIDv7. Also the Agent's `peer_id` and the API's connection ID. |
| `user_id`, `device_id`, `device_key_id`, `node_id`, `pool_id` | uuid | no | | FKs → `users`, `devices`, `device_keys`, `vpn_nodes`, `ip_pools`, all **ON DELETE RESTRICT** |
| `address` | inet | no | | IPv4 `/32` (`vpn_peers_address_host`). 00023 adds `engine_id`, `pool_v6_id` and `address_v6`. |
| `status` | text | no | `'provisioning'` | `provisioning`, `active`, `revoking`, `revoked`, `failed` |
| `generation` | bigint | no | 1 | ≥ 1; incremented by a revocation request |
| `applied_generation` | bigint | no | 0 | 0 … `generation`; the generation the Agent confirmed |
| `revoke_reason` | text | yes | | Set exactly for `revoking` and `revoked`. One of `disconnected`, `moved`, `admin`, `device_revoked`, `key_rotated`, `subscription_suspended`, `subscription_ended`, `account_suspended`, `account_deleted`, `bandwidth_exceeded` (00017), `idle` (00024). |
| `last_error` | text | yes | | Last command error, 1…500 characters |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `vpn_peers_set_updated_at` |
| `activated_at` | timestamptz | yes | | required when `active` |
| `last_used_at` | timestamptz | no | `now()` | 00024: start of the peer's idle clock. Set when a connect creates or returns the peer, and again by the heartbeat that ends a time of more than 5 minutes in which the peer's node could not report handshakes (ADR-0028, amendment of 2026-12-13); with the latest handshake it decides the idle sweep. Read by the sweep only; not part of any API. Index `vpn_peers_active_last_used_idx` (active peers). |
| `revoke_requested_at` | timestamptz | yes | | set exactly for `revoking` and `revoked` |
| `revoked_at` | timestamptz | yes | | set exactly for `revoked`; starts the address quarantine |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_peers_one_live_per_device_uq` | UNIQUE `(device_id) WHERE status IN ('provisioning', 'active')` | one connection per device |
| `vpn_peers_live_address_uq` | UNIQUE `(pool_id, address) WHERE status IN ('provisioning', 'active', 'revoking')` | no duplicate addresses on a node |
| `vpn_peers_node_live_idx` | `(node_id, status)` over live statuses | scheduler capacity counts, reconcile snapshots, session checks |
| `vpn_peers_pool_released_idx` | `(pool_id, address) WHERE status IN ('revoked', 'failed')` | IPAM quarantine |
| `vpn_peers_user_idx`, `vpn_peers_device_idx`, `vpn_peers_node_idx` | `(…, created_at DESC)` | listings, revocation fan-out; `vpn_peers_device_idx` (with `vpn_peers_device_key_idx`) also serves the fleet probes by device and key below |
| `vpn_peers_device_key_idx` | `(device_key_id)` | key-level fan-out, FK; the fleet coverage count (`vpn_fleet_health`) and the fleet renewal batches probe a device's installations by device and key, once per device (ADR-0048 decision 50 and the Phase 3 load-test fixes) |

### `vpn_peer_events`

Peer history.

| Column | Type | Notes |
|---|---|---|
| `id` | bigint identity | PK |
| `peer_id` | uuid | FK → `vpn_peers(id)` **ON DELETE CASCADE** |
| `event` | text | `requested`, `activated`, `revoke_requested`, `revoked`, `failed`, `command_failed`, `reconciled` |
| `from_status`, `to_status` | text | `from_status` null for `requested` |
| `generation` | bigint | |
| `detail` | text | 1…500 characters, optional (reason, error or snapshot ID) |
| `created_at` | timestamptz | |

Index: `vpn_peer_events_peer_idx (peer_id, id)`.

### `agent_commands`

The command mailbox between workers and node gateways.

| Column | Type | Notes |
|---|---|---|
| `id` | uuid | PK, the `command_id` (UUIDv7) |
| `node_id` | uuid | FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `kind` | text | `ensure_peer`, `revoke_peer`, `reconcile` |
| `message` | bytea | serialized `ConnectResponse`, 1 B…4 MiB |
| `status` | text | `pending` → `sent` → `completed`, or `expired` |
| `created_at`, `expires_at` | timestamptz | `expires_at > created_at` (20 s deadline) |
| `sent_at`, `sent_by` | timestamptz, text | set together, by the gateway that sent it |
| `completed_at`, `result_status`, `result` | timestamptz, text, bytea | set exactly when `completed`. `result_status` is `ok`, `invalid_argument`, `unavailable`, `failed_precondition` or `internal`; `result` is a serialized `CommandResult`, ≤ 4 MiB. |

Indexes: `agent_commands_pending_idx (node_id, created_at) WHERE status = 'pending'`
(gateway claims), `agent_commands_created_idx (created_at)` (pruning after
24 h).

### `vpn_sessions`

| Column | Type | Null | Notes |
|---|---|---|---|
| `id` | uuid | no | PK |
| `peer_id`, `user_id`, `device_id`, `node_id` | uuid | no | FKs **ON DELETE RESTRICT** |
| `started_at`, `last_handshake_at` | timestamptz | no | `last_handshake_at >= started_at` |
| `ended_at` | timestamptz | yes | `>= started_at` |
| `end_reason` | text | yes | `timeout` or `peer_revoked`; set exactly when `ended_at` is |
| `first_ip`, `last_ip` | inet | yes | 00081: the address the device connected from, first and latest reported; set together. Personal data |
| `first_country`, `last_country` | text | yes | 00081: country of that address (`^[A-Z]{2}$`), only with it |

Indexes:
- `vpn_sessions_one_open_per_peer_uq`: UNIQUE `(peer_id) WHERE ended_at IS NULL`.
- `vpn_sessions_open_handshake_idx`: `(last_handshake_at) WHERE ended_at IS NULL`, for the sweep.
- `vpn_sessions_peer_handshake_idx` (00024): `(peer_id, last_handshake_at DESC)`, for the idle peer sweep.
- `vpn_sessions_origin_ended_idx` (00082): `(ended_at) WHERE ended_at IS NOT NULL AND first_ip IS NOT
  NULL`, for the retention of the addresses.
- `vpn_sessions_user_idx`, `vpn_sessions_node_idx`: `(…, started_at DESC)`.
- `vpn_sessions_device_idx`: `(device_id)`.
- `vpn_sessions_device_origin_idx` (00082): `(device_id, last_handshake_at DESC) WHERE last_ip IS NOT NULL`, for the device views.

Down: drops the five new tables, removes the stream columns, and restores
`max_peers` 1…100000.

### Retention

- `agent_commands`: pruned after 24 h by the worker task
  `agent_command_prune`.
- `vpn_peers`: kept (usage and session rows refer to them).
  `vpn_peer_events` and ended `vpn_sessions`: pruned after 180 days by the
  `data_retention` task since Phase 7 ([00021](#00021_retention)).
- `vpn_node_changes` (00048): pruned after 7 days by `data_retention`,
  except what a sync node still needs; sealed rows go after four windows
  whatever the node ([00048](#00048_node_sync)).

---

## 00014_vpn_permissions

File: `migrations/00014_vpn_permissions.sql`. No schema change.

Seeded permissions (2, 22 in total):

| Permission | Description |
|---|---|
| `peers:read` | View VPN peers (device connections on nodes), their history and VPN sessions |
| `peers:revoke` | Revoke VPN peers |

`superadmin`, `admin` and `support` receive both. VPN sessions are read with
`peers:read`; the Phase 2 `sessions:read` is about sign-in sessions.

Down: deletes the grants, then the two permissions.


## 00015_billing_payments

File: `migrations/00015_billing_payments.sql`. Design:
[billing](../modules/billing.md), [payments](../modules/payments.md),
[ADR-0020](../architecture/architecture-decisions/0020-payment-provider-interface-and-ledgers.md).

All money columns are `bigint` minor units with a three-letter upper-case
ISO 4217 currency (`^[A-Z]{3}$`). Single amounts are bounded to
0…10¹² (ledger rows ±10¹²).

**Changes to existing tables:**
- `subscriptions_source_valid` now allows `admin`, `payment`, `voucher` and
  `reseller`.

**New function:**
- `ledger_reject_change()` raises `insufficient_privilege`. It is attached
  as `BEFORE UPDATE OR DELETE` (row) and `BEFORE TRUNCATE` (statement)
  triggers to the append-only tables: `transactions` and `invoice_lines`
  here, and `reseller_transactions` and `usage_ledger` in later migrations.

### `invoices`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `number` | bigint | no | identity | Unique (`invoices_number_uq`); shown on receipts |
| `user_id` | uuid | no | | FK → `users(id)` **ON DELETE RESTRICT** |
| `status` | text | no | `'open'` | `open`, `paid`, `void`, `refunded` |
| `currency` | text | no | | ISO 4217 |
| `total_minor` | bigint | no | | 0…10¹² |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `invoices_set_updated_at` |
| `paid_at` | timestamptz | yes | | set exactly for `paid` and `refunded` |
| `voided_at` | timestamptz | yes | | set exactly for `void` |
| `refunded_at` | timestamptz | yes | | set exactly for `refunded` |

Indexes:
- `invoices_user_idx` on `(user_id, id DESC)`;
- `invoices_list_idx` on `(id DESC)`;
- `invoices_open_idx` on `(created_at) WHERE status = 'open'`.

### `invoice_lines` (append-only)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint | no | identity | PK |
| `invoice_id` | uuid | no | | FK → `invoices(id)` **RESTRICT** |
| `kind` | text | no | | `plan` |
| `plan_id` | uuid | yes | | FK → `plans(id)` **RESTRICT**; required for `plan` |
| `description` | text | no | | 1…200 characters |
| `quantity` | integer | no | | 1…1000 |
| `unit_minor` / `amount_minor` | bigint | no | | `amount_minor = unit_minor × quantity` (`invoice_lines_amount_matches`) |
| `duration_days` | integer | yes | | the term bought, 1…3660; required for `plan` |

### `payments`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `invoice_id`, `user_id` | uuid | no | | FKs **RESTRICT** |
| `provider` | text | no | | `^[a-z][a-z0-9_]{1,31}$`; `manual` for payments recorded by administrators, `wallet` for those paid with the customer's balance (ADR-0054) |
| `provider_ref` | text | yes | | 1…200 characters; the provider's payment ID, or the administrator's reference as it was typed. Unique per provider (`payments_provider_ref_uq`). |
| `amount_minor`, `currency` | | no | | what the invoice expects |
| `status` | text | no | `'pending'` | `pending`, `succeeded`, `failed`, `review`, `refunded`, `returned` (money held for review, refunded in full without being applied) |
| `checkout_url` | text | yes | | 1…2000 characters |
| `failure_reason` | text | yes | | 1…500 characters; set exactly with `failed_at`, which is set exactly for `failed` |
| `review_reason` | text | yes | | 1…500 characters; set exactly for `review` and `returned` (which keeps it) |
| `received_minor`, `received_currency` | | yes | | Both or neither. Required for `succeeded`, `refunded`, `review` and `returned`. |
| `refunded_minor` | bigint | no | 0 | 0…`received_minor`. Non-zero only for `succeeded`, `refunded` or `returned`; equals `received_minor` for `refunded` and `returned`. |
| `recorded_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `payments_set_updated_at` |
| `succeeded_at` | timestamptz | yes | | set exactly for `succeeded` and `refunded` |
| `failed_at` | timestamptz | yes | | see `failure_reason` |

Indexes:
- **`payments_one_success_per_invoice_uq`:** UNIQUE `(invoice_id) WHERE
  status IN ('succeeded', 'refunded')`. An invoice is settled at most once.
- Lists: `payments_user_idx`, `payments_list_idx`, `payments_invoice_idx`.
- Work queues: `payments_review_idx`, `payments_pending_idx`.
- `payments_recorded_by_idx`.
- `payments_manual_reference_key_idx` (00076): `(payment_reference_key(provider_ref))
  WHERE provider = 'manual'`. Not unique: the application refuses a second
  manual payment with the same key.

### `payment_events`

Verified webhook events, with normalised fields only (never the raw
payload).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint | no | identity | PK; the `payments.process` job payload |
| `provider` | text | no | | as in `payments` |
| `provider_event_id` | text | no | | 1…200 characters. UNIQUE with `provider` (`payment_events_dedup_uq`), which deduplicates redeliveries. |
| `type` | text | no | | `payment.succeeded`, `payment.failed` |
| `provider_ref` | text | no | | 1…200 characters |
| `payment_id` | uuid | yes | | FK → `payments(id)` **RESTRICT**; set once the payment is found |
| `received_at` | timestamptz | no | `now()` | |
| `processed_at`, `outcome` | | yes | | Set together. `outcome` is one of `succeeded`, `failed`, `review`, `already_processed`, `unknown_payment`, `still_pending`, `ignored`. |

### `transactions` (append-only)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint | no | identity | PK |
| `user_id`, `invoice_id`, `payment_id` | uuid | no | | FKs **RESTRICT** |
| `kind` | text | no | | `payment` (amount ≥ 0) or `refund` (amount < 0) (`transactions_sign`) |
| `amount_minor` | bigint | no | | ±10¹² |
| `currency` | text | no | | ISO 4217 |
| `description` | text | no | | 1…200 characters |
| `actor_id` | uuid | yes | | No FK, as in `audit_logs` |
| `created_at` | timestamptz | no | `now()` | |

Indexes:
- `transactions_one_payment_uq`: UNIQUE `(payment_id) WHERE kind =
  'payment'`;
- `transactions_user_idx`, `transactions_invoice_idx`,
  `transactions_payment_idx`.

**Down** drops the five tables and the function, then restores
`source IN ('admin')`. It **fails** if a subscription has another source.
It **destroys financial records**, so use it in development only.

## 00016_vouchers_resellers

File: `migrations/00016_vouchers_resellers.sql`. Design:
[vouchers](../modules/vouchers.md), [reseller](../modules/reseller.md).

### `resellers`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK → `users(id)` **RESTRICT**; unique (`resellers_user_uq`) |
| `name` | text | no | | 1…100 characters |
| `status` | text | no | `'active'` | `active`, `suspended` |
| `currency` | text | no | | wallet currency |
| `balance_minor` | bigint | no | 0 | **0**…10¹⁵ (`resellers_balance_range`): prepaid, never negative |
| `suspended_at`, `suspend_reason` | | yes | | Set exactly when `suspended`; the reason is 1…500 characters |
| `created_by` | uuid | yes | | FK → `users(id)` **SET NULL** |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `resellers_set_updated_at` |

### `reseller_plans`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `reseller_id` | uuid | no | | FK **ON DELETE CASCADE**; part of the PK |
| `plan_id` | uuid | no | | FK **RESTRICT**; part of the PK |
| `wholesale_minor` | bigint | no | | 0…10¹², in the wallet currency |
| `retail_minor` | bigint | yes | | `wholesale_minor`…10¹² |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger |

### `reseller_customers`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `user_id` | uuid | no | | PK (one reseller per customer). FK **RESTRICT**. |
| `reseller_id` | uuid | no | | FK **RESTRICT**. Index `(reseller_id, created_at DESC, user_id)`. |
| `created_at` | timestamptz | no | `now()` | |

### `voucher_batches`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `plan_id` | uuid | no | | FK **RESTRICT** |
| `reseller_id` | uuid | yes | | FK **RESTRICT**; `NULL` for an administrator's batch |
| `count` | integer | no | | 1…1000 |
| `expires_at` | timestamptz | no | | after `created_at` |
| `note` | text | yes | | 1…500 characters |
| `created_by` | uuid | yes | | FK **SET NULL** |
| `created_at` | timestamptz | no | `now()` | |
| `revoked_at` | timestamptz | yes | | |

### `vouchers`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `batch_id` | uuid | no | | FK **RESTRICT** |
| `code_hash` | bytea | no | | SHA-256 of the normalised code, 32 bytes. Unique (`vouchers_code_hash_uq`). The code itself is never stored. |
| `code_hint` | text | no | | last 4 symbols, `^[0-9A-Z]{4}$` |
| `status` | text | no | `'available'` | `available`, `redeemed`, `revoked` |
| `redeemed_at`, `redeemed_by`, `subscription_id` | | yes | | Set together, exactly when `redeemed`. FKs **RESTRICT**. |
| `revoked_at` | timestamptz | yes | | set exactly when `revoked` |

### `reseller_transactions` (append-only)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint | no | identity | PK |
| `reseller_id` | uuid | no | | FK **RESTRICT** |
| `kind` | text | no | | `credit` (> 0), `adjustment` (≠ 0), `subscription` and `voucher_batch` (≤ 0) |
| `amount_minor` | bigint | no | | signed |
| `balance_after` | bigint | no | | 0…10¹⁵ |
| `currency` | text | no | | |
| `plan_id`, `quantity`, `unit_wholesale_minor` | | yes | | Set exactly for purchases; `amount_minor = −unit × quantity`; quantity is 1…1000 |
| `retail_minor`, `margin_minor` | bigint | yes | | Informational |
| `subscription_id`, `customer_id` | uuid | yes | | Required for `subscription` |
| `voucher_batch_id` | uuid | yes | | Required for `voucher_batch` |
| `description` | text | no | | 1…500 characters |
| `actor_id` | uuid | yes | | No FK |
| `created_at` | timestamptz | no | `now()` | |

`reseller_transactions_purchase_consistency` ties the reference columns to
the kind. Indexes cover the reseller (`id DESC`) and every reference.

**Down** drops the six tables. Use it in development only.

## 00017_usage

File: `migrations/00017_usage.sql`. Design: [usage](../modules/usage.md),
[ADR-0021](../architecture/architecture-decisions/0021-reset-safe-usage-accounting.md).

**Changes to existing tables:**
- `vpn_peers_revoke_reason_valid` adds `bandwidth_exceeded`.

### `usage_counters`

The last accepted sample per peer.

| Column | Type | Null | Notes |
|---|---|---|---|
| `peer_id` | uuid | no | PK. FK → `vpn_peers(id)` **RESTRICT**. |
| `epoch`, `sequence`, `rx_bytes`, `tx_bytes` | bigint | no | all ≥ 0 |
| `reported_at` | timestamptz | no | |

### `usage_ledger` (append-only)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint | no | identity | PK |
| `peer_id`, `user_id`, `device_id`, `node_id` | uuid | no | | FKs **RESTRICT** |
| `subscription_id` | uuid | yes | | the subscription the traffic counted against |
| `epoch`, `sequence` | bigint | no | | UNIQUE with `peer_id` (`usage_ledger_report_uq`) |
| `rx_bytes`, `tx_bytes` | bigint | no | | the **delta**, ≥ 0 |
| `reset` | boolean | no | false | a counter went down within the epoch |
| `recorded_at` | timestamptz | no | `now()` | |

Indexes:
- `(user_id, recorded_at)`;
- `(node_id, recorded_at)`;
- `device_id`;
- `subscription_id`.

### `usage_daily`

| Column | Type | Null | Notes |
|---|---|---|---|
| `user_id`, `device_id` | uuid | no | FKs **RESTRICT** |
| `day` | date | no | UTC day |
| `rx_bytes`, `tx_bytes` | bigint | no | ≥ 0 |

The PK is `(user_id, day, device_id)`. Indexes on `day` and `device_id`.

### `usage_terms`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `subscription_id` | uuid | no | | FK **RESTRICT**; part of the PK |
| `term` | integer | no | | ≥ 0; part of the PK |
| `bytes` | bigint | no | | ≥ 0 |
| `limit_bytes` | bigint | yes | | > 0; the snapshot's limit |
| `exceeded_at` | timestamptz | yes | | only when `limit_bytes` is set and `bytes ≥ limit_bytes` |
| `updated_at` | timestamptz | no | `now()` | |

**Down** restores the revoke reasons, then drops the tables. It **fails**
if a peer has `bandwidth_exceeded`.

## 00018_notifications

File: `migrations/00018_notifications.sql`. Design:
[notifications](../modules/notifications.md).

### `notifications`

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK **RESTRICT** |
| `template` | text | no | | `subscription_expiring`, `payment_receipt`, `payment_refunded`, `voucher_redeemed`, `bandwidth_limit_reached`, `password_changed`, `mfa_enabled`, `mfa_disabled`; `new_sign_in`, `refresh_token_reused` (00026); `vpn_configuration_changed` (00035); `wallet_topped_up`, `wallet_topup_rejected` (00076); `subscription_renewed`, `renewal_needs_money`, `renewal_needs_agreement` (00077) |
| `channel` | text | no | `'email'` | `email`, `push` |
| `dedup_key` | text | no | | 1…200 characters. UNIQUE with `user_id` and `template` (`notifications_dedup_uq`). |
| `data` | jsonb | no | `'{}'` | a JSON object, at most 4096 bytes as text |
| `status` | text | no | `'pending'` | `pending`, `sent`, `failed`, `skipped` |
| `attempts` | integer | no | 0 | ≥ 0 |
| `last_error` | text | yes | | 1…500 characters |
| `created_at` | timestamptz | no | `now()` | |
| `sent_at` | timestamptz | yes | | set exactly for `sent` |
| `read_at` | timestamptz | yes | | |

Indexes:
- `notifications_user_idx` on `(user_id, id DESC)`;
- `notifications_unread_idx` on `(user_id) WHERE read_at IS NULL`.

## 00019_business_permissions

File: `migrations/00019_business_permissions.sql`. No schema change.

Seeded permissions (8, 30 in total):

| Permission | Description |
|---|---|
| `payments:read` | View invoices, payments and the transaction ledger |
| `payments:write` | Record manual payments, approve payments held for review, top up and correct customers' wallets, and set the numbers customers send money to (the wallets since 00076) |
| `payments:refund` | Refund payments |
| `vouchers:read` | View voucher batches and voucher status |
| `vouchers:write` | Create and revoke voucher batches |
| `resellers:read` | View resellers, their wallets, plans and customers |
| `resellers:write` | Create, suspend and edit resellers, credit or adjust their wallets and set their plans |
| `usage:read` | View users' traffic usage |

`superadmin` and `admin` receive all eight. `support` receives the four
`:read` permissions.

Down: deletes the grants, then the permissions.

## 00020_app_role

File: `migrations/00020_app_role.sql`. No tables change. Design:
[ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md).

- **The group role.** It creates the cluster-wide NOLOGIN role
  `routevpn_app` if it is missing; this needs CREATEROLE. The login role
  the services use is created by `migrate up` (`DATABASE_APP_USER`).
- **Database access.** CONNECT and TEMPORARY on the database are revoked
  from PUBLIC, and CONNECT alone is granted to `routevpn_app` (no temporary
  tables, see 00021), when the migrating role owns
  the database (otherwise a notice, and no change). PUBLIC has no CREATE on
  the `public` schema; `routevpn_app` gets USAGE.

| Objects | `routevpn_app` privileges |
|---|---|
| Every table, and those created later (default privileges) | SELECT, INSERT, UPDATE, DELETE |
| `audit_logs`, `subscription_history`, `transactions`, `invoice_lines`, `reseller_transactions`, `usage_ledger` | **SELECT, INSERT** only |
| `goose_db_version` | SELECT only |
| Every sequence, and those created later | USAGE, SELECT |

There are no TRUNCATE, REFERENCES or TRIGGER privileges, and no DDL. A new
append-only table must revoke UPDATE and DELETE in its migration;
`TestAppRolePrivileges` fails otherwise.

**Down** revokes these privileges and restores PUBLIC's CONNECT. The
cluster-wide role is left in place, because other databases may use it.

## 00021_retention

File: `migrations/00021_retention.sql`. Design:
[ADR-0023](../architecture/architecture-decisions/0023-data-retention.md).

**Indexes** for the `data_retention` task:
- `usage_ledger (recorded_at)`;
- `notifications (created_at) WHERE status <> 'pending'`;
- `payment_events (processed_at) WHERE processed_at IS NOT NULL`;
- `vpn_sessions (ended_at) WHERE ended_at IS NOT NULL`;
- `vpn_peer_events (created_at)`.

**Functions:**
- `usage_ledger_guard()` replaces `ledger_reject_change()` as the row
  trigger of `usage_ledger` (`usage_ledger_no_update_delete`). It allows a
  DELETE only when the transaction-local setting
  `routevpn.usage_ledger_prune` is `on` **and** the row is older than
  90 days. Everything else raises `insufficient_privilege`, as before.
  TRUNCATE stays rejected by `ledger_reject_change()`.
- `prune_usage_ledger(cutoff timestamptz, max_rows integer) RETURNS bigint`
  is SECURITY DEFINER, with `search_path = pg_catalog, public`.
  - It refuses a cutoff less than 90 days ago, and `max_rows` outside
    1–100 000 (`invalid_parameter_value`).
  - It deletes the oldest rows first, with the setting on.
  - EXECUTE is revoked from PUBLIC and granted to `routevpn_app`.

**Down** drops the function, restores the original trigger and drops the
indexes.

## 00022_backup_catalog

File: `migrations/00022_backup_catalog.sql`. Design:
[ADR-0026](../architecture/architecture-decisions/0026-native-postgresql-pitr.md),
[backup-restore.md](../operations/backup-restore.md).

### `backup_runs`

A catalogue of completed backups. The backup scripts
(`scripts/pitr-backup.sh` for physical base backups, `scripts/backup.sh`
for logical dumps) insert one row per successful run, as the database
owner. The worker exports the newest run per kind
(`routevpn_backup_last_success_timestamp_seconds`, `internal/backups`), so
an alert fires when backups stop. The services only read it.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK |
| `kind` | text | no | | `full`, `incremental`, `logical`; `offsite`, `offsite_wal` (00025) |
| `label` | text | no | | `^[A-Za-z0-9._-]{1,100}$`. Unique (`backup_runs_label_uq`). |
| `started_at` | timestamptz | no | | |
| `finished_at` | timestamptz | no | | `>= started_at` |
| `bytes` | bigint | no | | ≥ 0 |
| `start_lsn` | pg_lsn | yes | | Where WAL replay starts for a physical backup. Null exactly for `logical`, `offsite` and `offsite_wal` (`backup_runs_lsn_matches_kind`). |
| `recorded_at` | timestamptz | no | `now()` | |

Constraints: `backup_runs_kind_valid`, `backup_runs_label_format`,
`backup_runs_label_uq`, `backup_runs_times_ordered`,
`backup_runs_bytes_nonnegative`, `backup_runs_lsn_matches_kind`.

Index: `backup_runs_kind_finished_idx (kind, finished_at DESC)`, for the
newest run per kind.

**Privileges.** INSERT, UPDATE and DELETE are revoked from `routevpn_app`
(00020's default privileges had granted them), so the application role
can only read the table. `TestAppRolePrivileges` pins this, including a
refused INSERT.

Down: drops the table.

## 00023_engines_ipv6_tiers

File: `migrations/00023_engines_ipv6_tiers.sql`. Design:
[ADR-0025](../architecture/architecture-decisions/0025-multi-engine-nodes-ipv6-and-tiers.md),
[nodes](../modules/nodes.md), [ipam](../modules/ipam.md),
[scheduler](../modules/scheduler.md),
[vpn-provisioning](../modules/vpn-provisioning.md).

Several engines per node, IPv6 tunnel addresses, and node tiers. Existing
rows become engine `default`, IPv4 only, tier `standard`.

**Engine IDs.** `engine_id` is `text NOT NULL DEFAULT 'default'` on
`vpn_node_engines`, `ip_pools` and `vpn_peers`, each with a CHECK
`engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$'`
(`vpn_node_engines_engine_id_format`, `ip_pools_engine_id_format`,
`vpn_peers_engine_id_format`). There is no foreign key from pools or peers
to `vpn_node_engines`: a pool can be set before its engine is first
reported.

### `vpn_node_engines` (changed)

| Change | Notes |
|---|---|
| `engine_id` text, default `'default'` | The engine's ID on the node, chosen by the Agent |
| `ipv6_subnet` cidr, nullable | The engine's IPv6 tunnel subnet. IPv6, `/64`…`/120` (`vpn_node_engines_subnet_v6`). Null without IPv6. |
| `withdrawn_at` timestamptz, nullable | Set when the Agent stops reporting the engine; cleared when it reports it again |
| PK `vpn_node_engines_pkey` | `(node_id, engine_id)` (was `(node_id)`) |
| `vpn_node_engines_port_uq` | UNIQUE `(node_id, listen_port) WHERE withdrawn_at IS NULL`: two present engines of a node cannot share a port |

### `ip_pools` (changed)

| Change | Notes |
|---|---|
| `engine_id` text, default `'default'` | The pool's engine |
| `ip_pools_family_supported` | `family IN (4, 6)` (was `4`) |
| `ip_pools_prefix_range` | `(family = 4 AND masklen BETWEEN 16 AND 29) OR (family = 6 AND masklen BETWEEN 64 AND 120)` |
| `ip_pools_node_engine_family_uq` | UNIQUE `(node_id, engine_id, family)`; replaces `ip_pools_node_family_uq` |

Pools of one node must not overlap, also across engines. The database does
not enforce this; `ipam.Set` checks it under the node's row lock. The
`fd00::/8` rule for IPv6 pools is checked by the application too.

### `vpn_peers` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `engine_id` | text | no | `'default'` | The engine the peer lives on |
| `pool_v6_id` | uuid | yes | | FK → `ip_pools(id)` **ON DELETE SET NULL (`pool_v6_id`)**: deleting an IPv6 pool clears only this column of finished peers |
| `address_v6` | inet | yes | | IPv6 `/128` (`vpn_peers_address_v6_host`); null on an IPv4-only peer |

Constraints:

| Name | Rule |
|---|---|
| `vpn_peers_address_v6_host` | `address_v6 IS NULL OR (family = 6 AND masklen = 128)` |
| `vpn_peers_v6_pool_needs_address` | `pool_v6_id IS NULL OR address_v6 IS NOT NULL` |
| `vpn_peers_live_v6_has_pool` | A peer in `provisioning`, `active` or `revoking` with an `address_v6` has a `pool_v6_id`. A finished peer may keep its address as history after its pool was deleted. This also makes the database refuse to delete the IPv6 pool of a live peer. |

Indexes:

| Name | Definition | Serves |
|---|---|---|
| `vpn_peers_live_address_v6_uq` | UNIQUE `(pool_v6_id, address_v6)` WHERE `address_v6 IS NOT NULL` and live | no duplicate IPv6 addresses |
| `vpn_peers_pool_v6_released_idx` | `(pool_v6_id, address_v6)` WHERE `address_v6 IS NOT NULL` and `revoked` or `failed` | IPv6 quarantine |
| `vpn_peers_node_released_idx` | `(node_id, address)` WHERE `revoked` or `failed` | IPAM quarantine per node and address, across pools |
| `vpn_peers_node_v6_released_idx` | `(node_id, address_v6)` WHERE `address_v6 IS NOT NULL` and `revoked` or `failed` | IPv6 quarantine per node and address |
| `vpn_peers_engine_live_idx` | `(node_id, engine_id)` over live statuses | per-engine capacity counts |

### `vpn_nodes` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `tiers` | text[] | no | `'{standard}'` | The plan tiers the node serves |

`vpn_nodes_tiers_valid`: 1…16 elements, no NULL element, each matching the
plans' tier format `^[a-z][a-z0-9_-]{0,31}$`. The application also
lower-cases, de-duplicates and sorts the list.

**Down** refuses (raises an exception) while a non-default engine, an IPv6
or non-default pool, or a peer with a non-default engine or an IPv6
address exists; remove them first. Otherwise it drops the tiers, the new
peer columns and indexes, restores `ip_pools_node_family_uq` and the
IPv4-only CHECKs, and restores the `(node_id)` primary key of
`vpn_node_engines`.

## 00025_offsite_backups

File: `migrations/00025_offsite_backups.sql`. Design:
[backup-restore.md](../operations/backup-restore.md#off-host-copies).

Two more `backup_runs` kinds, written by `scripts/offsite-copy.sh` as the
owner:
- `offsite`: one row per daily run that copied the base backups and dumps
  (label `offsite-<UTC>`);
- `offsite_wal`: the WAL copy, one row per UTC hour (label
  `offsite-wal-<YYYYMMDDTHH>`). Every run in that hour moves its
  `finished_at` forward and adds its bytes (`ON CONFLICT (label)`), so the
  table grows by at most 24 rows a day.

`backup_runs_kind_valid` and `backup_runs_lsn_matches_kind` are replaced:
`start_lsn` is null exactly for `logical`, `offsite` and `offsite_wal`.

Down: deletes the `offsite` and `offsite_wal` rows and restores both
constraints.

## 00026_signin_notices

File: `migrations/00026_signin_notices.sql`. Design:
[auth.md](../modules/auth.md#security-notices).

`notifications_template_valid` also allows `new_sign_in` and
`refresh_token_reused`. Down deletes those notifications and restores the
constraint.

## 00027_pricing

File: `migrations/00027_pricing.sql`. Design: [pricing.md](../modules/pricing.md).

### `plan_reseller_prices`

The default price every reseller with a wallet in `currency` pays for the plan.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `plan_id` | uuid | no | | PK (with `currency`); FK `plans` **CASCADE** |
| `currency` | text | no | | `^[A-Z]{3}$` |
| `wholesale_minor` | bigint | no | | 0 … 10^12 |
| `retail_minor` | bigint | yes | | Suggested retail; at least `wholesale_minor` |

### `customer_plan_prices`

A customer's own price for a plan, used by every invoice issued to them.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `user_id` | uuid | no | | PK (with `plan_id`, `currency`); FK `users` **CASCADE** |
| `plan_id` | uuid | no | | FK `plans` **CASCADE**; index `customer_plan_prices_plan_idx` |
| `currency` | text | no | | `^[A-Z]{3}$` |
| `amount_minor` | bigint | no | | 0 … 10^12 |
| `updated_at` | timestamptz | no | `now()` | |
| `updated_by` | uuid | yes | | FK `users` **SET NULL**; index `customer_plan_prices_updated_by_idx` |

`reseller_plans` (00016) is unchanged; since 00027 a row is the reseller's
own price, overriding `plan_reseller_prices`.

Down: drops both tables.

## 00029_scratch_cards

File: `migrations/00029_scratch_cards.sql`. Design:
[ADR-0031](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md).

- `users.kind`: `email` (default) or `card`. A card account has a
  placeholder address `card-<id>@card.invalid` and no password
  (`users_card_email_placeholder`, `users_card_no_password`).
- `vouchers.rebind_allowed_at` (a reset waiting for the new device; only on
  redeemed cards) and `reset_count`.
- `card_reset` is a revocation reason of `devices` and `user_sessions`.
- `email_login_codes`: one-time sign-in codes (`email`, `code_hash` 32
  bytes, `attempts` 0-100, `expires_at`, `consumed_at`). At most one live
  code per address (`email_login_codes_live_uq`).

## 00030_card_manager

File: `migrations/00030_card_manager.sql`. Design:
[ADR-0032](../architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md),
[cards](../modules/cards.md).

### `card_batches` (was `voucher_batches`)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | UUIDv7 from the API |
| `name` | text | no | | 1-100 characters, trimmed |
| `plan_id` | uuid | no | | FK `plans`, RESTRICT |
| `reseller_id` | uuid | yes | | FK `resellers`, RESTRICT; NULL for a staff batch |
| `count` | integer | no | | 1-10 000 |
| `expires_at` | timestamptz | yes | | NULL for card batches (no expiry); legacy batches keep their date |
| `created_by` | uuid | yes | | FK `users`, SET NULL |
| `created_at` | timestamptz | no | `now()` | |
| `suspended_at`, `suspended_by`, `suspend_reason` | | yes | | set together; unused cards cannot be used |
| `removed_at`, `removed_by`, `remove_reason` | | yes | | soft removal, set together |

Indexes: `card_batches_live_idx` (`id DESC` where not removed), and the
renamed list, reseller, plan and creator indexes.

### `cards` (was `vouchers`)

As `vouchers`, renamed: `code_hash` is `HMAC-SHA-256(card key, number)`
(unique, `cards_code_hash_uq`), `code_hint` the last four digits (indexed,
`cards_hint_idx`), `status` `available`, `redeemed` or `revoked` (legacy).
New cards get UUIDv7 IDs (creation order).

### Other changes

- `reseller_transactions.voucher_batch_id` is renamed `card_batch_id`; the
  kind `card_batch` is added (`voucher_batch` rows remain); quantities up
  to 10 000.
- `subscriptions.source`: `voucher` becomes `card`.
- `notifications.template`: `voucher_redeemed` becomes `card_redeemed`.
- Permissions `vouchers:read` and `vouchers:write` become `cards:read` and
  `cards:write` on every role that had them.
- Rolling back refuses once a `card_batch` wallet purchase exists.


## 00031_card_serials

File: `migrations/00031_card_serials.sql`. Design:
[ADR-0032](../architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md)
(amendment), [cards.md](../modules/cards.md).

### `cards` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `serial` | integer | no | | The card's place in its batch, 1…10 000, printed on the card (`#00042`). Unique per batch (`cards_batch_serial_uq`). Existing cards were numbered in creation order. |
| `code_sealed` | bytea | yes | | The number sealed with AES-256-GCM (12-byte nonce, ciphertext, 16-byte tag: 40 bytes) under a key derived from the card key; the card's ID is the additional data. Null for cards made before 00031, which cannot be exported again. |

## 00032_card_batch_approval

File: `migrations/00032_card_batch_approval.sql`. Design:
[ADR-0032](../architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md)
(amendment), [cards.md](../modules/cards.md).

### `card_batches` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `approved_at` | timestamptz | yes | | NULL while a staff batch waits for a second administrator; its cards cannot be used. Set when made for a reseller's batch. Batches made before 00032 got their `created_at`. |
| `approved_by` | uuid | yes | | The approving administrator (no foreign key, like the audit trail's actors); NULL for a reseller's batch and for batches made before 00032. |

| Constraint | Rule |
|---|---|
| `card_batches_approval_consistency` | `approved_by` only with `approved_at` |
| `card_batches_reseller_approved` | a reseller's batch is approved |
| `card_batches_not_self_approved` | `approved_by IS DISTINCT FROM created_by` |

Index: `card_batches_pending_idx` (`id` where pending and not removed). The
`cards:write` description now names approval. Rolling back removes batches
still pending (`removed_at`, reason "pending approval when migration 00032
was rolled back"), so none becomes usable without approval.

## 00033_node_decommission

File: `migrations/00033_node_decommission.sql`. Design:
[nodes.md](../modules/nodes.md#decommissioning).

### `vpn_nodes` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `decommissioned_at` | timestamptz | yes | | Set when the node was retired for good with `POST /admin/nodes/{id}/decommission`; never cleared. The row is kept: peers, sessions, the usage ledger and the audit log refer to it (all `ON DELETE RESTRICT`). |
| `decommissioned_by` | uuid | yes | | FK → `users(id)` **ON DELETE SET NULL** (`vpn_nodes_decommissioned_by_fkey`): the administrator |
| `decommission_reason` | text | yes | | 1–500 characters, required with `decommissioned_at` |

| Constraint | Rule |
|---|---|
| `vpn_nodes_decommission_consistency` | `decommissioned_at` and `decommission_reason` are set together; `decommissioned_by` only with them |
| `vpn_nodes_decommission_reason_length` | 1–500 characters |
| `vpn_nodes_decommissioned_disabled` | a decommissioned node is `disabled` without `auto_enable`, so nothing (an older binary included) can enable it again |

Index: `vpn_nodes_decommissioned_by_idx` (`decommissioned_by` where set).

### `vpn_peers` (changed)

`vpn_peers_revoke_reason_valid` also accepts `node_decommissioned`: a peer
that was `provisioning` or `active` when its node was decommissioned (the
Core marks it `revoked` itself; a peer already `revoking` keeps its
reason).

### `vpn_node_certificates` (changed)

`vpn_node_certificates_revoked_reason_valid` also accepts `decommissioned`:
the certificates revoked when the node was decommissioned (`revoked_by` is
the administrator).

No new table: the columns inherit `routevpn_app`'s row privileges on
`vpn_nodes` (00020).

**Down** refuses (raises an exception) while a decommissioned node, a peer
revoked as `node_decommissioned` or a certificate revoked as
`decommissioned` exists; the earlier schema could not keep such a node out
of service. Otherwise it restores the earlier CHECKs and drops the columns,
constraints and index.

---

## 00034_device_private_keys

File: `migrations/00034_device_private_keys.sql`. Design:
[devices.md](../modules/devices.md#core-held-keys),
[ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md).

### `device_keys` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `private_key_sealed` | bytea | yes | | The private key of a Core-generated key: nonce (12) ‖ AES-256-GCM ciphertext (32) ‖ tag (16), under HKDF-SHA-256(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn device private keys v1`), the row's `id` as additional data. NULL for a device-held key, and once the key is revoked. Never stored in clear or logged. |

| Constraint | Rule |
|---|---|
| `device_keys_private_key_sealed_length` | NULL or exactly 60 bytes (`NOT VALID`: existing rows have none) |
| `device_keys_revoked_private_key_wiped` | a revoked key has no sealed private key (`NOT VALID`, as above) |

Trigger: `device_keys_wipe_revoked_private_key` (`BEFORE INSERT OR UPDATE
… FOR EACH ROW EXECUTE FUNCTION device_keys_wipe_revoked_private_key()`)
clears `private_key_sealed` whenever `revoked_at` is set, so every path
that revokes a key wipes it, an older binary during a rolling deploy
included.

No new table: the column inherits `routevpn_app`'s row privileges on
`device_keys` (00020).

**Down** refuses (raises an exception) while any stored private key exists:
dropping the column would destroy keys whose configurations customers can
still show. Otherwise it drops the trigger, its function, the constraints
and the column.

## 00035_engine_settings

File: `migrations/00035_engine_settings.sql`. Design:
[engine-settings.md](../modules/engine-settings.md),
[ADR-0035](../architecture/architecture-decisions/0035-core-managed-engine-settings.md).

### `vpn_engine_settings`

The AmneziaWG client parameters the Core pushes to every managed engine.
Only the set `default` is used. No row exists until an administrator saves
the first set; until then nothing is pushed.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `name` | text | no | | PK; the set's name (`default`) |
| `params` | jsonb | no | | Configuration-file key → canonical value, validated by `nodes.ValidateEngineParams` (full `Jc`…`H4` set; `I1`–`I5` and the 3.1 fields optional). `HeaderProtectionKey` is in clear: it is in every customer configuration. |
| `generation` | bigint | no | | Grows by one with every change; Agents confirm the generation they applied |
| `updated_at` | timestamptz | no | `now()` | |
| `updated_by` | uuid | yes | | FK `users` `ON DELETE SET NULL` |

| Constraint | Rule |
|---|---|
| `vpn_engine_settings_name_valid` | `^[a-z0-9][a-z0-9_-]{0,31}$` |
| `vpn_engine_settings_params_object` | `params` is a JSON object |
| `vpn_engine_settings_generation_positive` | `generation >= 1` |

### `vpn_managed_engines`

One row per node and engine whose server key and settings the Core
manages. A row without a key is being adopted. Rows outlive the engine's
report, so a reinstalled node gets its key back; they go with the node
(`ON DELETE CASCADE`).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK; additional data of the sealed key |
| `node_id` | uuid | no | | FK `vpn_nodes` `ON DELETE CASCADE` |
| `engine_id` | text | no | | |
| `private_key_sealed` | bytea | yes | | The server's X25519 private key: nonce (12) ‖ AES-256-GCM ciphertext (32) ‖ tag (16), under HKDF-SHA-256(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn engine private keys v1`). Never stored in clear or logged; re-sealed by `admin rotate-totp-key`. |
| `public_key` | bytea | yes | | Its public key (32 bytes) |
| `key_source` | text | yes | | `adopted` (exported from the engine) or `generated` (by the Core) |
| `applied_generation` | bigint | no | `0` | The settings generation the Agent last confirmed |
| `applied_at` | timestamptz | yes | | |
| `sync_attempts` | integer | no | `0` | Attempts since the last success; reset when in sync |
| `last_attempt_at` | timestamptz | yes | | Drives the per-engine backoff of the scan |
| `last_error` | text | yes | | At most 500 characters; never holds key material |
| `created_at`, `updated_at` | timestamptz | no | `now()` | |

| Constraint | Rule |
|---|---|
| `vpn_managed_engines_node_engine_uq` | UNIQUE (`node_id`, `engine_id`) |
| `vpn_managed_engines_engine_id_valid` | `^[a-z0-9][a-z0-9_-]{0,31}$` |
| `vpn_managed_engines_key_complete` | sealed key, public key and source are all NULL or all set |
| `vpn_managed_engines_sealed_length` | NULL or exactly 60 bytes |
| `vpn_managed_engines_public_key_length` | NULL or exactly 32 bytes |
| `vpn_managed_engines_key_source_valid` | NULL, `adopted` or `generated` |
| `vpn_managed_engines_applied_generation_valid` | `>= 0` |
| `vpn_managed_engines_sync_attempts_valid` | `>= 0` |
| `vpn_managed_engines_last_error_length` | NULL or at most 500 characters |

### `vpn_node_status` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `sealing_public_key` | bytea | yes | | The Agent's X25519 sealing key from its last heartbeat; the Core encrypts server keys to it (HPKE). NULL if not reported. |

Constraint `vpn_node_status_sealing_key_length`: NULL or exactly 32 bytes
(`NOT VALID`: existing rows have none).

### `notifications` (changed)

`notifications_template_valid` now also allows `vpn_configuration_changed`
(`NOT VALID`, as above): customers are told when the settings change.

### `agent_commands` (changed)

`agent_commands_kind_valid` now also allows `ensure_engine` and
`export_engine_key` (`NOT VALID`: existing rows use the older kinds). Their
payloads and results carry server keys only HPKE-sealed.

Both new tables get `routevpn_app`'s default row privileges (00020); neither
is append-only.

**Down** refuses (raises an exception) while any sealed server key exists:
dropping the table would destroy keys a reinstalled node needs. Otherwise it
drops the tables and the column, deletes commands of the new kinds (they
live for a day) and `vpn_configuration_changed` notifications, and
restores the original CHECKs.

## 00036_account_email_codes

File: `migrations/00036_account_email_codes.sql`. Design:
[ADR-0031, amendment of 2026-12-12](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md#amendment-2026-12-12-what-the-mobile-app-needs),
[auth](../modules/auth.md#e-mail-codes).

### `account_email_codes`

Six-digit codes for the mobile app, sent with the verification and reset
links. Written by the worker when it sends the e-mail; consumed by the API.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | |
| `user_id` | uuid | no | | FK `users` **CASCADE** |
| `purpose` | text | no | | `verify_email` or `reset_password` |
| `code_hash` | bytea | no | | `SHA-256(user_id, purpose, code)`, 32 bytes; never the code |
| `attempts` | integer | no | `0` | wrong attempts; the 5th uses the code up |
| `expires_at` | timestamptz | no | | 10 minutes after `created_at` |
| `consumed_at` | timestamptz | yes | | used, replaced by a newer code, expired on use, or out of attempts |
| `created_at` | timestamptz | no | `now()` | |

| Constraint or index | Rule |
|---|---|
| `account_email_codes_purpose_valid` | `verify_email`, `reset_password` |
| `account_email_codes_hash_length` | exactly 32 bytes |
| `account_email_codes_attempts_range` | 0–100 |
| `account_email_codes_expiry_valid` | `expires_at > created_at` |
| `account_email_codes_live_uq` | UNIQUE (`user_id`, `purpose`) WHERE `consumed_at IS NULL`: one usable code |
| `account_email_codes_expires_idx` | (`expires_at`), for the hourly `auth_cleanup` (rows a day past expiry) |

`routevpn_app` gets the default row privileges (00020); the table is not
append-only.

### Revocation reasons (changed)

`devices_revoked_reason_valid` and `user_sessions_revoked_reason_valid`
also allow `card_signin`: a card account signed in on another device with
its card, which revoked its previous device and sessions. Since the
amendment of 2026-12-18 to ADR-0031 a card sign-in keeps them, so nothing
writes this reason any more; it stays for older rows.

**Down** rewrites `card_signin` to `card_reset`, restores the previous
CHECKs and drops the table (live codes are lost; users ask for new ones).

## 00037_app_info

File: `migrations/00037_app_info.sql`. Design:
[app-info.md](../modules/app-info.md),
[ADR-0038](../architecture/architecture-decisions/0038-app-info-for-mobile-apps.md).

### `app_info`

The links and texts the mobile apps show, served by
`GET /api/v1/app/config` and changed by `PUT /api/v1/admin/app-info`. One
row, `default`, seeded by the migration with generation 1 and the company
`Route Technologies`; every other value starts NULL (not set: the app
hides the entry). The application (`internal/appinfo`) validates every
value; the CHECKs are a second guard.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `name` | text | no | | PK; only `default` is used |
| `renew_url` | text | yes | | where a customer renews or buys a plan |
| `support_url` | text | yes | | how to reach support |
| `faq_url` | text | yes | | frequently asked questions |
| `privacy_url` | text | yes | | the privacy policy |
| `terms_url` | text | yes | | the terms of service |
| `website_url` | text | yes | | the website |
| `tagline_en` | text | yes | | one-line tagline in English |
| `tagline_bn` | text | yes | | one-line tagline in Bengali (may contain U+200C/U+200D) |
| `company` | text | yes | | the company behind the service |
| `generation` | bigint | no | `1` | grows by one with every saved change |
| `updated_at` | timestamptz | yes | | last save by an administrator; NULL until then |
| `updated_by` | uuid | yes | | FK `users` `ON DELETE SET NULL`; NULL until the first save |

| Constraint | Rule |
|---|---|
| `app_info_name_valid` | `^[a-z0-9][a-z0-9_-]{0,31}$` |
| `app_info_generation_positive` | `generation >= 1` |
| `app_info_saved_has_time` | `generation = 1 OR updated_at IS NOT NULL` |
| `app_info_renew_url_valid`, `app_info_support_url_valid`, `app_info_faq_url_valid`, `app_info_privacy_url_valid`, `app_info_terms_url_valid`, `app_info_website_url_valid` | NULL, or `^https://[!-~]+$` (https, printable ASCII, no spaces) and at most 2048 bytes |
| `app_info_tagline_en_valid`, `app_info_tagline_bn_valid` | NULL, or 1–160 characters without C0/C1 control characters, U+2028 or U+2029 |
| `app_info_company_valid` | NULL, or 1–100 characters, same characters |

`routevpn_app` gets SELECT and UPDATE only: the migration revokes the
INSERT and DELETE the default privileges (00020) grant, so the application
can neither remove the seeded row nor add others (`TestAppRolePrivileges`,
category `updateOnly`).

### Permissions (changed)

`app:read` (view the links and texts) and `app:write` (change them), granted
to `superadmin` and `admin`; `support` gets neither.

**Down** deletes the two permissions and their grants and drops the table
(the links and texts administrators entered are lost; they are public
values, so nothing secret is destroyed).

## 00038_node_heartbeat_round_trip

File: `migrations/00038_node_heartbeat_round_trip.sql`. Protocol:
`HeartbeatRequest.previous_round_trip`
([agent-protocol.md](../grpc/agent-protocol.md)).

### `vpn_node_heartbeats` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `round_trip_ms` | integer | yes | | how long the Agent's previous Heartbeat call took, in milliseconds (the node's latency to the Core); NULL when the Agent did not report one |

| Constraint | Rule |
|---|---|
| `vpn_node_heartbeats_round_trip_valid` | `round_trip_ms IS NULL OR round_trip_ms BETWEEN 0 AND 60000`; added `NOT VALID` (existing rows are all NULL), so the table is not scanned under a lock |

The application (`internal/nodes`) validates the value first. No new
grant. **Down** drops the constraint and the column (the stored
latencies are lost).

## 00039_probe_peers

File: `migrations/00039_probe_peers.sql`. Decision:
[ADR-0039](../architecture/architecture-decisions/0039-permanent-probe-peer.md);
behaviour: [nodes.md](../modules/nodes.md#the-probe-peer-adr-0039).

### `vpn_probe_peers`

The connection probe's own peer on each node, which stays there. One row
per node and engine (only `default` is probed); rows go with the node
(`ON DELETE CASCADE`). A row whose addresses no longer match the pools'
probe addresses is left out of the node's desired peers (so the Agent
removes it) and replaced by the next probe. Not a `vpn_peers` row: it
holds no capacity and opens no session.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | | PK; the `peer_id` the Agent knows the peer by; additional data of the sealed key |
| `node_id` | uuid | no | | FK `vpn_nodes` `ON DELETE CASCADE` |
| `engine_id` | text | no | | |
| `public_key` | bytea | no | | The peer's X25519 public key (32 bytes) |
| `private_key_sealed` | bytea | no | | Its private key: nonce (12) ‖ AES-256-GCM ciphertext (32) ‖ tag (16), under HKDF-SHA-256(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn probe peer private keys v1`). Only the worker opens it; never stored in clear or logged; re-sealed by `admin rotate-totp-key`. |
| `address` | inet | no | | The IPv4 pool's probe address (`/32`) when the row was made |
| `address_v6` | inet | yes | | The IPv6 pool's probe address (`/128`), NULL without an IPv6 pool |
| `created_at` | timestamptz | no | `now()` | |
| `installed_at` | timestamptz | yes | | When the Agent first confirmed the peer (probe or reconciliation); only nodes with an installed probe peer are probed routinely |

| Constraint | Rule |
|---|---|
| `vpn_probe_peers_node_engine_uq` | UNIQUE (`node_id`, `engine_id`) |
| `vpn_probe_peers_engine_id_valid` | `^[a-z0-9][a-z0-9_-]{0,31}$` |
| `vpn_probe_peers_public_key_length` | exactly 32 bytes |
| `vpn_probe_peers_sealed_length` | exactly 60 bytes |
| `vpn_probe_peers_address_v4` | IPv4 `/32` |
| `vpn_probe_peers_address_v6` | NULL or IPv6 `/128` |

`routevpn_app` gets its privileges from the default privileges of 00020
(the worker inserts, updates and deletes rows; the node gateway reads
the ids). **Down** drops the table: nothing is lost that a probe cannot
make again, at the cost of one session reset per node on 3x-ui.

## 00040_node_host_details

File: `migrations/00040_node_host_details.sql`. Protocol:
`NodeMetrics.host` and `HeartbeatRequest.host_info`
([agent-protocol.md](../grpc/agent-protocol.md#host-details)); behaviour:
[nodes.md](../modules/nodes.md#host-details-and-charts).

### `vpn_node_heartbeats` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `load_1m`, `load_5m`, `load_15m` | real | yes | | load averages |
| `swap_used_bytes`, `swap_total_bytes` | bigint | yes | | swap (total 0: no swap) |
| `disk_used_bytes`, `disk_total_bytes` | bigint | yes | | the root filesystem: used, and used plus what unprivileged users may still use |

All NULL when the heartbeat carried no `metrics.host` (an older Agent, or
one that could not read all of them).

| Constraint | Rule |
|---|---|
| `vpn_node_heartbeats_host_complete` | all seven NULL or all seven set |
| `vpn_node_heartbeats_load_valid` | `load_1m IS NULL` or all three loads 0–10000 |
| `vpn_node_heartbeats_swap_valid` | `swap_total_bytes IS NULL` or `0 <= swap_used_bytes <= swap_total_bytes` |
| `vpn_node_heartbeats_disk_valid` | `disk_total_bytes IS NULL` or `disk_total_bytes > 0` and `0 <= disk_used_bytes <= disk_total_bytes` |

All four are added `NOT VALID` (existing rows are all NULL), so the table
is not scanned under a lock.

### `vpn_node_status` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `os_name` | text | yes | | os-release `PRETTY_NAME` |
| `kernel_release` | text | yes | | |
| `architecture` | text | yes | | as `uname -m` names it |
| `cpu_model` | text | yes | | |
| `cpu_cores` | integer | yes | | |
| `panel_version` | text | yes | | 3x-ui |
| `xray_version` | text | yes | | |

Each heartbeat overwrites them, so a heartbeat without `host_info` clears
them.

| Constraint | Rule |
|---|---|
| `vpn_node_status_host_text_length` | each text ≤ 200 characters |
| `vpn_node_status_cpu_cores_valid` | `cpu_cores IS NULL OR cpu_cores BETWEEN 1 AND 4096` |

One row per node, so these are validated at once.

The application (`internal/nodes`) validates every value first. No new
grant. The previous release neither reads nor writes the columns.
**Down** drops the constraints and columns (the stored host details are
lost).

## 00041_auto_placement

File: `migrations/00041_auto_placement.sql`. Decision:
[ADR-0040](../architecture/architecture-decisions/0040-location-and-health-aware-auto.md);
behaviour: [nodes.md](../modules/nodes.md#position-and-load-adr-0040).

What location- and health-aware auto placement reads: each node's
position, and smoothed load figures that the scheduler's candidate query
reads from the status row without scanning `vpn_node_heartbeats`.

### `vpn_nodes` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `latitude` | double precision | yes | | The node's position in degrees (city accuracy), set by an administrator; NULL: the scheduler uses the centroid of `country_code` |
| `longitude` | double precision | yes | | Set together with `latitude` |

| Constraint | Rule |
|---|---|
| `vpn_nodes_position_pair` | `(latitude IS NULL) = (longitude IS NULL)` |
| `vpn_nodes_latitude_range` | `latitude IS NULL OR latitude BETWEEN -90 AND 90` (NaN is out of range) |
| `vpn_nodes_longitude_range` | `longitude IS NULL OR longitude BETWEEN -180 AND 180` |

### `vpn_node_status` (changed)

Written by every heartbeat, in the transaction that already updates the
row (`internal/nodes`, `nextLoad`); cleared by (re-)enrolment.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `cpu_ewma` | real | yes | | Exponentially weighted mean of `cpu_percent`, half-life 5 minutes: each heartbeat moves it towards the sample by `1 − 2^(−dt / 5 min)`, `dt` since `load_updated_at`; the first heartbeat, or one after a gap of more than 15 minutes, sets it to the sample. 0–100 |
| `memory_ratio` | real | yes | | `memory_used_bytes / memory_total_bytes` of the latest heartbeat, 0–1; NULL when the Agent reports no total |
| `uplink_ratio_ewma` | real | yes | | The same mean of `min(1, max(rx, tx) × 8 / (bandwidth_mbps × 10⁶))`, 0–1 |
| `load_updated_at` | timestamptz | yes | | The heartbeat that last updated the two means (never moves back) |
| `booted_at` | timestamptz | yes | | When the node last started: the heartbeat's receive time minus `uptime_seconds` (the slow start after a restart) |

| Constraint | Rule |
|---|---|
| `vpn_node_status_cpu_ewma_range` | `cpu_ewma IS NULL OR cpu_ewma BETWEEN 0 AND 100` |
| `vpn_node_status_memory_ratio_range` | `memory_ratio IS NULL OR memory_ratio BETWEEN 0 AND 1` |
| `vpn_node_status_uplink_ratio_range` | `uplink_ratio_ewma IS NULL OR uplink_ratio_ewma BETWEEN 0 AND 1` |
| `vpn_node_status_load_consistency` | `cpu_ewma`, `uplink_ratio_ewma` and `load_updated_at` are NULL together |

Every CHECK is added `NOT VALID`: existing rows are NULL in the new
columns and satisfy it, and neither table is scanned under a lock. The
previous release neither reads nor writes the columns (its heartbeats leave
the figures alone; they start again after a gap). No new grant.
**Down** drops the constraints and the columns (positions administrators
entered are lost; the load figures come back with the next heartbeats).

## 00042_card_full_control

File: `migrations/00042_card_full_control.sql`. Decision:
[ADR-0041](../architecture/architecture-decisions/0041-administrators-control-each-card.md);
behaviour: [cards.md](../modules/cards.md#suspending-one-card).

Administrators suspend one card, reveal one card's number, and a
superadmin's staff batches are approved when they are made.

### `cards` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `suspended_at` | timestamptz | yes | | When an administrator suspended this one card; NULL when it is not suspended. A suspended card can be neither activated, redeemed nor used to sign in, and cannot be reset. |
| `suspended_by` | uuid | yes | | The administrator who suspended it (no foreign key, like the audit trail's actors) |
| `suspend_reason` | text | yes | | 1–500 characters; set with `suspended_at` |
| `subscription_suspended` | boolean | no | `false` | Suspending the card also suspended its subscription; reactivating the card reactivates that subscription (if it is still suspended) |
| `revealed_at` | timestamptz | yes | | When an administrator last showed the full number (`cards:reveal`); NULL if never |
| `revealed_by` | uuid | yes | | Who last showed it (no foreign key) |
| `reveal_count` | integer | no | `0` | How many times the full number was shown; each reveal is also audited with its reason |

| Constraint | Rule |
|---|---|
| `cards_suspension_consistency` | `suspended_at` and `suspend_reason` are NULL together; `suspended_by` and `subscription_suspended` only on a suspended card |
| `cards_suspend_reason_length` | `suspend_reason` is 1–500 characters |
| `cards_reveal_consistency` | `reveal_count >= 0`; `revealed_at` is NULL exactly when `reveal_count = 0`; `revealed_by` only with `revealed_at` |

The three CHECKs are added `NOT VALID`: every existing row is NULL or
default in the new columns and satisfies them, and `cards` is not scanned
under a lock. New and changed rows are checked. No index: suspended cards
are found through the card's derived state, as other states are.

### `card_batches` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `self_approved` | boolean | no | `false` | A holder of `cards:approve_own` approved the staff batch they made, when it was made (or approved their own pending batch) |

| Constraint | Rule |
|---|---|
| `card_batches_not_self_approved` (changed) | `approved_by IS NULL OR approved_by IS DISTINCT FROM created_by OR self_approved` |
| `card_batches_self_approval_consistency` | `NOT self_approved OR (approved_at IS NOT NULL AND reseller_id IS NULL)`: only an approved staff batch |

### Permissions (changed)

| Permission | Roles | Meaning |
|---|---|---|
| `cards:reveal` | superadmin, admin | Show the full number of any card, one at a time with a reason |
| `cards:approve_own` | superadmin | Make staff card batches that are approved when they are made |

The previous release reads none of the new columns and never sets them, so
it runs against this schema unchanged (a card suspended by this release
would be usable by it). No new grant: `routevpn_app` already updates
`cards` and `card_batches`.

**Down** is refused while a card is suspended (reactivate it first). It
removes the two permissions and their grants, sets `approved_by` to NULL on
self-approved batches (the old constraint cannot name the creator; the
audit log keeps it: `admin.card_batch_created` with `self_approved`),
restores the old constraint and drops the columns (reveal counts are lost).

## 00043_backup_management

File: `migrations/00043_backup_management.sql`. Decision:
[ADR-0042](../architecture/architecture-decisions/0042-backups-from-the-dashboard.md);
operation: [backup-restore.md](../operations/backup-restore.md#the-dashboard).

Administrators manage backups, off-host destinations and restores from the
dashboard. The API only queues work; the backup runner on the database host
(`scripts/backup-runner.sh`, connected as the owner) does it.

### `backup_destinations`

S3-compatible off-host destinations (Cloudflare R2, our Garage, any S3).
At most 8 (enforced by the service).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `name` | text | no | | 1–40 characters: letters, digits, space, `.`, `_`, `-`; unique ignoring case (`backup_destinations_name_uq`) |
| `provider` | text | no | | `cloudflare_r2`, `garage` or `s3` |
| `endpoint` | text | no | | `http(s)://host[:port]`, no path |
| `bucket` | text | no | | An S3 bucket name |
| `prefix` | text | no | `'routevpn'` | Path inside the bucket; no `.` or `..` segment, at most 200 characters |
| `region` | text | no | | `[a-z0-9-]{1,32}` (`auto` for R2, `garage` for Garage) |
| `access_key_id` | text | no | | Shown in the dashboard |
| `secret_sealed` | bytea | no | | The secret access key, AES-256-GCM under the HKDF label `routevpn backup secrets v1` of `AUTH_TOTP_ENCRYPTION_KEY`, the row ID as additional data. Never returned by the API |
| `enabled` | boolean | no | `true` | A disabled destination receives no copies |
| `version` | integer | no | `1` | Incremented by every change |
| `created_by`, `updated_by` | uuid | yes | | No foreign key, like the audit trail's actors |
| `created_at`, `updated_at` | timestamptz | no | `now()` | |

Constraints: `backup_destinations_name_format`, `_provider_valid`,
`_endpoint_format`, `_bucket_format`, `_prefix_format`, `_region_format`,
`_access_key_format`, `_secret_length` (29–300 bytes),
`_version_positive`.

### `backup_operations`

The runner's queue.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `kind` | text | no | | `backup_logical`, `backup_full`, `backup_incremental`, `offsite_copy`, `destination_test`, `destination_list`, `restore_logical`, `restore_pitr`, `verify_logical` (00046) |
| `params` | jsonb | no | `'{}'` | An object of at most 2000 characters; validated by the API and again by the runner |
| `status` | text | no | `'queued'` | `queued`, `running`, `succeeded`, `failed`, `cancelled` |
| `step` | text | yes | | What the runner is doing (1–200) |
| `log_tail` | text | yes | | The last lines of the scripts' output (≤ 20000); secrets never reach it |
| `result` | jsonb | yes | | Kind-specific result (a listing, a file name); ≤ 200000 |
| `error` | text | yes | | Why it failed (1–2000) |
| `reason` | text | yes | | Required for a restore (1–500) |
| `secret_sealed` | bytea | yes | | A restore's or a test restore's age identity, sealed like the destination secrets; wiped when the runner takes it, and never kept past `running` |
| `requested_by` | uuid | yes | | No foreign key |
| `created_at`, `updated_at` | timestamptz | no | `now()` | |
| `started_at`, `finished_at` | timestamptz | yes | | Set by the runner |

Indexes: `backup_operations_created_idx` (listing),
`backup_operations_queued_idx` (partial, the runner's claim),
`backup_operations_one_running` (unique: one running operation) and
`backup_operations_one_restore` (unique: one restore queued or running) and
`backup_operations_one_verify` (00046, unique: one test restore queued or
running).
Constraints: `backup_operations_kind_valid`, `_status_valid`,
`_params_object`, `_result_size`, `_step_length`, `_log_length`,
`_error_length`, `_reason_length`, `_restore_reason`, `_secret_length`,
`_secret_while_active`, `_times` (`started_at` once running;
`finished_at` exactly when finished).

### `backup_runner_state`

One row (`id = true`), written only by the runner as the owner.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `heartbeat_at` | timestamptz | no | | Every 15 s; older than 2 minutes means offline |
| `hostname` | text | no | | 1–253 |
| `runner_version` | text | no | | The release the runner runs from |
| `age_recipient` | text | yes | | `BACKUP_AGE_RECIPIENT` of the host, shown read-only: an X25519 (`age1` and 58 characters) or post-quantum (`age1pq1…`, age 1.4 and later) public key (`backup_runner_state_recipient_format`) |
| `inventory` | jsonb | no | `'{}'` | Dumps and base backups on the host, WAL archiving, free space (≤ 500000) |
| `settings_version` | integer | yes | | The `backup_settings.version` the runner last applied |
| `settings_error` | text | yes | | Why it could not apply them (≤ 2000) |
| `started_at` | timestamptz | no | `now()` | |

### `backup_settings`

One row (`id = true`), inserted with the schedule of `deployments/systemd`.

| Column | Type | Default | Notes |
|---|---|---|---|
| `logical_keep_days` | smallint | 14 | 1–365 |
| `pitr_keep_full` | smallint | 2 | Full chains kept, 1–52 |
| `full_weekday` | smallint | 0 | 0 = Sunday; incrementals run on the other days |
| `pitr_time`, `prune_time`, `logical_time`, `offsite_time` | time | 02:30, 03:15, 03:45, 04:15 | Whole minutes, host time |
| `offsite_wal_minutes` | smallint | 5 | 1–60 |
| `version` | integer | 1 | Incremented by every change |
| `updated_by`, `updated_at` | uuid, timestamptz | | |

### `backup_runs` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `destination_id` | uuid | yes | | The dashboard destination of an `offsite` or `offsite_wal` copy; NULL for `offsite.env` copies and local backups. `ON DELETE SET NULL` |

Constraints `backup_runs_destination_fk` and
`backup_runs_destination_kind` are added `NOT VALID` and validated at once
(the table is small and every row is NULL). Index
`backup_runs_destination_idx` (partial).

### `notifications` (changed)

`notifications_template_valid` gains `database_restore` (added
`NOT VALID`): every active superadmin and the requester are e-mailed when a
restore is requested and when it ends.

### Permissions (changed)

| Permission | Roles | Meaning |
|---|---|---|
| `backups:read` | superadmin, admin | See backups, destinations, the runner and operations |
| `backups:manage` | superadmin, admin | Start backups and copies, manage destinations and the schedule |
| `backups:restore` | superadmin, admin | Restore the database (password and authenticator code) |

### Grants

`routevpn_app` may not write `backup_runner_state`, may not insert or
delete `backup_settings`, and may not delete `backup_operations` (all
revoked from its default privileges). The runner writes as the owner.

The previous release reads none of this and runs against it unchanged.
**Down** deletes the `database_restore` notifications, restores the old
template constraint, removes the permissions, the column and the four
tables (destinations, settings and the operation history are lost).

## 00044_passkeys

File: `migrations/00044_passkeys.sql`. Decision:
[ADR-0043](../architecture/architecture-decisions/0043-passkeys.md).

Passkeys (WebAuthn): every kind of account, e-mail or card, can sign in with
a discoverable, user-verifying credential, without an e-mail address,
password or authenticator code. Only public keys are stored.

### `user_passkeys`

At most 10 per account (enforced by the service, `409 conflict`).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `user_id` | uuid | no | | FK `users` (`user_passkeys_user_fk`, `ON DELETE CASCADE`) |
| `credential_id` | bytea | no | | The authenticator's credential ID, 16–1023 bytes; unique across all accounts (`user_passkeys_credential_id_uq`). The user handle is `users.id` |
| `public_key` | bytea | no | | The credential public key as a COSE_Key (CBOR), 32–2048 bytes |
| `sign_count` | bigint | no | `0` | The last signature counter, 0…2³²−1. A sign-in whose counter does not move past a non-zero stored value is refused and audited (`auth.passkey_clone_suspected`) |
| `aaguid` | bytea | yes | | The authenticator model, 16 bytes (zeros with attestation `none`) |
| `transports` | text[] | no | `'{}'` | At most 8 of `usb`, `nfc`, `ble`, `smart-card`, `hybrid`, `internal`, `cable` |
| `backup_eligible` | boolean | no | `false` | Flag BE at registration |
| `backup_state` | boolean | no | `false` | Flag BS at the last use; only when `backup_eligible`. The API shows it as `synced` |
| `attestation_format` | text | yes | | `[a-z0-9-]{1,32}`, normally `none` (attestation is not requested) |
| `name` | text | no | | 1–64 characters without control characters, chosen by the owner |
| `created_at` | timestamptz | no | `now()` | |
| `last_used_at` | timestamptz | yes | | The last sign-in with the passkey; not before `created_at` |

Index `user_passkeys_user_idx` (`user_id, created_at`: the owner's list).
Constraints: `user_passkeys_credential_id_length`, `_public_key_length`,
`_sign_count_range`, `_aaguid_length`, `_transports_valid`,
`_backup_consistency`, `_attestation_format_valid`, `_name_length`,
`_last_used_after_creation`.

Passkeys are hard-deleted: by their owner, and all of an account's (audited
`auth.passkeys_removed` with the reason) on a password reset, a claim of
the address by code, a card reset and the deletion of the account (an
anonymised account keeps its row in `users`, so the cascade alone would not
remove them).

### `user_sessions` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `passkey_id` | uuid | yes | | The passkey the session was started with: the session counts as two-factor authentication for the staff and reseller endpoints. FK `user_sessions_passkey_fk` → `user_passkeys` `ON DELETE SET NULL`: removing the passkey keeps the session but it stops counting |

The foreign key is added `NOT VALID` and validated at once (every row is
NULL; the table holds roughly the live sessions). Index
`user_sessions_passkey_idx` (partial, `passkey_id IS NOT NULL`) serves the
`SET NULL` when a passkey is deleted.

### `notifications` (changed)

`notifications_template_valid` gains `passkey_added` and `passkey_removed`
(added `NOT VALID`): an e-mail account is told when a passkey is added or
removed. Card accounts have no mailbox.

### Grants

`routevpn_app` gets `SELECT`, `INSERT`, `UPDATE` and `DELETE` on
`user_passkeys` through the default privileges (00020); nothing else
changes.

The previous release reads none of this and runs against it unchanged (its
sessions have `passkey_id` NULL). **Down** deletes the notices of the two
templates, restores the old template constraint and removes the column, its
index and foreign key, and the table: every passkey is lost and passkey
sessions become ordinary sessions.

## 00045_system

File: `migrations/00045_system.sql`. Decision:
[ADR-0044](../architecture/architecture-decisions/0044-system-page.md).

The admin System page: the server the Core runs on, every Core process, the
database, Valkey and the versions, without Prometheus. Each process reports
itself; the worker samples the server once a minute. Nothing here is a
secret (no configuration, addresses or credentials).

### `core_processes`

One row per API, worker and node gateway process, upserted by the process
every 30 seconds (`sysinfo.Heartbeat`). The worker's `system_sample` task
deletes rows not seen for 7 days; the page shows those seen in the last 24
hours and marks a row stale after 3 minutes (database clock).

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `component` | text | no | | `api`, `worker` or `nodegw`; PK with `instance` (`core_processes_pkey`) |
| `instance` | text | no | | The host name (the container's), 1–255 characters. A restarted container keeps its row and resets `started_at` |
| `version` | text | no | | The build's version (`v0.2.7`, `dev`), 1–100 |
| `commit` | text | no | | The full commit hash; empty when unknown; at most 64 |
| `build_time` | timestamptz | yes | | The commit time of the build; NULL when unknown |
| `go_version` | text | no | | 1–64 |
| `started_at` | timestamptz | no | | Database time of the process's first report |
| `last_seen_at` | timestamptz | no | | Database time of the latest report |
| `memory_rss_bytes` | bigint | yes | | Resident memory (`/proc/self/statm`), ≥ 0; NULL where unavailable |
| `goroutines` | integer | no | | ≥ 0 |

Index `core_processes_last_seen_idx` (`last_seen_at`: the 24-hour window and
the 7-day prune). Constraints: `core_processes_component_valid`,
`_instance_length`, `_version_length`, `_commit_length`,
`_go_version_length`, `_rss_nonnegative`, `_goroutines_nonnegative`.

### `core_host`

One row (`id = 1`, `core_host_single_row`): the server's static facts,
upserted by every `system_sample` run.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | smallint | no | `1` | PK (`core_host_pkey`) |
| `os_name` | text | yes | | `PRETTY_NAME` of the host's os-release (`SYSTEM_OS_RELEASE_PATH`), 1–200; NULL when not mounted |
| `kernel` | text | no | | `uname -r`, 1–200 |
| `architecture` | text | no | | `uname -m`, 1–64 |
| `cpu_model` | text | yes | | From `/proc/cpuinfo`, 1–200; NULL when it names none (common on ARM) |
| `cpu_cores` | integer | no | | Logical CPUs, 1–4096 |
| `booted_at` | timestamptz | no | | `btime` of `/proc/stat` |
| `updated_at` | timestamptz | no | `now()` | Database time of the latest sample |

Constraints: `core_host_os_name_length`, `_kernel_length`,
`_architecture_length`, `_cpu_model_length`, `_cpu_cores_range`.

### `core_host_samples`

One row per minute, written by `system_sample`; the minute is the primary
key and the insert does nothing on a conflict, so two workers (or a retried
run) never double a minute. Pruned by `data_retention` after
`SYSTEM_SAMPLES_DAYS` (default 30, 1–365; the primary key serves the
prune). `GET /api/v1/admin/system/metrics` averages them in buckets.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `sampled_at` | timestamptz | no | | The database minute (`date_bin('1 minute', now(), '2000-01-01')`); PK (`core_host_samples_pkey`); a whole minute (`core_host_samples_whole_minute`) |
| `cpu_percent` | real | no | | Busy share of all cores over one second, 0–100 |
| `load_1m`, `load_5m`, `load_15m` | real | no | | ≥ 0 |
| `memory_used_bytes` | bigint | no | | `MemTotal − MemAvailable`, 0…total |
| `memory_total_bytes` | bigint | no | | > 0 |
| `swap_used_bytes` | bigint | no | | 0…swap total |
| `swap_total_bytes` | bigint | no | | ≥ 0 |
| `disk_used_bytes` | bigint | yes | | The filesystem of `SYSTEM_DISK_PATH` (in Compose, Docker's volumes), 0…total; NULL when not measured |
| `disk_total_bytes` | bigint | yes | | > 0; NULL exactly when `disk_used_bytes` is (`core_host_samples_disk_pair`) |

Constraints: `core_host_samples_cpu_range`, `_load_nonnegative`,
`_memory_range`, `_swap_range`, `_disk_pair`, `_disk_range`.

### Permission

`system:read` ("View the Core server, processes, database and versions"),
granted to `superadmin` and `admin` (not `support`).

### Grants

`routevpn_app` gets `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the three
tables through the default privileges (00020): the processes upsert their
rows, the worker upserts the host, adds samples and deletes old processes,
and `data_retention` deletes old samples. The overview also reads, as the
application role, `pg_database_size(current_database())`,
`pg_stat_activity` (the count of this database's connections),
`pg_total_relation_size` of the tables in `public` and `goose_db_version`.

Only new tables and a permission: the previous release runs against this
schema unchanged. **Down** removes the permission (and its grants) and the
three tables; nothing but the samples' history is lost.

## 00046_backup_verify

File: `migrations/00046_backup_verify.sql`. Decision:
[ADR-0042, amendment of 2026-12-19](../architecture/architecture-decisions/0042-backups-from-the-dashboard.md#amendment-2026-12-19-test-restores).

Test restores: `backup_operations.kind` accepts `verify_logical`
(`backup_operations_kind_valid` dropped and added again, validated at once:
the table holds one row per operation), and the unique partial index
`backup_operations_one_verify` (`(true)` where `kind = 'verify_logical'`
and `status` is `queued` or `running`) allows one test restore at a time.
The comment on `secret_sealed` names test restores too. No grant changes:
`routevpn_app` already inserts and updates operations.

The scratch database a test restore uses, `routevpn_verify`, is created and
dropped by `scripts/restore.sh --verify` as the database owner; it is not
part of the schema.

Expand only: the previous release never writes `verify_logical` and runs
against this schema unchanged. **Down** drops the index, deletes the
`verify_logical` operations (the narrower CHECK cannot hold them) and puts
the old CHECK and comment back.

## 00047_node_engine_backend

File: `migrations/00047_node_engine_backend.sql`. Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md); protocol:
[agent-protocol.md](../grpc/agent-protocol.md#host-details).

Which engine backend a node's Agent drives and, for the direct AmneziaWG
engines, which amneziawg-go release it runs. The node page shows them;
node readiness will use them (instant-connect plan section 12.3).

### `vpn_node_status` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `engine_backend` | text | yes | | `HostInfo.engine_backend`: `xui` or `awg`; not restricted to these, so a newer Agent's backend is kept |
| `awg_version` | text | yes | | `HostInfo.awg_version`, e.g. `3.1.20261116` |

Each heartbeat overwrites them like the other host facts (00040), so a
heartbeat without them (an older Agent) leaves them NULL.

| Constraint | Rule |
|---|---|
| `vpn_node_status_engine_text_length` | each ≤ 200 characters |

One row per node, so the CHECK is validated at once. The application
(`internal/nodes`) validates the values first (trimmed, UTF-8, no control
characters, empty stored as NULL). No new grant: `routevpn_app` already
updates the table. The previous release neither reads nor writes the
columns. **Down** drops the constraint and the columns (the stored values
are lost; the next heartbeat after a roll forward reports them again).

## 00048_node_sync

File: `migrations/00048_node_sync.sql`. Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
(decisions 8, 25 and 27); module:
[vpn-provisioning](../modules/vpn-provisioning.md#node-change-log-adr-0048-phase-2).

Storage for node revision sync (Phase 2): nodes whose Agent reports
`peersync.v1` with the `awg` engine backend receive their desired peers
as node-scoped revisions instead of mailbox commands. A node syncs by
revision exactly when it has a `vpn_node_sync` row. The node gateway
creates the row when such an Agent sends its first `sync_status`
(`JoinSync`), deletes it, with the node's change rows, when a sync node's
Agent stops sending one (`LeaveSync`), and decommissioning deletes it
(`DropNodeSync`); other nodes have none and keep the mailbox path
([vpn-provisioning](../modules/vpn-provisioning.md#revision-sync-adr-0048-phase-2b)).
A new row starts at `desired_revision` 1, the empty initial state, which
has no change row (an Agent's cursor 0 means "no sync state", so no
snapshot targets revision 0).

### `vpn_node_sync`

One row per sync node. Kept apart from `vpn_nodes` (operator-edited) and
`vpn_node_status` (heartbeats) so sync bookkeeping, which changes many
times a second, contends with neither.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `node_id` | uuid | no | | PK. FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `desired_revision` | bigint | no | 0 | highest revision sealed for the node; the sealer moves it on by the number of rows it seals |
| `sent_revision` | bigint | no | 0 | highest revision sent on the current stream (gateway) |
| `durable_revision` | bigint | no | 0 | highest contiguous revision the Agent has **durably stored**: a receipt, not the engine's state (that is `vpn_peers.applied_generation`) |
| `snapshot_revision` | bigint | no | 0 | revision of the last full snapshot the Agent stored |
| `snapshot_id` | uuid | yes | | snapshot in progress or last completed |
| `snapshot_target_revision` | bigint | yes | | revision `snapshot_id` was built at; set exactly with `snapshot_id` |
| `last_full_reason` | text | yes | | why the last full snapshot was sent: `cursor_unknown`, `cursor_pruned`, `cursor_regressed`, `node_mismatch`, `digest_mismatch`, `agent_request`, `admin` |
| `last_full_at` | timestamptz | yes | | set exactly with `last_full_reason`, when the gateway starts a snapshot transfer (Phase 2B); the per-node snapshot build limit (one per minute; against the later of this and `vpn_node_status.sync_snapshot_started_at`, 00049) and the `agent_request` and `digest_mismatch` request limits are checked against it |
| `last_ack_at` | timestamptz | yes | | |
| `store_id` | uuid | yes | | the Agent's store identity, recorded by the gateway (Phase 2B); NULL until reported |
| `full_requested_at` | timestamptz | yes | | a full snapshot was requested and not yet served; set exactly with `full_requested_reason` |
| `full_requested_reason` | text | yes | | why it was requested; the same seven reasons as `last_full_reason` |
| `created_at` / `updated_at` | timestamptz | no | `now()` | trigger `vpn_node_sync_set_updated_at` |

| Constraint | Rule |
|---|---|
| `vpn_node_sync_revisions_valid` | every revision ≥ 0; `sent_revision`, `durable_revision` and `snapshot_revision` ≤ `desired_revision` |
| `vpn_node_sync_snapshot_valid` | `snapshot_id` and `snapshot_target_revision` both NULL or both set; the target in 0 … `desired_revision` |
| `vpn_node_sync_full_reason_valid` | `last_full_reason` NULL or one of the seven reasons |
| `vpn_node_sync_full_consistency` | `last_full_reason` and `last_full_at` both NULL or both set |
| `vpn_node_sync_full_requested_reason_valid` | `full_requested_reason` NULL or one of the seven reasons |
| `vpn_node_sync_full_requested_consistency` | `full_requested_reason` and `full_requested_at` both NULL or both set |

### `vpn_node_changes`

The node change log: one row per change of a peer's desired state on a
sync node. Rows carry identities and generations only, never key
material; the peer's state is read from `vpn_peers` when a revision is
sent. `peer_id` has no foreign key, so the log can name probe peers later
and never blocks a peer's deletion.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | PK; global insert order (audit and the sealer's order) |
| `node_id` | uuid | no | | FK → `vpn_nodes(id)` **ON DELETE CASCADE** |
| `revision` | bigint | yes | | NULL while **pending**; then ≥ 1, node-scoped, gap-free, unique per node |
| `peer_id` | uuid | no | | `vpn_peers.id` (no FK) |
| `generation` | bigint | no | | ≥ 1; the peer's generation after the change |
| `kind` | text | no | | `upsert` or `remove`: the intended effect on the node |
| `priority` | smallint | no | 0 | 0 or 1; 1 is enforcement (revocation reasons `device_revoked`, `key_rotated`, `subscription_suspended`, `subscription_ended`, `account_suspended`, `account_deleted`, `bandwidth_exceeded`, `admin`, `node_decommissioned`); 0 for creates and the removals `moved`, `idle` |
| `created_at` | timestamptz | no | `now()` | retention age |
| `sealed_at` | timestamptz | yes | | when the sealer assigned the revision; set exactly with `revision` |

| Constraint | Rule |
|---|---|
| `vpn_node_changes_kind_valid` | `kind IN ('upsert', 'remove')` |
| `vpn_node_changes_priority_valid` | `priority IN (0, 1)` |
| `vpn_node_changes_generation_positive` | `generation >= 1` |
| `vpn_node_changes_sealed_consistency` | `revision` and `sealed_at` both NULL or both set; `revision >= 1` |

| Index | Definition | Serves |
|---|---|---|
| `vpn_node_changes_node_revision_uq` | UNIQUE `(node_id, revision) WHERE revision IS NOT NULL` | no revision twice per node; deltas by revision range |
| `vpn_node_changes_pending_idx` | `(node_id, id) WHERE revision IS NULL` | the sealer's pending rows in id order |
| `vpn_node_changes_created_idx` | `(created_at)` | retention |
| `vpn_node_changes_peer_generation_idx` | `(peer_id, generation)` | the job fallback's per-(peer, generation) lookup (a provisioning job on a sync node writes the missing row) |

| Trigger | Function | Rule |
|---|---|---|
| `vpn_node_changes_seal_once` (BEFORE UPDATE, per row) | `vpn_node_changes_seal_once()` | an UPDATE is allowed only from pending to sealed: `OLD.revision IS NULL`, `NEW.revision` and `NEW.sealed_at` set, every other column unchanged. Anything else (un-sealing, re-sealing, moving `sealed_at`, sealing without `sealed_at`, changing another column) raises `insufficient_privilege` ("sealed once"), for every role including the owner |

**Writing and sealing** (`internal/provisioning/changes.go`). A
transaction that changes a peer's desired state inserts pending rows
(revision NULL) only, for nodes that have a `vpn_node_sync` row, reading
that row without a lock: `CreatePeer` (upsert, generation 1, priority 0),
`RequestRevoke` (remove at the new generation, priority by reason),
`RetireNodePeers` (one remove per peer that was provisioning or active,
priority 1), `ReplaceProbePeer` (upsert of the new probe peer at 1,
remove of the old one at 2) and the job fallback (the job's own
change, if no row has its peer and generation). So transactions that touch several nodes take no node locks
in any order, and a rolled-back savepoint takes its rows with it. The
sealer (`SealChanges`), in its own short transaction, locks the node's
`vpn_node_sync` row, numbers up to 10 000 pending rows
`desired_revision + 1 …` in id order, sets `sealed_at` and moves
`desired_revision` on by the count. Revisions follow id (insert) order
within a seal batch, not commit order: a writer that commits late is
sealed in a later batch. The order of two changes of one peer is carried
by the peer's generation.

**Privileges.** `routevpn_app` may SELECT, INSERT and DELETE (retention);
table-level UPDATE is revoked and UPDATE granted on `revision` and
`sealed_at` only, so every other column is fixed once written.
`TestAppRolePrivileges` pins both, column by column. The column grant
alone would also allow un-sealing or re-numbering a row; the trigger
`vpn_node_changes_seal_once` refuses that (`TestNodeChangesSealOnce`). The
trigger function runs with the caller's rights and reads no table, so,
like the other trigger functions, it sets no `search_path` and keeps the
default EXECUTE grant (PostgreSQL refuses to call a trigger function
outside a trigger).

### Retention

`data_retention` deletes rows older than `RETENTION_NODE_CHANGES_DAYS`
(default 7, 1–3650, never forever; the window is also the active-node
window of ADR-0048 decision 8), in batches, except:
- a sealed row its node has not durably stored yet
  (`revision > durable_revision`) while the node was in contact within the
  window (`vpn_node_status.last_heartbeat_at` at or after the cutoff; the
  heartbeat time survives a closed stream, `stream_seen_at` does not). A
  node away longer loses them and gets a full snapshot when it returns;
- a pending row (revision NULL) of a node with a `vpn_node_sync` row: it
  has no revision yet, so its loss could not be detected as a gap and the
  node would never receive the change.

Rows of a node without a `vpn_node_sync` row are deleted by age alone.
**Hard cap:** a sealed row older than four windows (28 days by default)
is deleted whatever its node, so a node that keeps sending heartbeats but
never stores cannot grow the log without bound; it gets a `cursor_pruned`
snapshot instead. Pending rows have no cap.

### `vpn_peers` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `last_apply_error` | text | yes | | the Agent-reported failure of the latest apply (`PeerApplyStatus`, Phase 2B), for display; ≤ 500 characters. `last_error` keeps its meaning (command errors). |
| `apply_failed_at` | timestamptz | yes | | set exactly with `last_apply_error`; the same reason again within a minute leaves the row unwritten (resent results), so it is refreshed at most once a minute |

| Constraint | Rule |
|---|---|
| `vpn_peers_last_apply_error_length` | `last_apply_error` NULL or ≤ 500 characters (NOT VALID: existing rows are all NULL; new writes are checked) |
| `vpn_peers_apply_failure_consistency` | `last_apply_error` and `apply_failed_at` both NULL or both set (NOT VALID, likewise) |

Nullable without a default, so adding them rewrites no row. Nothing
writes them before Phase 2B.

The previous release neither reads nor writes any of this and runs
against the schema unchanged. **Down** drops the peer constraints and
columns, the seal-once trigger and function, the
`(peer_id, generation)` index and both tables; sync nodes then start
again from a full snapshot.

## 00049_node_snapshot_started

File: `migrations/00049_node_snapshot_started.sql`. Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md); behaviour:
[vpn-provisioning.md](../modules/vpn-provisioning.md) (snapshot build limit).

The node gateway builds at most one revision sync snapshot per node per
minute, measured from `vpn_node_sync.last_full_at`. Leaving revision sync
deletes that row, so a node that alternated streams with and without
`sync_status` got a new row, and an unlimited first snapshot, on every
join. The start is now also kept on the node's status row, which lives as
long as the node.

### `vpn_node_status` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `sync_snapshot_started_at` | timestamptz | yes | | the last snapshot start of the node (database clock), written in the same statement as `vpn_node_sync.last_full_at`; `SnapshotWait` uses the later of the two |

No constraint: any time is valid, and NULL means no snapshot was ever
started. A nullable column without a default rewrites no row. No new
grant: `routevpn_app` already updates the table. The previous release
neither reads nor writes it (it measures the limit from `last_full_at`
only) and runs against the schema unchanged. **Down** drops the column;
the limit then falls back to `last_full_at` (a leave and a join again get
one free snapshot, as before).

## 00050_fleet_addresses

File: `migrations/00050_fleet_addresses.sql`. Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
(decisions 7, 15, 19; Phase 3 owner decisions D1, D2, D5); module:
[ipam](../modules/ipam.md#fleet-addresses).

A device with fleet installations has one tunnel address per family that
is the same on every fleet node. It comes from a fleet pool (option B of
the plan, decision 15), not from a node's `ip_pools` row, so the 3x-ui
path's per-node IPAM is untouched.

### `vpn_fleet_pools`

One row per address family.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | `gen_random_uuid()` | PK |
| `family` | smallint | no | | 4 or 6; unique (`vpn_fleet_pools_family_uq`) |
| `cidr` | cidr | no | | IPv4: always `10.200.0.0/16` (seeded by the migration). IPv6: the deployment's ULA `/64` (`VPN_FLEET_IPV6_CIDR`), inserted once by the API at start |
| `created_at` | timestamptz | no | `now()` | |
| `last_allocated_at` | timestamptz | yes | | when the allocator last handed out an address of the pool |

| Constraint | Rule |
|---|---|
| `vpn_fleet_pools_family_valid` | `family IN (4, 6)` |
| `vpn_fleet_pools_family_matches` | `family(cidr) = family` |
| `vpn_fleet_pools_ipv4_fixed` | an IPv4 pool is `10.200.0.0/16` (the Agent hard-codes it) |
| `vpn_fleet_pools_ipv6_ula` | an IPv6 pool is a `/64` inside `fd00::/8` |

**Privileges.** `routevpn_app` may SELECT and INSERT; table-level UPDATE
and DELETE are revoked, and UPDATE is granted on `last_allocated_at` only:
`SELECT … FOR UPDATE`, the allocator's pool lock, needs UPDATE on at least
one column. A range therefore never moves and a pool is never removed by
the application (`TestAppRolePrivileges`).

### `device_addresses`

A device's fleet address of one family. Kept for the device's lifetime and
re-used when the device needs an address again.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `device_id` | uuid | no | | FK → `devices(id)` ON DELETE RESTRICT; PK with `family` |
| `family` | smallint | no | | 4 or 6 |
| `pool_id` | uuid | no | | FK → `vpn_fleet_pools(id)` ON DELETE RESTRICT |
| `address` | inet | no | | `/32` (IPv4) or `/128` (IPv6) of the family |
| `allocated_at` | timestamptz | no | `now()` | when the device got the current address |
| `released_at` | timestamptz | yes | | NULL while the device holds the address |
| `quarantine_until` | timestamptz | yes | | set with `released_at` (24 h later, `ipam.Quarantine`): no other device gets the address before then |
| `updated_at` | timestamptz | no | `now()` | trigger `device_addresses_set_updated_at` |

| Constraint | Rule |
|---|---|
| `device_addresses_pkey` | PK `(device_id, family)` |
| `device_addresses_family_valid` | `family IN (4, 6)` |
| `device_addresses_address_host` | the address is of the row's family and a host address (`/32`, `/128`) |
| `device_addresses_release_consistency` | `released_at` and `quarantine_until` both NULL or both set; the quarantine ends at or after the release |
| `device_addresses_release_order` | released at or after the allocation |

| Index | Definition | Serves |
|---|---|---|
| `device_addresses_live_address_uq` | UNIQUE `(address) WHERE released_at IS NULL` | one live holder per address |
| `device_addresses_quarantine_idx` | `(address, quarantine_until) WHERE released_at IS NOT NULL` | the allocator skipping quarantined addresses |
| `device_addresses_live_allocated_idx` | `(allocated_at) WHERE released_at IS NULL` | the 30-day reclaim sweep |
| `device_addresses_pool_idx` | `(pool_id)` | the pool's foreign key; usage counts |

**Privileges.** SELECT, INSERT and UPDATE; DELETE is revoked
(`TestAppRolePrivileges`).

Nothing writes `device_addresses` before Phase 3D turns fleet mode on. The
previous release neither reads nor writes either table and runs against
the schema unchanged. **Down** refuses (`migration 00050 down: …`) while
`device_addresses` has any row or the IPv6 fleet range is stored
(security review L2: a device's fleet address is what every fleet node
knows it by, and the ULA `/64` never changes, decision 33); remove them as
the owner first. It then drops both tables. Test:
`TestFleetMigrationDown`.

## 00051_fleet_peers

File: `migrations/00051_fleet_peers.sql`. Decision: ADR-0048 Phase 3
(plan section 5.3 "expand"; owner decisions D3, D9, D11).

### `vpn_peers` (changed)

A row stays one device key on one node's engine. Rows of scope `fleet` are
fleet installations: one per (device, eligible fleet node, engine), with
the device's fleet address and a fleet pool instead of a per-node pool.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `scope` | text | no | `'session'` | `session` (every existing row: today's one live peer per device on a per-node pool) or `fleet` |
| `pool_id` | uuid | **yes** (was no) | | NULL exactly for fleet rows (`vpn_peers_scope_pools_valid`) |
| `fleet_pool_id` | uuid | yes | | FK → `vpn_fleet_pools(id)` ON DELETE RESTRICT; the fleet IPv4 pool of a fleet row |
| `fleet_pool_v6_id` | uuid | yes | | FK → `vpn_fleet_pools(id)` ON DELETE RESTRICT; the fleet IPv6 pool of a fleet row with an IPv6 address |
| `not_after` | timestamptz | yes | | when the node stops accepting the peer on its own (`Peer.not_after`); for fleet rows the exact `subscriptions.ends_at` (D9), written from Phase 3D. NULL: no local expiry |

| Constraint | Rule |
|---|---|
| `vpn_peers_scope_valid` | `scope IN ('session', 'fleet')` |
| `vpn_peers_scope_pools_valid` | `session`: `pool_id` set, both fleet pools NULL. `fleet`: `pool_id` and `pool_v6_id` NULL, `fleet_pool_id` set, and `fleet_pool_v6_id` only with an `address_v6` |
| `vpn_peers_live_v6_has_any_pool` | replaces `vpn_peers_live_v6_has_pool` (00023, dropped): a live peer's IPv6 address belongs to `pool_v6_id` or `fleet_pool_v6_id` |
| `vpn_peers_fleet_pool_id_fkey`, `vpn_peers_fleet_pool_v6_id_fkey` | the fleet pool foreign keys |
| `vpn_peers_revoke_reason_valid` | adds `node_drained` (the node left the fleet: drained or disabled) and `fleet_disabled` (`VPN_FLEET_MODE` turned off) |

Every constraint above is added `NOT VALID` (new writes are checked at
once) and validated by 00056. The new columns are nullable or have a
constant default and `DROP NOT NULL` changes only the catalogue, so no row
is rewritten. `max_peers` and its CHECK are unchanged: fleet installations
do not count against it (D3).

### `vpn_peer_events` (changed)

| Constraint | Rule |
|---|---|
| `vpn_peer_events_event_valid` | adds `renewed` (`not_after` moved by a renewal, Phase 3D); `NOT VALID`, validated by 00056 |

The previous release neither reads nor writes the new columns and runs
against the schema unchanged while every row is a session row; it cannot
read a fleet row (it scans `pool_id` as non-null), so `VPN_FLEET_MODE`
stays `off` until every replica runs the release that reads them.
**Down** refuses while any fleet row, a peer revoked as `node_drained` or
`fleet_disabled`, or a `renewed` event exists; otherwise it restores the
old CHECKs, sets `pool_id` NOT NULL again and drops the columns.

## 00052_peers_live_session_index

File: `migrations/00052_peers_live_session_index.sql` (`NO TRANSACTION`).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_one_live_session_per_device_uq` | UNIQUE `(device_id) WHERE scope = 'session' AND status IN ('provisioning', 'active')` | one live session peer per device: the replacement of `vpn_peers_one_live_per_device_uq` for session rows |

Built `CONCURRENTLY`. **Down** drops it (`CONCURRENTLY`).

## 00053_peers_live_fleet_index

File: `migrations/00053_peers_live_fleet_index.sql` (`NO TRANSACTION`).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_one_live_per_device_node_engine_uq` | UNIQUE `(device_id, node_id, engine_id) WHERE scope = 'fleet' AND status IN ('provisioning', 'active')` | one live fleet installation per device, node and engine |

Built `CONCURRENTLY`. **Down** drops it.

## 00054_peers_session_live_index

File: `migrations/00054_peers_session_live_index.sql` (`NO TRANSACTION`).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_session_live_idx` | `(node_id, engine_id) WHERE scope = 'session' AND status IN ('provisioning', 'active', 'revoking')` | the scheduler's per-node and per-engine capacity counts once they count session rows only (Phase 3C); `vpn_peers_node_live_idx` and `vpn_peers_engine_live_idx` would also cover every fleet row |

Built `CONCURRENTLY`. **Down** drops it.

## 00055_drop_peers_one_live_per_device

File: `migrations/00055_drop_peers_one_live_per_device.sql` (`NO TRANSACTION`).

Drops `vpn_peers_one_live_per_device_uq` (00013), `CONCURRENTLY`: a device
with fleet installations on several nodes has several live rows. Session
rows stay exactly as constrained, by `vpn_peers_one_live_session_per_device_uq`
(00052). **Down** refuses while any fleet row exists, then builds the old
index again `CONCURRENTLY`.

## 00056_validate_fleet_peer_constraints

File: `migrations/00056_validate_fleet_peer_constraints.sql`.

`VALIDATE CONSTRAINT` for the seven constraints 00051 added `NOT VALID`
(`vpn_peers_fleet_pool_id_fkey`, `vpn_peers_fleet_pool_v6_id_fkey`,
`vpn_peers_scope_valid`, `vpn_peers_scope_pools_valid`,
`vpn_peers_live_v6_has_any_pool`, `vpn_peers_revoke_reason_valid`,
`vpn_peer_events_event_valid`). Validation scans the rows holding a
`SHARE UPDATE EXCLUSIVE` lock, so reads and writes continue. **Down** does
nothing (a validated constraint enforces what the `NOT VALID` one did for
new writes; 00051's Down drops them). Tests:
`TestFleetSchemaConstraints`, `TestFleetMigrationDown` (`migrations/`).

## 00057_node_fleet_capability

File: `migrations/00057_node_fleet_capability.sql`. Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
Phase 3 (step 3C, capability flapping); module:
[vpn-provisioning](../modules/vpn-provisioning.md#fleet-nodes).

### `vpn_node_status` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `fleet_capable_since` | timestamptz | yes | | the heartbeat (database clock) that started the node's current `fleet_address.v1` period; kept while the capability is reported and when it comes back within the hysteresis; NULL: never reported |
| `fleet_capable_lost_at` | timestamptz | yes | | the first heartbeat without `fleet_address.v1` since it was last reported; NULL while it is reported |

| Constraint | Rule |
|---|---|
| `vpn_node_status_fleet_capability_valid` | `fleet_capable_lost_at IS NULL OR fleet_capable_since IS NOT NULL` (a loss needs a period); validated at once (one row per node) |

Written only by the heartbeat (`nodes.Service.Heartbeat`). A node holds the
capability while `fleet_capable_since` is set and `fleet_capable_lost_at`
is NULL or less than `provisioning.FleetCapabilityHysteresis` (10 minutes)
ago (`provisioning.FleetNodeStates`): an Agent restart or a quick rollback
does not remove up to 65,532 installations. Nullable columns without a
default rewrite no row; no new grant (`routevpn_app` already updates the
table). The previous release neither reads nor writes them and runs
against the schema unchanged (its heartbeats leave them as they are).
**Down** drops the constraint and the columns. Tests:
`TestFleetScopeSchema`, `TestFleetScopeMigrationDown` (`migrations/`),
`TestHeartbeatTracksFleetCapability` (`internal/nodes`),
`TestFleetNodeEligibility` (`internal/provisioning`).

## 00058_peers_fleet_address_index

File: `migrations/00058_peers_fleet_address_index.sql` (`NO TRANSACTION`).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_fleet_live_address_uq` | UNIQUE `(node_id, engine_id, address) WHERE scope = 'fleet' AND status IN ('provisioning', 'active')` | one live fleet installation per address on a node's engine: the per-pool guard `vpn_peers_live_address_uq` (00013) does not see fleet rows (`pool_id` is NULL), and an engine would silently move a duplicate address to the newest peer (ADR-0048 decision 9) |

Revoking rows are not covered, as in 00053: a device whose key is rotated
gets its new installation, with the same fleet address, while the old one
is being removed. Addresses of different devices cannot meet while fleet
IPAM holds (an address is released only when no installation of its
device is live, revoking included, and then quarantined). Built
`CONCURRENTLY` after `DROP INDEX CONCURRENTLY IF EXISTS`, so a re-run after
a failed build starts again; empty until Phase 3D creates fleet rows.
**Down** drops it (`CONCURRENTLY`). Tests: `TestFleetScopeSchema`,
`TestFleetScopeMigrationDown` (`migrations/`).

## 00059_peers_session_idle_index

File: `migrations/00059_peers_session_idle_index.sql` (`NO TRANSACTION`).
Decision:
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
Phase 3 (step 3D).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_session_active_last_used_idx` | `(last_used_at) WHERE status = 'active' AND scope = 'session'` | the idle peer sweep (`provisioning.SweepIdlePeers`, every 5 minutes), which only revokes session peers: with `vpn_peers_active_last_used_idx` (00024, every active row) it would walk up to 65,532 active fleet installations per fleet node in `last_used_at` order on every run |

`vpn_peers_active_last_used_idx` stays (the previous release's sweep reads
it); a later release may drop it. Built `CONCURRENTLY` after `DROP INDEX
CONCURRENTLY IF EXISTS`. **Down** drops it. Tests:
`TestIdleSweepUsesTheSessionIndex` (`internal/provisioning`, the sweep's
plan with 2,000 active fleet rows), `TestFleetReconcileSchema`,
`TestFleetReconcileMigrationDown` (`migrations/`).

## 00060_peers_fleet_not_after_index

File: `migrations/00060_peers_fleet_not_after_index.sql` (`NO TRANSACTION`).

| Index | Definition | Serves |
|---|---|---|
| `vpn_peers_fleet_not_after_idx` | `(not_after) WHERE scope = 'fleet' AND status IN ('provisioning', 'active')` | the late-renewal gauge (`routevpn_vpn_fleet_renewal_late`, every minute): live installations whose `not_after` is less than an hour away while their subscription runs on |

Built `CONCURRENTLY` after `DROP INDEX CONCURRENTLY IF EXISTS`; session
rows (no `not_after`) are not covered. **Down** drops it. Tests:
`TestFleetReconcileSchema`, `TestFleetReconcileMigrationDown`.

## 00061_fleet_reclaim_key_share

File: `migrations/00061_fleet_reclaim_key_share.sql`. Decisions 30 and 38
of ADR-0048; module:
[vpn-provisioning](../modules/vpn-provisioning.md#fleet-reconciler).

### `device_addresses` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `reclaim_requested_at` | timestamptz | yes | | set by the reclaim sweep when the live address went unused for 30 days (no handshake on any node, `ipam.FleetReclaimAfter`) and the device's fleet installations were revoked (`idle`); while set, the fleet reconciler creates no installation for the device. Cleared by a handshake (`ipam.CancelFleetReclaim`), a fleet connect (`ipam.AllocateFleetCapped`; since the security review a profile request no longer does, ADR-0048 decision 53) and by the release |

| Constraint | Rule |
|---|---|
| `device_addresses_reclaim_live` | `reclaim_requested_at IS NULL OR released_at IS NULL` (only a live address is being reclaimed); added `NOT VALID`, then validated (the column is new: every row passes) |

### `vpn_key_share_suspects`

One row per device whose key had handshakes on two or more nodes within
one 3-minute window (decision 38). Written and pruned only by the worker's
`vpn_fleet_key_share` task (`provisioning.DetectKeySharing`); detection
only, nothing is blocked. No key material, no address.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `device_id` | uuid | no | | PK; FK `devices` ON DELETE CASCADE |
| `user_id` | uuid | no | | FK `users` ON DELETE CASCADE (the owner, for the operator) |
| `first_seen_at` | timestamptz | no | `now()` | start of the current streak |
| `last_seen_at` | timestamptz | no | `now()` | the last counted window |
| `streak` | integer | no | 1 | windows in a row; 2 or more counts as shared (`routevpn_vpn_fleet_key_shared_devices`) |
| `nodes` | integer | no | | nodes with a handshake in the last counted window |
| `confirmed_at` | timestamptz | yes | | when the streak first reached 2 |

| Constraint / index | Rule |
|---|---|
| `vpn_key_share_suspects_pkey` | `(device_id)` |
| `vpn_key_share_suspects_streak_positive` | `streak >= 1` |
| `vpn_key_share_suspects_nodes_valid` | `nodes >= 2` |
| `vpn_key_share_suspects_seen_order` | `last_seen_at >= first_seen_at` |
| `vpn_key_share_suspects_user_idx` | `(user_id)` (FK) |
| `vpn_key_share_suspects_last_seen_idx` | `(last_seen_at)` (the daily prune and the gauge) |

`routevpn_app` gets SELECT, INSERT, UPDATE and DELETE through the default
privileges (00020); rows not seen for 24 hours are deleted. The previous
release neither reads nor writes the column or the table. **Down**
refuses (`migration 00061 down: …`) while an address is marked for
reclaim or a key-sharing suspect exists (security review L2: an older
reconciler would install a marked device again, and the suspects are the
only record of a detected sharing); it then drops the table, the
constraint and the column. Tests: `TestFleetReconcileSchema`,
`TestFleetReconcileMigrationDown`, `TestAppRolePrivileges` (`migrations/`),
`TestFleetReclaimMark` (`internal/ipam`), `TestFleetAddressReclaim`,
`TestKeySharing` (`internal/provisioning`).

## 00062_node_fleet_enabled

File: `migrations/00062_node_fleet_enabled.sql`. Decision 51 of
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
(security review S1); module:
[vpn-provisioning](../modules/vpn-provisioning.md#fleet-nodes).

### `vpn_nodes` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `fleet_enabled` | boolean | no | `false` | an operator opted the node into the fleet (`PUT /api/v1/admin/nodes/{nodeID}/fleet`, `nodes:write`, audited as `admin.node_fleet_changed`). Required for fleet eligibility (reason `not_enabled`); turning it off revokes the node's fleet installations (`node_drained`, throttled). An Agent cannot set it |

A constant default adds the column without a table rewrite; every
existing node starts opted out. No new grant: `routevpn_app` already
updates `vpn_nodes`. The previous release neither reads nor writes the
column. **Down** refuses (`migration 00062 down: …`) while any node is
opted in, then drops the column. Tests: `TestFleetReviewSchema`,
`TestFleetMigrationDown` (`migrations/`), `TestSetFleetEnabled`
(`internal/nodes`), `TestFleetNodeOptOut` (`internal/provisioning`),
`TestAdminNodeFleetHTTP` (`internal/app/api`).

## 00063_peers_fleet_not_after_check

File: `migrations/00063_peers_fleet_not_after_check.sql`. Decision 37 of
ADR-0048 (security review L3).

| Constraint | Rule |
|---|---|
| `vpn_peers_fleet_not_after_set` | `scope <> 'fleet' OR not_after IS NOT NULL`: a fleet installation always carries the time its node removes it on its own. Added `NOT VALID` (new writes are checked; no scan under the ACCESS EXCLUSIVE lock), validated by 00064 |

Every writer of fleet rows sets `not_after` (`provisioning.insertFleetRows`,
`CreateFleetPeer`), and renewals only move it. **Down** drops the
constraint.

## 00064_validate_peers_fleet_not_after

File: `migrations/00064_validate_peers_fleet_not_after.sql`.
`VALIDATE CONSTRAINT vpn_peers_fleet_not_after_set` under SHARE UPDATE
EXCLUSIVE (reads and writes go on). It fails if a fleet row without
`not_after` exists; set it to the subscription's `ends_at` (or revoke the
installation) and run it again. **Down** does nothing (00063's Down drops
the constraint). Tests: `TestFleetReviewSchema`, `TestFleetSchemaConstraints`
(`migrations/`).

## 00065_fleet_health

File: `migrations/00065_fleet_health.sql`. Decision 50 of ADR-0048
(security review B2); module:
[vpn-provisioning](../modules/vpn-provisioning.md#fleet-health).

### `vpn_fleet_health`

One row: the result of the worker's last `vpn_fleet_health` run
(`provisioning.ReadFleetHealth`, every minute). `GET /api/v1/admin/vpn/fleet`
reads it (`provisioning.ReadStoredFleetHealth`) instead of counting
coverage on request. Safe to lose: the next run writes it again.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | smallint | no | `1` | PK; always 1 |
| `mode` | text | no | | the `VPN_FLEET_MODE` the counts were measured under; the API shows them only for its own mode |
| `missing` | bigint | no | | wanted (device, eligible node) pairs without a live installation |
| `coverage_gap` | bigint | no | | wanted pairs on healthy eligible nodes without an active installation |
| `renewal_late` | bigint | no | | live installations whose `not_after` is within the hour while their subscription runs longer |
| `measured_at` | timestamptz | no | `now()` | the run's database time; the API hides counts older than 10 minutes (`vpn.FleetHealthStale`) |

| Constraint | Rule |
|---|---|
| `vpn_fleet_health_pkey` | `(id)` |
| `vpn_fleet_health_one_row` | `id = 1` |
| `vpn_fleet_health_mode_valid` | `mode IN ('off', 'staff', 'all')` |
| `vpn_fleet_health_counts_valid` | `missing`, `coverage_gap`, `renewal_late` ≥ 0 |

`routevpn_app` may SELECT, INSERT and UPDATE (default privileges, 00020);
DELETE is revoked. The previous release neither reads nor writes the
table. **Down** drops it. Tests: `TestFleetReviewSchema`,
`TestAppRolePrivileges` (`migrations/`), `TestAdminFleetSnapshot`
(`internal/vpn`), `TestFleetAdminHTTP` (`internal/app/api`).

## 00066_node_setup_kind

File: `migrations/00066_node_setup_kind.sql`. Decision 55 of
[ADR-0048](../architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md)
and the 2026-12-21 amendment of
[ADR-0030](../architecture/architecture-decisions/0030-one-command-node-setup.md);
module: [nodes](../modules/nodes.md#one-command-setup).

### `vpn_nodes` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `setup_kind` | text | yes | | how `POST /api/v1/admin/nodes/setup` installs the node's server: `standard` (3x-ui and the Agent with a Core-chosen IPv4 pool) or `fleet` (the Agent with one AmneziaWG engine on the IPv4 fleet range, no pool). `NULL` for nodes created with `POST /api/v1/admin/nodes` and for every node from before 00066. Fixed at setup. A `fleet` node needs no pool for a new setup command, gets none from IPAM (`ErrFleetNodePool`), and is opted into the fleet (`fleet_enabled`) by the probe that auto-enables it |

| Constraint | Rule |
|---|---|
| `vpn_nodes_setup_kind_valid` | `setup_kind IN ('standard', 'fleet')` (NULL passes) |

A nullable column without a default adds no table rewrite; the CHECK
reads every row of `vpn_nodes` once while the column is added (one row
per server). No new grant: `routevpn_app` already inserts into and updates
`vpn_nodes`. The previous release neither reads nor writes the column.
**Down** drops the column and its CHECK; afterwards a fleet node is an
ordinary one to the Core (a new setup command needs a pool, a pending
auto-enable no longer opts it in). Tests: `TestNodeSetupKindSchema`,
`TestNodeSetupKindMigrationDown` (`migrations/`), `TestFleetSetup`,
`TestFleetSetupAutoEnable` (`internal/nodes`), `TestFleetSetupBlocksNodePool`
(`internal/ipam`), `TestNodeSetupFleetHTTP` (`internal/app/api`).

## 00069_client_location

File: `migrations/00069_client_location.sql`.
[ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)
(supersedes ADR-0040 §2 in part); modules: [audit logs](../modules/audit-logs.md),
[auth](../modules/auth.md), [devices](../modules/devices.md).

Country and city are what Cloudflare reported for the client address
(`cf-ipcountry`, `cf-ipcity`); they are never recorded for a request that
came from one of the nodes' addresses (the device's own tunnel).

### `audit_logs` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `client_country` | text | yes | | ISO 3166-1 alpha-2 |
| `client_city` | text | yes | | 1–100 characters |
| `hash_version` | smallint | no | `1` | canonical form of `hash`: 1 = no location (every record before 00069, and every record while `AUDIT_RECORD_LOCATION` is off); 2 = also covers `client_country` and `client_city` (`internal/audit`). The verifier picks the form by this column and flags a version-1 record that has a location |

### `user_sessions` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `country`, `city` | text | yes | | location at sign-in |
| `last_ip` | inet | yes | | latest client address, updated with `last_seen_at` (at most every 5 minutes) |
| `last_country`, `last_city` | text | yes | | latest recorded location; a request through a node updates `last_ip` only |
| `last_location_at` | timestamptz | yes | | when the latest location was recorded |

### `devices` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `last_ip` | inet | yes | | address of the last successful connect |
| `last_via_node` | boolean | yes | | the last connect came through a node, so its location was not recorded |
| `last_country`, `last_city` | text | yes | | location of the last connect with a known location |
| `last_lat`, `last_lon` | numeric(4,1) | yes | | rounded to 0.1° (about 11 km); only when Cloudflare sent coordinates. Auto placement only, never returned by the API |
| `last_location_at` | timestamptz | yes | | when the location columns were written |

Auto placement uses `last_lat`/`last_lon` (else the centroid of
`last_country`) when the connect itself has no location and
`last_location_at` is at most 7 days old.

### `device_connections` (new)

One row per successful `POST /api/v1/vpn/connect`. Append-only for the
application (UPDATE revoked); rows are deleted by retention
(`RETENTION_DEVICE_CONNECTIONS_DAYS`, default 180) and with the account.

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | bigint identity | no | | keyset cursor of the history endpoints |
| `device_id` | uuid | no | | FK `devices` ON DELETE CASCADE |
| `user_id` | uuid | no | | FK `users` ON DELETE CASCADE |
| `connected_at` | timestamptz | no | `now()` | |
| `client_ip` | inet | yes | | |
| `via_node` | boolean | no | `false` | |
| `country`, `city` | text | yes | | always NULL when `via_node` |
| `requested_region` | text | yes | | NULL for Auto |
| `scope` | text | no | | `session` or `fleet` |
| `node_id` | uuid | yes | | FK `vpn_nodes` ON DELETE SET NULL |
| `region_code` | text | yes | | region of the answering node |

| Constraint / index | Rule |
|---|---|
| `device_connections_country_valid` | `country ~ '^[A-Z]{2}$'` (NULL passes) |
| `device_connections_city_length` | 1–100 characters |
| `device_connections_no_location_via_node` | `NOT via_node OR (country IS NULL AND city IS NULL)` |
| `device_connections_scope_valid` | `scope IN ('session', 'fleet')` |
| `device_connections_device_idx` | `(device_id, id DESC)`: the history pages |
| `device_connections_user_idx` | `(user_id)`: account deletion |
| `device_connections_connected_at_idx` | `(connected_at)`: retention |

The CHECK constraints on the existing tables are added `NOT VALID` (they
hold for every new row) and validated by 00070. Nullable columns and a
constant default rewrite no table and fire no trigger. **Down** drops the
new table and columns, but refuses while version-2 audit records exist
(their hash covers the columns it would drop). Tests:
`TestAppRolePrivileges` (`migrations/`), `internal/audit`,
`internal/auth` (`location_test.go`), `internal/devices`
(`connections_test.go`), `internal/vpn` (`location_test.go`),
`internal/retention`, `internal/app/api` (`location_integration_test.go`).

## 00070_client_location_validate

File: `migrations/00070_client_location_validate.sql` (no transaction).
Validates the ten CHECK constraints 00069 added `NOT VALID` (a SHARE UPDATE
EXCLUSIVE lock: writes go on) and builds `devices_last_location_idx` on
`devices (last_location_at) WHERE last_location_at IS NOT NULL`
`CONCURRENTLY`, for the retention rule that clears a device's location.
**Down** drops the index; the constraints stay validated.

## 00071_app_login_notices

File: `migrations/00071_app_login_notices.sql`. Design:
[app-info.md](../modules/app-info.md#the-login-screens-notice-and-banner),
[ADR-0050](../architecture/architecture-decisions/0050-login-screen-notice-and-banner.md).

New nullable columns on `app_info` (00037). There is a notice when
`notice_en` or `notice_bn` is set, a banner when `banner_style` is set.

| Column | Type | Notes |
|---|---|---|
| `notice_en`, `notice_bn` | text | the notice, one line per language |
| `notice_url`, `banner_url` | text | what a tap opens |
| `notice_ends_at`, `banner_ends_at` | timestamptz | from when it is no longer shown; NULL for no end |
| `banner_style` | text | `offer` (green) or `news` (blue) |
| `banner_icon` | text | `tag`, `moon`, `flag`, or NULL for none |
| `banner_country` | text | ISO 3166-1 alpha-2 country of the flag |
| `banner_title_en`, `banner_title_bn` | text | the title per language |
| `banner_text_en`, `banner_text_bn` | text | the line below the title per language |

| Constraint | Rule |
|---|---|
| `app_info_notice_en_valid`, `app_info_notice_bn_valid`, `app_info_banner_text_en_valid`, `app_info_banner_text_bn_valid` | NULL, or 1–60 characters without C0/C1 control characters, U+2028 or U+2029 |
| `app_info_banner_title_en_valid`, `app_info_banner_title_bn_valid` | NULL, or 1–30 characters, same characters |
| `app_info_notice_url_valid`, `app_info_banner_url_valid` | as `app_info_renew_url_valid` (00037) |
| `app_info_notice_complete` | a link or an end only with a text |
| `app_info_banner_style_valid`, `app_info_banner_icon_valid` | one of the values above |
| `app_info_banner_country_valid`, `app_info_banner_flag_country` | two upper-case letters; set exactly when the icon is `flag` |
| `app_info_banner_complete` | a style needs a title in at least one language; nothing else without a style |

The table has one row, so the CHECKs are validated at once. **Down** drops
the columns. Tests: `TestAppInfoLoginConstraints` (`migrations/`),
`TestSaveLogin` (`internal/appinfo`).

## 00072_app_home_banner

File: `migrations/00072_app_home_banner.sql`. Design:
[app-info.md](../modules/app-info.md#the-main-screens-banner),
[ADR-0051](../architecture/architecture-decisions/0051-main-screen-banner.md).

New nullable columns on `app_info` (00037) for the banner of the apps'
main screen, separate from the login screen's (00071). There is a banner
when `home_banner_style` is set.

| Column | Type | Notes |
|---|---|---|
| `home_banner_style` | text | `offer` (green) or `news` (blue) |
| `home_banner_icon` | text | `tag`, `moon`, `flag`, or NULL for none |
| `home_banner_country` | text | ISO 3166-1 alpha-2 country of the flag |
| `home_banner_title_en`, `home_banner_title_bn` | text | the title per language |
| `home_banner_text_en`, `home_banner_text_bn` | text | the line below the title per language |
| `home_banner_url` | text | what a tap opens |
| `home_banner_ends_at` | timestamptz | from when it is no longer shown; NULL for no end |

The constraints are those of the `banner_*` columns in 00071, with the
same rules: `app_info_home_banner_style_valid`,
`app_info_home_banner_icon_valid`, `app_info_home_banner_country_valid`,
`app_info_home_banner_flag_country`,
`app_info_home_banner_title_en_valid`,
`app_info_home_banner_title_bn_valid`,
`app_info_home_banner_text_en_valid`, `app_info_home_banner_text_bn_valid`,
`app_info_home_banner_url_valid` and `app_info_home_banner_complete`.

The table has one row, so the CHECKs are validated at once. **Down** drops
the columns. Tests: `TestAppInfoHomeConstraints` (`migrations/`),
`TestSaveHome` (`internal/appinfo`).

## 00073_reseller_api_keys

File: `migrations/00073_reseller_api_keys.sql`. Design:
[reseller.md](../modules/reseller.md#api-keys-00073-adr-0052),
[ADR-0052](../architecture/architecture-decisions/0052-reseller-api-keys.md).

### `resellers` (changed)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `api_enabled` | boolean | no | `false` | an administrator lets the reseller use API keys; needs a limit (`resellers_api_enabled_has_limit`) |
| `api_daily_limit_minor` | bigint | yes | | 1…10¹² (`resellers_api_daily_limit_range`): the most all its keys together may spend in any 24 hours |

### `reseller_api_keys` (new)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `id` | uuid | no | | PK |
| `reseller_id` | uuid | no | | FK `resellers`, RESTRICT |
| `name` | text | no | | 1–60 characters |
| `key_hash` | bytea | no | | SHA-256 of the key, 32 bytes, unique (`reseller_api_keys_hash_uq`) |
| `key_hint` | text | no | | the key's last four characters |
| `scopes` | text[] | no | `{}` | of `cards`, `customers`; empty: only reads |
| `daily_limit_minor` | bigint | yes | | 1…10¹²; set exactly when there is a scope (`reseller_api_keys_limit_matches_scopes`) |
| `allowed_ips` | cidr[] | no | `{}` | at most 10; empty: any address |
| `created_at` | timestamptz | no | `now()` | |
| `last_used_at`, `last_used_ip` | timestamptz, inet | yes | | at most a minute behind |
| `revoked_at`, `revoked_by` | timestamptz, uuid | yes | | off for good; FK `users`, SET NULL (NULL also when the account was deleted) |

`routevpn_app` may SELECT and INSERT, and UPDATE only `last_used_at`,
`last_used_ip`, `revoked_at` and `revoked_by`; no DELETE. Indexes:
`reseller_api_keys_reseller_idx (reseller_id, created_at DESC)`,
`reseller_api_keys_revoked_by_idx`.

### `reseller_card_orders` (new, append-only)

| Column | Type | Null | Default | Notes |
|---|---|---|---|---|
| `reseller_id` | uuid | no | | PK part 1; FK `resellers`, RESTRICT |
| `reference` | text | no | | PK part 2; 1–100 characters: the reseller's name for the order |
| `batch_id` | uuid | no | | FK `card_batches`, RESTRICT; unique |
| `created_at` | timestamptz | no | `now()` | |

`routevpn_app`: SELECT and INSERT only.

### `reseller_transactions` (changed)

`api_key_id` (uuid, nullable, FK `reseller_api_keys` RESTRICT): the key that
made the purchase; only on `subscription` and `card_batch` rows
(`reseller_transactions_api_key_purchase`).

`notifications_template_valid` gains `reseller_api_key_created`. **Down**
drops the tables and columns and deletes the notices of that template.
Test: `TestResellerAPIKeysMigration` (`migrations/`).

## 00074_reseller_api_keys_validate

File: `migrations/00074_reseller_api_keys_validate.sql` (no transaction).
Validates the constraints 00073 added to `resellers` and
`reseller_transactions`, and builds `reseller_transactions_api_idx
(reseller_id, created_at) WHERE api_key_id IS NOT NULL` `CONCURRENTLY`.
**Down** drops the index.

## 00075_app_pages

File: `migrations/00075_app_pages.sql`. Design:
[app-info.md](../modules/app-info.md#pages),
[ADR-0053](../architecture/architecture-decisions/0053-faq-privacy-and-terms-pages.md).

### `app_pages`

The FAQ, privacy policy and terms of service the apps and the website
show. One row per page, seeded without sections (not written, not served)
and never deleted: the application role may read and update the rows, not
insert or delete them.

| Column | Type | Notes |
|---|---|---|
| `page` | text | PK: `faq`, `privacy` or `terms` |
| `sections` | jsonb | default `[]`; array of `{"title": {"en", "bn"}, "text": {"en", "bn"}}` in display order, validated by the application |
| `generation` | bigint | default 1; grows by one with every change; the version the apps compare |
| `updated_at` | timestamptz | NULL until an administrator saves |
| `updated_by` | uuid | FK `users`, `ON DELETE SET NULL` |

| Constraint | Rule |
|---|---|
| `app_pages_page_valid` | one of the three names |
| `app_pages_sections_valid` | an array of at most 50 elements |
| `app_pages_sections_size` | at most 600,000 bytes as text (the application allows 256 KiB of texts; the rest is JSON) |
| `app_pages_generation_positive` | `generation >= 1` |
| `app_pages_saved_has_time` | `generation = 1 OR updated_at IS NOT NULL` |

**Down** drops the table and the texts. Tests: `TestAppPagesConstraints`,
`TestAppRolePrivileges` (`migrations/`), `TestSavePage`
(`internal/appinfo`).

## 00076_customer_wallets

File: `migrations/00076_customer_wallets.sql`. Design:
[wallet.md](../modules/wallet.md),
[ADR-0054](../architecture/architecture-decisions/0054-customer-wallet.md).
It also lets `notifications.template` be `wallet_topped_up` and
`wallet_topup_rejected` (`notifications_template_valid`, `NOT VALID`), and
extends the description of the permission `payments:write`.

### `payment_reference_key(text)`

The form payment references are compared in, so that one transfer is not
counted twice. Immutable; NULL for NULL.

1. Bangla digits become `0`–`9`, and `a`–`z` become `A`–`Z`.
2. Everything but `A`–`Z` and `0`–`9` is dropped: spaces, dashes, hidden
   characters, letters of other scripts.
3. `BKASH`, `NAGAD`, `TRXID` and `TXNID` in front are dropped, repeatedly.
4. Fewer than four characters left: NULL. Such a reference names no payment.

`billing.NormalizeReference` does the same in Go (`""` for NULL);
`TestNormalizeReferenceEqualsTheDatabase` compares them. The index
`payments_manual_reference_key_idx` on `payments` uses it, so the function
must not change without rebuilding the index.

### `wallet_settings`

Where customers send money. One seeded row (`singleton`, PK, always true);
the application role may read and update it, not insert or delete.

| Column | Type | Notes |
|---|---|---|
| `bkash_number`, `nagad_number` | text | `^01[3-9][0-9]{8}$`; NULL: the method is not on offer |
| `updated_at` | timestamptz | NULL until staff save |
| `updated_by` | uuid | FK `users`, `ON DELETE SET NULL` |

### `customer_wallets`

One row per customer with a wallet, made with the first ledger row. The
application role may update only `balance_minor`, and delete nothing.

| Column | Type | Notes |
|---|---|---|
| `user_id` | uuid | PK, FK `users` **RESTRICT** |
| `balance_minor` | bigint | 0…10¹² (`customer_wallets_balance_range`); equals the sum of the ledger rows |
| `currency` | text | `^[A-Z]{3}$`; the application uses `BDT` only |
| `created_at`, `updated_at` | timestamptz | trigger `customer_wallets_set_updated_at` |

### `wallet_topups`

Money a customer says they sent, or staff received, and what was decided.
Never deleted; the application role may update only `status`,
`reject_reason`, `decided_by` and `decided_at`.

| Column | Type | Notes |
|---|---|---|
| `id` | uuid | PK (UUIDv7) |
| `user_id` | uuid | FK `users` **RESTRICT** |
| `method` | text | `bkash`, `nagad`, `bank`, `cash` |
| `reference` | text | `^[A-Z0-9]{4,64}$` (`wallet_topups_reference_format`): the form `payment_reference_key` returns, whatever the method |
| `amount_minor`, `currency` | bigint, text | 1…10¹² |
| `status` | text | `pending` (default), `approved`, `rejected`, `cancelled` |
| `reject_reason` | text | 1…500 characters, exactly when `rejected` |
| `recorded_by` | uuid | the administrator who entered it; NULL when the customer submitted it. FK `users`, `ON DELETE SET NULL` |
| `decided_by`, `decided_at` | uuid, timestamptz | `decided_at` is set exactly when it is not pending; `decided_by` only for approved and rejected ones |
| `created_at` | timestamptz | |

Indexes:
- **`wallet_topups_reference_uq`:** UNIQUE `(reference) WHERE status IN
  ('pending', 'approved')`: one top-up at a time has a reference, whatever
  the customer and the method; a rejected or cancelled one frees it;
- `wallet_topups_user_idx`, `wallet_topups_status_idx`,
  `wallet_topups_recorded_by_idx`, `wallet_topups_decided_by_idx`.

### `customer_wallet_transactions`

The append-only ledger: `ledger_reject_change()` rejects `UPDATE`, `DELETE`
and `TRUNCATE`, and the application role has no `UPDATE` or `DELETE`.

| Column | Type | Notes |
|---|---|---|
| `id` | bigint | identity, PK; the order of the rows |
| `user_id` | uuid | FK `customer_wallets` **RESTRICT** |
| `kind` | text | `topup`, `refund` (> 0); `purchase`, `forfeit` (< 0); `adjustment` (not 0) (`customer_wallet_transactions_sign`) |
| `amount_minor` | bigint | ±10¹² |
| `balance_after` | bigint | 0…10¹² |
| `currency` | text | |
| `topup_id` | uuid | FK `wallet_topups` **RESTRICT**; exactly for `topup` |
| `payment_id` | uuid | FK `payments` **RESTRICT**; exactly for `purchase` and `refund` |
| `description` | text | 1…600 characters; staff only |
| `actor_id` | uuid | who acted; no foreign key, as in `audit_logs`. NULL: the system (a forfeit; since 00077 a `purchase` made by the automatic renewal) |
| `created_at` | timestamptz | |

Indexes: `customer_wallet_transactions_topup_uq` (a top-up is credited
once), `customer_wallet_transactions_purchase_uq` (a payment is debited
once), `customer_wallet_transactions_user_idx`,
`customer_wallet_transactions_payment_idx`,
`customer_wallet_transactions_topped_up_idx` (the summary).

**Down** deletes the notifications with the new templates and drops the
four tables, the index on `payments` and the function: the balances and
their history are lost.

## 00077_wallet_auto_renewals

File: `migrations/00077_wallet_auto_renewals.sql`. Design:
[wallet.md](../modules/wallet.md#automatic-renewal),
[ADR-0055](../architecture/architecture-decisions/0055-automatic-renewal.md).
It also lets `notifications.template` be `subscription_renewed`,
`renewal_needs_money` and `renewal_needs_agreement`
(`notifications_template_valid`, `NOT VALID`).

### `wallet_auto_renewals`

Customers who ever let their plan renew from the wallet, and what they
agreed to. Turning it off keeps the row. The application role may update
only `enabled`, `subscription_id`, `plan_id`, `agreed_minor`, `currency` and
`agreed_days`, and delete nothing.

| Column | Type | Notes |
|---|---|---|
| `user_id` | uuid | PK, FK `users` **RESTRICT** |
| `enabled` | boolean | |
| `subscription_id` | uuid | FK `subscriptions` **RESTRICT**; index `wallet_auto_renewals_subscription_idx`. The subscription it was turned on for; for any other it is off, whatever `enabled` says |
| `plan_id` | uuid | FK `plans` **RESTRICT**; index `wallet_auto_renewals_plan_idx` |
| `agreed_minor` | bigint | 1…10¹² (`wallet_auto_renewals_agreed_range`): the highest price of a term they agreed to |
| `currency` | text | `^[A-Z]{3}$`; the application uses `BDT` only |
| `agreed_days` | integer | ≥ 1 (`wallet_auto_renewals_days_range`): a shorter term needs a new agreement |
| `created_at`, `updated_at` | timestamptz | trigger `wallet_auto_renewals_set_updated_at` |

A renewal has no table of its own: it is a payment with the provider
`wallet` whose row in `customer_wallet_transactions` has no `actor_id`.

**Down** deletes the notifications with the new templates and drops the
table: every customer would have to turn it on again.

## 00078_plan_changes

File: `migrations/00078_plan_changes.sql`. Design:
[wallet.md](../modules/wallet.md#changing-the-plan),
[ADR-0056](../architecture/architecture-decisions/0056-plan-changes.md).
It adds `terms_from`, `terms_base` and `terms_first_bytes` to [`subscriptions`](#subscriptions),
lets `subscription_history.event` be `plan_changed`
(`subscription_history_event_valid`, `NOT VALID`), and extends
[`wallet_auto_renewals`](#wallet_auto_renewals) by the plan the next renewal
changes to. All three are NULL, or none is
(`wallet_auto_renewals_next_consistency`); the application role may update
them.

| Column | Type | Notes |
|---|---|---|
| `next_plan_id` | uuid | FK `plans` **RESTRICT** (`wallet_auto_renewals_next_plan_fk`); partial index `wallet_auto_renewals_next_plan_idx`. NULL: the next renewal is of the current plan. Set: it renews although `enabled` is false |
| `next_minor` | bigint | 1…10¹²: the highest price of a term of that plan they agreed to |
| `next_days` | integer | ≥ 1: the length of the term they agreed to |

Trigger `wallet_auto_renewals_off_drops_next` (BEFORE UPDATE, function of the
same name): when `enabled` goes from true to false for the same subscription
and the plan of the next renewal is not touched, the `next_*` columns become
NULL. The application clears them itself; the release before does not know
them.

**Down** drops the trigger and the columns: changes that wait are lost, and the traffic of a
changed subscription counts from its start again. History rows
`plan_changed` stay.

## 00080_reseller_ledger_time_idx

File: `migrations/00080_reseller_ledger_time_idx.sql` (no transaction).
Builds `reseller_transactions_time_idx (reseller_id, created_at)`
`CONCURRENTLY`, for the purchases of a reseller in this month and the month
before ([reseller.md](../modules/reseller.md#figures)). **Down** drops the
index.

## 00081_vpn_session_origin

File: `migrations/00081_vpn_session_origin.sql`. Where a VPN connection
comes from ([ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)).
`vpn_sessions` gets four nullable columns, NULL in every existing row:

| Column | Type | Notes |
|---|---|---|
| `first_ip` | inet | the address when the node first reported one for the session |
| `first_country` | text | its country (ISO 3166-1 alpha-2, DB-IP Lite); NULL when unknown |
| `last_ip` | inet | the latest address |
| `last_country` | text | its country; NULL when unknown |

Constraints, added `NOT VALID`: `vpn_sessions_ip_pair` (both addresses or
none), `vpn_sessions_first_country_valid` and
`vpn_sessions_last_country_valid` (two capital letters, only with the
address). Personal data: cleared by `data_retention`
`RETENTION_DEVICE_CONNECTIONS_DAYS` after the session ends, erased when the
account is deleted.

**Down** drops the columns: the recorded addresses are lost.

## 00082_vpn_session_origin_validate

File: `migrations/00082_vpn_session_origin_validate.sql` (no transaction).
Validates the three constraints of 00081 and builds
`vpn_sessions_device_origin_idx (device_id, last_handshake_at DESC) WHERE
last_ip IS NOT NULL` (the device views) and
`vpn_sessions_origin_ended_idx (ended_at) WHERE ended_at IS NOT NULL AND
first_ip IS NOT NULL` (retention) `CONCURRENTLY`. **Down** drops the
indexes.
