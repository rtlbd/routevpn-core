# Integration Testing

```bash
make test-integration
```

This starts `postgres` and `valkey` from `compose.yaml`, then runs every test
with `-race` and coverage, with:

| Variable | Value |
|---|---|
| `ROUTEVPN_TEST_DATABASE_URL` | admin URL to the compose PostgreSQL (needs `CREATE DATABASE`) |
| `ROUTEVPN_TEST_VALKEY_ADDR` / `_PASSWORD` | compose Valkey |

## Isolation

`internal/platform/database/dbtest`:

- `NewDatabase(t)` creates `routevpn_test_<random>` and drops it (`WITH (FORCE)`) in `t.Cleanup`.
- `NewMigratedPool(t)` also applies all migrations and returns a pool.

Each test therefore gets a pristine schema, so tests are independent and
parallel-safe.

## What is covered against real services

- Migrations: up, idempotent re-up, full down, re-up, status and version
  output, schema checker before and after.
- Job queue: transactional enqueue (rollback means no job), idempotency
  (including 20 concurrent enqueues → 1 row), claim ordering and filtering,
  8 concurrent claimers over 200 jobs with no double assignment, retry,
  backoff and dead transitions, lease expiry, reaping and stale-worker
  fencing, crash recovery by a replacement worker, graceful and forced
  shutdown, concurrency limit, pruning with history cascade, CHECK
  constraints.
- Process lifecycle: `api.Run` and `worker.Run` start against real
  dependencies and shut down cleanly. The worker refuses an unmigrated schema.
- Valkey: connect, ping, wrong password rejected.

## CI

All jobs run on self-hosted runners labelled `docker-runner` by default
(`runs-on: ${{ fromJSON(vars.RUNS_ON || '["self-hosted","docker-runner"]') }}`).
Set the repository variable `RUNS_ON` (a JSON array) to use other runners.
Runners need Docker, and must run one job at a time because jobs publish
fixed host ports (5432, 6379, 8080).

The `test` job uses service containers `postgres:17.12-alpine` and
`valkey/valkey:8.1.12-alpine`.
