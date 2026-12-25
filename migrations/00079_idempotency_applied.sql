-- Migration 00079: what a request with an Idempotency-Key did
--
-- idempotency_keys.applied_at is set by the operation itself, in the
-- transaction that moves the money or adds the time (ADR-0057). Until now a
-- request that ended with an error of the server released its key, also when
-- the error was a connection lost while the database committed: the retry then
-- charged a second time. Now a key whose operation committed is kept.
--
-- Expand only: a nullable column without a default, so no table rewrite. The
-- previous release ignores it. The table is written by the API only and its
-- rows live for 24 hours. See docs/database/schema-reference.md.

-- +goose Up

ALTER TABLE idempotency_keys ADD COLUMN applied_at timestamptz;

COMMENT ON COLUMN idempotency_keys.applied_at IS 'Set in the transaction of the operation itself (ADR-0057): it was carried out, whatever the client was told. NULL: not carried out, or an operation that does not say so.';

-- +goose Down

ALTER TABLE idempotency_keys DROP COLUMN IF EXISTS applied_at;
