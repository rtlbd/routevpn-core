# Backup and Restore

**What to back up:** PostgreSQL only. It holds all business state, including
the job queue. Valkey holds nothing that needs a backup (by design). Also
keep, separately and encrypted: `.env` and secret files, TLS material, and
the node PKI: the issuing CA certificate and key and the gateway certificate
(`${SECRETS_DIR}/pki`), plus the offline root CA key in its own offline
storage ([pki.md](pki.md)). Losing the root key means a new hierarchy and
re-enrolling every node; losing the issuing key means a new intermediate
(existing node certificates keep working until renewal).

## Logical backups (baseline)

```bash
# Daily, from the host. Output is compressed custom format.
docker compose exec -T postgres sh -c \
  'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom --compress=9' \
  > /var/backups/routevpn/routevpn-$(date -u +%Y%m%dT%H%M%SZ).dump
```

- Encrypt before off-host transfer (for example `age` or `gpg` with an
  offline key) and store in a different failure domain (object storage with
  versioning and object lock).
- Retention: 7 daily, 4 weekly, 12 monthly (adjust to legal requirements).

## Point-in-time recovery (recommended for production)

Use WAL archiving with a tool such as pgBackRest or WAL-G against object
storage, or a managed PostgreSQL service with PITR. Targets: **RPO ≤ 5 min,
RTO ≤ 1 h** (to be validated in Phase 7).

## Restore procedure

```bash
docker compose stop api worker nginx
docker compose exec -T postgres sh -c 'dropdb -U "$POSTGRES_USER" --if-exists routevpn_restore && createdb -U "$POSTGRES_USER" routevpn_restore'
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d routevpn_restore --no-owner --exit-on-error' < backup.dump
# verify: row counts, migrate version against the restored DB
# then swap: rename databases (or point DATABASE_URL at routevpn_restore)
docker compose run --rm migrate /app/migrate version
docker compose up -d --wait
```

After restoring to an earlier point in time, node state may be ahead of the
database (peers created after the backup). Phase 5's ReconcileNode jobs
converge nodes back to the database state. Run reconciliation for all nodes
right after a restore.

## Testing

Restore the latest backup into a scratch environment at least monthly, and
record the duration (RTO evidence) and the result. **Not yet performed.**
It is a Phase 7 exit criterion.
