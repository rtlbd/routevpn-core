# Incident Response

The first hour of an incident, for operators. Per-alert first steps:
[monitoring.md](monitoring.md#alerts-and-first-response). Recovery from data
loss: [disaster-recovery.md](disaster-recovery.md).

## Severity

| Level | Examples | Response |
|---|---|---|
| **SEV1** | Data breach or suspected compromise; audit chain broken (`RouteVPNAuditChainBroken`); all customers unable to connect; database lost | Page on-call immediately; incident lead; status updates every 30 minutes |
| **SEV2** | One region down; payments held for review in bulk; notification delivery failing; API 5xx above 5 % | On-call within 30 minutes |
| **SEV3** | A single node unhealthy; elevated latency; one dead-letter job kind | Next working day |

## Every incident

1. **Declare it.** Give it an owner (the incident lead) and a channel.
2. **Stabilise before diagnosing.** Possible moves:
   - disable a node (`POST /api/v1/admin/nodes/{id}/disable`);
   - scale or restart a service;
   - close the edge (`docker compose stop nginx`).
3. **Preserve evidence.**
   - `docker compose logs --no-color > incident-<ts>.log`;
   - a database backup (`scripts/backup.sh`) **before** any repair;
   - the output of `admin audit-verify`.
4. **Communicate** to customers when service is affected.
5. **Afterwards:**
   - write a post-incident review: a timeline, the cause, and what changes;
   - track each follow-up as an issue.

## Suspected compromise

1. **Contain:**
   - rotate the credentials that may be exposed:
     - `POSTGRES_APP_PASSWORD` (then `migrate up` re-provisions it);
     - `VALKEY_PASSWORD`;
     - the JWT signing key;
     - `AUTH_TOTP_ENCRYPTION_KEY`, with `admin rotate-totp-key` (the API is
       stopped meanwhile; [key-rotation.md](key-rotation.md)). With the key
       *and* a copy of the database, an attacker can read TOTP secrets,
       unused card numbers and Core-held device private keys (ADR-0034):
       also have staff re-enrol 2FA, suspend the batches of unused cards,
       and have customers create a new configuration for their devices
       (rotation of the key alone does not change the device keys);
     - SMTP credentials;
   - revoke sessions (`DELETE /api/v1/admin/users/{userID}/sessions` per
     account);
   - revoke affected node certificates
     (`POST /api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke`)
     and re-enrol those nodes.
2. **Signing key exposed.** Replace the key
   ([configuration.md](configuration.md#rotating-the-jwt-signing-key)) and
   do **not** keep the exposed key's public half in
   `AUTH_JWT_PREVIOUS_PUBLIC_KEYS`. Tokens signed with it then fail.
   Revoke sessions as well: a forged token also needs a live session, so
   revocation ends any session the attacker learned.
3. **Issuing CA key exposed.** Issue a new intermediate and re-enrol every
   node ([pki.md](pki.md)).
4. **Audit log.** Verify the chain (`admin audit-verify`) and keep a copy
   off the host.
   - The application role cannot change audit rows: it has neither the
     grants nor the trigger's permission. An intact chain therefore rules
     out tampering through the services.
   - A broken chain means owner-level access; treat it as SEV1.

## Audit chain broken (`RouteVPNAuditChainBroken`)

1. Run `docker compose run --rm -T admin audit-verify`. It prints the first
   broken record and why it is broken (modified, removed or reordered).
2. Do **not** repair anything in place. Back up the database and copy the
   affected rows out for analysis.
3. Find who had owner access (`POSTGRES_USER`) at the time: database logs,
   host access logs.
4. Records after the break cannot be trusted to be complete. Compare them
   with application logs, which carry the same request IDs.

## Database lost or corrupted

Follow [disaster-recovery.md](disaster-recovery.md): restore the latest
verified backup with `scripts/restore.sh`, then reconcile every node and
re-apply revocations made after the backup.

## Contacts and on-call

Keep the rota, escalation contacts and provider support numbers (hosting,
DNS, SMTP, payment provider) outside this repository, where operators can
reach them during an outage.
