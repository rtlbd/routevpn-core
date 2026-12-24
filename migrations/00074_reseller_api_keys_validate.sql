-- Migration 00074: validate 00073's constraints and index the purchases
-- made with API keys (ADR-0052)
--
-- VALIDATE CONSTRAINT takes a SHARE UPDATE EXCLUSIVE lock: it reads each
-- table once while writes go on. No existing row has an API key or the API
-- turned on, so validation cannot fail.
--
-- reseller_transactions_api_idx serves the spending limits: the purchases
-- of one reseller's keys in the last 24 hours. Built CONCURRENTLY outside a
-- transaction; the DROP first makes a re-run after a failed build safe.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE resellers VALIDATE CONSTRAINT resellers_api_daily_limit_range;
ALTER TABLE resellers VALIDATE CONSTRAINT resellers_api_enabled_has_limit;
ALTER TABLE reseller_transactions VALIDATE CONSTRAINT reseller_transactions_api_key_fk;
ALTER TABLE reseller_transactions VALIDATE CONSTRAINT reseller_transactions_api_key_purchase;
DROP INDEX CONCURRENTLY IF EXISTS reseller_transactions_api_idx;
CREATE INDEX CONCURRENTLY reseller_transactions_api_idx ON reseller_transactions (reseller_id, created_at) WHERE api_key_id IS NOT NULL;

-- +goose Down
-- A validated constraint stays valid; only the index is removed.
DROP INDEX CONCURRENTLY IF EXISTS reseller_transactions_api_idx;
