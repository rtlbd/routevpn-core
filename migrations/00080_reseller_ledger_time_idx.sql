-- Migration 00080: index a reseller's wallet ledger by time
--
-- GET /reseller/business sums a reseller's purchases of this month and the
-- month before. The ledger is append-only and grows for ever; with this
-- index the sums read the rows of those two months only.
--
-- Expand only. Built CONCURRENTLY outside a transaction, so purchases go on
-- meanwhile; the DROP first makes a re-run after a failed build safe.

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS reseller_transactions_time_idx;
CREATE INDEX CONCURRENTLY reseller_transactions_time_idx ON reseller_transactions (reseller_id, created_at);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS reseller_transactions_time_idx;
