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
