# Disaster Recovery

**Status:** procedures defined and drilled on one host.
- **Host-loss restore** (logical), drilled in Phase 7: 28.6 s, then 31 s
  with the final scripts ([backup-restore.md](backup-restore.md#testing)).
- **Point-in-time recovery**, drilled in Phase 8: 28 s, and 35 s inside the
  HA topology.
- **Database and Valkey failover, and the loss of an application replica**,
  drilled in Phase 8 with the HA overlay
  ([high-availability.md](high-availability.md#drill-results)).
- Design: [high-availability.md](../architecture/high-availability.md).

## Failure scenarios

| Scenario | Impact | Response |
|---|---|---|
| API container crash | Requests fail until restart | `restart: unless-stopped`. Stateless, so no data loss. |
| Worker crash mid-job | Job stalls until its lease expires | Reaper requeues it (`lease_expired`), and another worker retries. Handlers are idempotent. *Verified by `TestRunnerRecoversJobsFromCrashedWorker`.* |
| Valkey loss | Rate limiting and caches reset. API readiness fails until Valkey is back. | Restart Valkey. No data restore needed. *Verified manually: readiness 503 → recovers automatically.* |
| PostgreSQL crash | API not ready (`503`), worker cannot claim | Single instance: restart; data is durable on the volume. HA overlay: `scripts/ha-failover.sh`, then `scripts/ha-rebuild-standby.sh <old primary>` ([high-availability.md](high-availability.md#postgresql-failover)). |
| PostgreSQL data loss or corruption (a bad migration, a mistaken `DELETE`) | Full outage, or wrong data | `scripts/pitr-restore.sh --target-time` just before the damage ([backup-restore.md](backup-restore.md#point-in-time-recovery)), or the latest dump; then reconcile all nodes |
| Host loss | Full control-plane outage. **Existing VPN tunnels keep working**, because nodes hold their peer config locally. | Provision a new host, restore the DB and secrets, deploy the same image digest, repoint DNS |
| VPN node loss | Users on that node disconnected | Mark the node disabled. The scheduler reassigns devices on reconnect. Re-provision affected peers. |
| CA key compromise (Phase 4+) | Node trust compromised | [certificate-management.md](../security/certificate-management.md#compromise-response) |

## Host rebuild runbook

1. Provision the host (same OS baseline), install Docker and Compose.
2. Restore `/etc/routevpn` (env, secrets, TLS) from the encrypted secret backup.
3. Pull the last known-good image digest.
4. Restore the database from the off-host copies
   ([backup-restore.md](backup-restore.md#restoring-from-the-off-host-copies)):
   - point in time (preferred), **before starting PostgreSQL**:
     `scripts/offsite-fetch.sh pitr`, then
     `scripts/pitr-restore.sh --latest --yes`;
   - or a logical dump: `scripts/offsite-fetch.sh logical <name>`, start
     `postgres` and `valkey` only (`compose up -d --wait postgres valkey`),
     then `scripts/restore.sh <backup> --yes`.

   Both recreate what they need, verify the audit chain and start the
   stack.
5. `migrate version`: it must not be ahead of the image. If it is, deploy the
   matching newer image.
6. `up -d --wait`, smoke tests, DNS cutover.
7. Reconcile every node: Agents reconnecting queue it on their own (`agent_connected`); for a node that stays connected use `POST /api/v1/admin/nodes/{id}/reconcile`. Review dead jobs.

## Objectives

- **RTO ≤ 1 hour** for host loss. The restore itself took 28.6 s and 31 s in
  the two drills; provisioning a host and restoring secrets add to that.
- **RPO ≤ 5 minutes** (`archive_timeout`) since Phase 8, as long as the WAL
  archive survives. The archive is on the database host: for a host loss
  the RPO is about **10 minutes** with the off-host WAL copy
  (`scripts/offsite-copy.sh wal` every 5 minutes,
  [backup-restore.md](backup-restore.md#off-host-copies)). Without it, a
  host loss falls back to the newest off-host logical backup.
