# Incident Response

The first hour of an incident, for operators. Per-alert first steps:
[monitoring.md](monitoring.md#alerts-and-first-response). Recovery from data
loss: [disaster-recovery.md](disaster-recovery.md).

## How an incident reaches you

Alertmanager sends every alert to the operator: by e-mail to
`ALERT_EMAIL_TO` and, when that file exists, to the webhook in
`secrets/alertmanager/webhook_url`
([monitoring.md](monitoring.md#alert-delivery)). An alert with severity
`critical` is repeated every hour while it fires, the others every 12 hours.

**Nothing pages anyone.** The stack has no on-call rota, no acknowledgement
and no escalation: a mail that arrives at night waits until someone reads
it. Whoever must be woken for a `critical` alert has to arrange that
outside the stack: a paging service behind the webhook, or a phone that
rings for these mails.

Not every incident raises an alert. A compromise, a site that cannot be
reached from outside, a full disk and a dead host are noticed through
customers, a provider or a look at the host
([what is not measured](monitoring.md#what-is-not-measured)); a host or a
monitoring stack that is down is reported only by an external heartbeat
check, when one is set up ([monitoring.md](monitoring.md#heartbeat)).

## Severity

The level is the operator's decision, not a label of the alert: a
`critical` alert says "act now" and is SEV1 or SEV2 here.

| Level | Examples | Response |
|---|---|---|
| **SEV1** | Data breach or suspected compromise; audit chain broken (`RouteVPNAuditChainBroken`); all customers unable to connect; database lost | Start at once, at any hour, whoever sees it first: that person is the incident lead until someone else takes over. Status updates every 30 minutes. |
| **SEV2** | One region down; payments held for review in bulk; notification delivery failing; API 5xx above 5 % | Start within 30 minutes of seeing it. Most of these arrive as `warning` mails, which nobody is woken for. |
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
     - SMTP credentials: the worker's `SMTP_PASSWORD` in `.env` **and**
       Alertmanager's copy in `secrets/alertmanager/smtp_password`, then
       [test the delivery](monitoring.md#testing-the-delivery);
     - the URLs in `secrets/alertmanager/webhook_url` and `heartbeat_url`,
       which carry tokens: get new ones from their services;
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

The stack knows one contact: the address in `ALERT_EMAIL_TO` (and the
webhook). With more than one operator, make that a shared mailbox or a
paging service that knows the rota; who is on call, and who is asked next
when that person does not answer, is not something this repository
provides. Keep the rota, escalation contacts and provider support numbers
(hosting, DNS, SMTP, payment provider) outside this repository, where
operators can reach them during an outage. The alerts come through the
same SMTP relay as the customers' mail: when the relay is down, neither
arrives (`RouteVPNAlertNotificationsFailing` then reaches a webhook only).
