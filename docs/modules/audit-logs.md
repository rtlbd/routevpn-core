# Audit Logging

- **Status:** Implemented (Phase 2). Code: `internal/audit`.
- **Purpose:** Keep an attributable, tamper-evident record of
  security-relevant actions.

## What is recorded

Each entry: `occurred_at` (µs), actor (`user` with ID, `system`, or
`anonymous`), `action` (`module.verb_object`, e.g. `admin.user_suspended`),
target (`type`, `id`), request ID, correlation ID, client IP, user agent and a
JSON `metadata` object (at most 16 KiB). Request fields come from the request
context automatically.

Phase 2 events are listed in [auth](auth.md#audit-events),
[users](users.md#audit-events) and [admin-rbac](admin-rbac.md#admin-activity-tracking).
Later phases add subscription, device, node, provisioning and payment events.

## Rules

- **Same transaction as the change.** `audit.Record(ctx, tx, event)` takes
  the caller's transaction: if the change rolls back, so does its audit entry,
  and a committed change always has one. Outcomes that must be recorded even
  though the request fails (a wrong MFA code, refresh token reuse) commit the
  audit entry before the error is returned.
- **Redaction.** Metadata keys that look sensitive (`password`, `token`,
  `secret`, `otp`, `authorization`, … — the logger's list) are replaced with
  `[REDACTED]` at any depth before storage. Callers still never pass secrets.
- **Append-only.** Triggers reject `UPDATE`, `DELETE` and `TRUNCATE` on
  `audit_logs` with SQLSTATE 42501, for every role including the owner unless
  it disables triggers. Since Phase 7 the services also connect as an
  application role with only INSERT and SELECT on `audit_logs`, so they can
  neither change rows nor disable the triggers
  ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)).
- **Verified daily.** The worker task `audit_chain_verify` checks the whole
  chain once a day, in batches of 5 000. It exports
  `routevpn_audit_chain_intact`, `routevpn_audit_chain_records` and
  `routevpn_audit_chain_verified_timestamp_seconds`. Alerts:
  `RouteVPNAuditChainBroken` (critical) and `RouteVPNAuditChainNotVerified`.
- **Hash chain.** Each row stores `prev_hash` (the previous row's `hash`, or
  32 zero bytes for the first row) and
  `hash = SHA-256(prev_hash || canonical_json(row))`, where the canonical JSON
  is a fixed-order object (`v`, `occurred_at`, `actor_type`, `actor_id`,
  `action`, `target_type`, `target_id`, `request_id`, `correlation_id`,
  `client_ip`, `user_agent`, `metadata`) and the metadata is re-encoded with
  sorted keys and exact numbers so it can be reproduced from the stored
  `jsonb`. Writers serialise on a transaction-scoped advisory lock, so the
  chain is linear even with many API instances.
- **Hash versions.** `hash_version` (migration 00069) says which canonical
  form a row's hash covers. Version 1 is the form above (every row written
  before 00069). Version 2 (every row written since) has `v: 2` and adds
  `client_country` and `client_city` after `client_ip`; it is written only
  while `AUDIT_RECORD_LOCATION=true` (default `false`, so a rollback to a
  release that knows only version 1 keeps verifying). The verifier picks
  the form by the stored version; a version-1 row that has a location, or
  an unknown version, counts as modified.
- **Client location** ([ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)). `client_country` and `client_city`
  are what Cloudflare reported for the client address; they stay NULL when
  unknown, for a request that came from one of the nodes' addresses, and
  while `AUDIT_RECORD_LOCATION` is off.
  Audit rows are kept forever, so this location stays with them, also
  after the account is deleted.

The chain makes modification, deletion and insertion detectable by anyone
who can read the table; it does not prevent a database superuser from
rewriting the whole chain. Ship verification results (and periodically the
latest hash) to a separate system if that threat matters to you.

## Verification

```sh
docker compose run --rm -T admin audit-verify
# audit log intact: 1234 entries verified
```

`audit.Verify` recomputes every hash in id order and reports the first broken
id and the reason (hash mismatch, or a `prev_hash` that does not match the
previous row). The CLI exits 1 on a broken chain. The e2e CI job runs it after
the test suite. Run it after restores and on a schedule.

Cost: one write lock per audit entry, so audit writes are serialised. At
Phase 2 volumes (authentication events) this is negligible; revisit if the
rate exceeds a few hundred writes per second.

## API

`GET /api/v1/admin/audit-logs` (permission `audit:read`): filters `actor_id`,
`action`, `target_type`, `target_id`, `from`, `to`; newest first, cursor on
`id`, page size up to 100.

## Tests

`internal/audit/audit_test.go`: chain continuity across transactions,
rollback leaves no entry, concurrent writers produce a valid chain,
redaction, verification detects modified and deleted rows (with triggers
disabled by the test), validation of events. `migrations/schema_test.go`
checks that UPDATE, DELETE and TRUNCATE are rejected.

## Not in Phase 2

- A scheduled verification task inside the worker (run the CLI from cron or
  your scheduler until then).
- Retention and archival: entries are kept indefinitely.
