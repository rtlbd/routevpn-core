# Disaster Recovery

**Status:** procedures defined. Not yet exercised (Phase 7 exit criterion).

## Failure scenarios

| Scenario | Impact | Response |
|---|---|---|
| API container crash | Requests fail until restart | `restart: unless-stopped`. Stateless, so no data loss. |
| Worker crash mid-job | Job stalls until its lease expires | Reaper requeues it (`lease_expired`), and another worker retries. Handlers are idempotent. *Verified by `TestRunnerRecoversJobsFromCrashedWorker`.* |
| Valkey loss | Rate limiting and caches reset. API readiness fails until Valkey is back. | Restart Valkey. No data restore needed. *Verified manually: readiness 503 → recovers automatically.* |
| PostgreSQL crash | API not ready, worker cannot claim | Restart. Data durable on the volume. |
| PostgreSQL data loss or corruption | Full outage | Restore from PITR or latest dump ([backup-restore.md](backup-restore.md)), then reconcile all nodes |
| Host loss | Full control-plane outage. **Existing VPN tunnels keep working**, because nodes hold their peer config locally. | Provision a new host, restore the DB and secrets, deploy the same image digest, repoint DNS |
| VPN node loss | Users on that node disconnected | Mark the node disabled. The scheduler reassigns devices on reconnect. Re-provision affected peers. |
| CA key compromise (Phase 4+) | Node trust compromised | [certificate-management.md](../security/certificate-management.md#compromise-response) |

## Host rebuild runbook

1. Provision the host (same OS baseline), install Docker and Compose.
2. Restore `/etc/routevpn` (env, secrets, TLS) from the encrypted secret backup.
3. Pull the last known-good image digest.
4. Start `postgres` only, then restore the database.
5. `migrate version`: it must not be ahead of the image. If it is, deploy the
   matching newer image.
6. `up -d --wait`, smoke tests, DNS cutover.
7. Reconcile every node: Agents reconnecting queue it on their own (`agent_connected`); for a node that stays connected use `POST /api/v1/admin/nodes/{id}/reconcile`. Review dead jobs.

## Objectives (targets, unvalidated)

RPO ≤ 5 minutes (with WAL archiving). RTO ≤ 1 hour for host loss.
