# ADR-0013: Hash-chained, append-only audit log in PostgreSQL

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Security-relevant actions (sign-ins, failures, administrative changes) must
be attributable and tamper-evident. The audit trail must be consistent with
the data it describes: an action that committed must be audited, and a
rolled-back action must not be.

## Decision

- One `audit_logs` table, written with `audit.Record(ctx, tx, event)` inside
  the transaction of the change it records.
- Triggers reject `UPDATE`, `DELETE` and `TRUNCATE` (SQLSTATE 42501).
- Each row stores `prev_hash` and `hash = SHA-256(prev_hash || canonical
  JSON of the row)`. Writers take a transaction-scoped advisory lock before
  reading the chain head, so the chain is linear across API and worker
  instances. Metadata is canonicalised (sorted keys, exact numbers) so the
  hash can be recomputed from the stored `jsonb`.
- `admin audit-verify` recomputes the chain and reports the first break.
- Sensitive metadata keys are redacted before storage.

## Consequences

- Modification, deletion or insertion of rows is detectable; consistency with
  business data comes from the shared transaction.
- Audit writes are serialised. Fine at authentication-event volumes; revisit
  (for example per-partition chains) above a few hundred writes per second.
- A database superuser can rewrite the whole chain. Exporting the head hash
  or verification results to an external system closes this gap if required.
- Database-level privilege separation arrived in Phase 7: the services'
  role has only INSERT and SELECT on the audit log
  ([ADR-0022](0022-least-privilege-database-roles.md)). The chain is
  verified daily by the worker.

## Alternatives considered

- **External log service only:** loses transactional consistency; can be
  added later as a secondary sink.
- **Per-row HMAC:** needs a key and does not detect deleted rows.
- **No chain, triggers only:** silent tampering by anyone able to disable a
  trigger.
