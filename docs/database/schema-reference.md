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
