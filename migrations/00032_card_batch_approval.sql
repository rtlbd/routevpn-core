-- Migration 00032: a second administrator approves each staff card batch
--
-- ADR-0032 (amended). A card number is a bearer token: whoever holds it can
-- activate it, and activation needs no account, so the administrator who
-- creates a staff batch (no reseller) could activate its cards for
-- themselves. A staff batch is therefore created pending: its cards can be
-- neither activated nor redeemed until another administrator with
-- cards:write approves it. The creator cannot approve their own batch.
--
-- * card_batches.approved_at / approved_by: when and by whom. A reseller's
--   batch (bought from its wallet, or issued to it by staff and paid from
--   it) is approved when it is made (approved_by NULL).
-- * Batches made before this migration count as approved when they were
--   made, so cards already sold keep working.
--
-- See docs/modules/cards.md.

-- +goose Up

ALTER TABLE card_batches
    ADD COLUMN approved_at timestamptz,
    ADD COLUMN approved_by uuid;

UPDATE card_batches SET approved_at = created_at;

ALTER TABLE card_batches
    ADD CONSTRAINT card_batches_approval_consistency CHECK (approved_at IS NOT NULL OR approved_by IS NULL),
    ADD CONSTRAINT card_batches_reseller_approved CHECK (reseller_id IS NULL OR approved_at IS NOT NULL),
    ADD CONSTRAINT card_batches_not_self_approved CHECK (approved_by IS NULL OR approved_by IS DISTINCT FROM created_by);

-- Pending batches are looked up for the approval queue.
CREATE INDEX card_batches_pending_idx ON card_batches (id) WHERE approved_at IS NULL AND removed_at IS NULL;

UPDATE permissions SET description = 'Create, approve, suspend, reactivate and remove card batches, and reset cards'
    WHERE name = 'cards:write';

-- +goose Down

UPDATE permissions SET description = 'Create, suspend, reactivate and remove card batches, and reset cards'
    WHERE name = 'cards:write';

DROP INDEX card_batches_pending_idx;

-- A pending batch would become usable without its approval: remove it.
UPDATE card_batches SET removed_at = now(), remove_reason = 'pending approval when migration 00032 was rolled back'
    WHERE approved_at IS NULL AND removed_at IS NULL;

ALTER TABLE card_batches
    DROP CONSTRAINT card_batches_not_self_approved,
    DROP CONSTRAINT card_batches_reseller_approved,
    DROP CONSTRAINT card_batches_approval_consistency,
    DROP COLUMN approved_by,
    DROP COLUMN approved_at;
