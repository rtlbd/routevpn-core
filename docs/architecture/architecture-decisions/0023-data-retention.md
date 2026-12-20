# ADR-0023: Data retention by periodic, batched pruning

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Several tables grow with every report, session or event, but their detail
loses value after a while:
- the usage ledger;
- notifications;
- verified webhook events;
- ended VPN sessions;
- peer events.

Other tables must be kept: the audit log, the money ledgers, invoices,
payments and subscription history. The usage ledger is append-only and
the application role may not delete from it
([ADR-0022](0022-least-privilege-database-roles.md)).

## Decision

1. **The `data_retention` task.** A worker task runs hourly, holding the
   periodic advisory lock so only one instance runs it. It deletes rows
   older than a window, in batches of 5 000 (at most 200 batches per
   table and run), with the cutoff taken from the database clock.

   | Table | What is deleted | Default (`RETENTION_*_DAYS`) | Minimum |
   |---|---|---|---|
   | `usage_ledger` | samples older than the window | 400 | 90 |
   | `notifications` | sent, failed or skipped (never pending) | 90 | 7 |
   | `payment_events` | processed events | 30 | 7 |
   | `vpn_sessions` | ended sessions | 180 | 7 |
   | `vpn_peer_events` | all | 180 | 7 |
   | `vpn_node_changes` | the node change log (ADR-0048), except sealed changes a node in contact within the window has not stored and pending changes of sync nodes; a sealed change older than four windows goes whatever the node | 7 | 1 (maximum 3650; 0 is refused) |

   `0` keeps a table forever, except `vpn_node_changes`, whose window is
   also ADR-0048's active-node window and must be finite.
2. **The roll-up is kept forever.** `usage_daily` and `usage_terms`, the
   per-day and per-term totals, are never pruned. Pruning the ledger
   removes only per-sample detail.
3. **A guarded ledger prune.**
   - Only `prune_usage_ledger(cutoff, max_rows)` deletes usage-ledger rows.
     It is a SECURITY DEFINER function owned by the migration owner, with a
     fixed `search_path`. It refuses a cutoff less than 90 days ago, and
     sets a transaction-local flag.
   - The table's trigger (`usage_ledger_guard`) allows a DELETE only when
     that flag is on **and** the row is older than 90 days. UPDATE and
     TRUNCATE are always refused.
   - The application role may EXECUTE the function, but has no DELETE
     privilege on the table.
4. **Never pruned:** the audit log, subscription history, `transactions`,
   `invoice_lines`, `reseller_transactions`, invoices, payments, and the
   usage totals. Jobs, tokens, idempotency keys, heartbeats and agent
   commands keep their existing prunes.

## Consequences

- **Bounded growth.** Table growth is bounded by the windows. Deletes are
  small and index-backed, with an index on each table's time column
  (migration 00021).
- **Late webhook redeliveries.** A provider redelivering an event older
  than the window is stored as a new event and processed again. The payment
  is already settled, so this is harmless (`already_processed`). Its job is
  keyed on the stored event row, not the provider's event ID. The Phase 7
  review found that, with the provider's ID as the key, the old job (kept
  for `WORKER_JOB_RETENTION`, 30 days) collided with the new one and failed
  every redelivery with a 500 (`TestCheckoutWebhookAndFulfilment`).
- **Late usage reports.** A report for a peer whose old ledger rows are
  gone is unaffected: deltas use `usage_counters`, which is not pruned.
- **Partitioning** is unnecessary at current volumes, and remains the next
  step for very large fleets.

## Alternatives considered

- **Table partitioning with dropped partitions.** Rejected for now: a
  larger migration and more operational complexity, for volumes not yet
  seen.
- **Deleting as the owner from a separate cron job.** Rejected: it needs
  owner credentials outside migrations.
