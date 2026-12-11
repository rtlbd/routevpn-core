-- Migration 00030: scratch cards replace vouchers; the card manager
--
-- ADR-0032. The legacy 26-character vouchers are removed: scratch cards
-- (12 digits, ADR-0031) are the only prepaid codes.
--
-- * voucher_batches and vouchers become card_batches and cards.
-- * Legacy voucher batches are removed (soft: removed_at), so their codes
--   stop working while redemption, subscription and wallet records stay.
-- * Batches have a name, no expiry, and can be suspended (unused cards
--   cannot be activated until the batch is reactivated) or removed (soft
--   deletion; not reversible from the API). A batch revoked before this
--   migration becomes suspended, and its unused cards available again, so
--   an administrator can reactivate it.
-- * Up to 10 000 cards per batch.
-- * Names that said "voucher" now say "card": the subscription source, the
--   notification template, the permissions and the wallet transaction kind
--   (rows written before keep 'voucher_batch': that ledger is append-only).
--
-- See docs/modules/cards.md.

-- +goose Up

ALTER TABLE voucher_batches RENAME TO card_batches;
ALTER TABLE vouchers RENAME TO cards;
ALTER INDEX vouchers_pkey RENAME TO cards_pkey;
ALTER INDEX voucher_batches_pkey RENAME TO card_batches_pkey;
ALTER INDEX vouchers_code_hash_uq RENAME TO cards_code_hash_uq;
ALTER INDEX vouchers_batch_idx RENAME TO cards_batch_idx;
ALTER INDEX vouchers_redeemed_by_idx RENAME TO cards_redeemed_by_idx;
ALTER INDEX vouchers_subscription_idx RENAME TO cards_subscription_idx;
ALTER INDEX voucher_batches_list_idx RENAME TO card_batches_list_idx;
ALTER INDEX voucher_batches_reseller_idx RENAME TO card_batches_reseller_idx;
ALTER INDEX voucher_batches_plan_idx RENAME TO card_batches_plan_idx;
ALTER INDEX voucher_batches_created_by_idx RENAME TO card_batches_created_by_idx;

ALTER TABLE card_batches
    ADD COLUMN name           text,
    ADD COLUMN suspended_at   timestamptz,
    ADD COLUMN suspended_by   uuid,
    ADD COLUMN suspend_reason text,
    ADD COLUMN removed_at     timestamptz,
    ADD COLUMN removed_by     uuid,
    ADD COLUMN remove_reason  text;

-- Cards do not expire with their batch; legacy batches keep their date.
ALTER TABLE card_batches ALTER COLUMN expires_at DROP NOT NULL;

UPDATE card_batches SET name = left(COALESCE(note,
    CASE WHEN kind = 'voucher' THEN 'Legacy vouchers ' ELSE 'Cards ' END || to_char(created_at, 'YYYY-MM-DD')), 100);
UPDATE card_batches SET removed_at = now(), remove_reason = 'legacy voucher system removed (migration 00030)'
    WHERE kind = 'voucher';
UPDATE card_batches SET suspended_at = revoked_at, suspend_reason = 'revoked before migration 00030'
    WHERE kind = 'card' AND revoked_at IS NOT NULL;
-- Cards do not expire with their batch: card batches made under 00029
-- lose the expiry they had to have then.
UPDATE card_batches SET expires_at = NULL WHERE kind = 'card';
UPDATE cards c SET status = 'available', revoked_at = NULL
    FROM card_batches b WHERE b.id = c.batch_id AND b.kind = 'card' AND c.status = 'revoked';

ALTER TABLE card_batches
    DROP COLUMN kind,
    DROP COLUMN note,
    DROP COLUMN revoked_at,
    DROP CONSTRAINT voucher_batches_count_range,
    DROP CONSTRAINT voucher_batches_expiry_valid,
    ALTER COLUMN name SET NOT NULL,
    ADD CONSTRAINT card_batches_count_range CHECK (count BETWEEN 1 AND 10000),
    ADD CONSTRAINT card_batches_name_valid CHECK (length(name) BETWEEN 1 AND 100 AND name = btrim(name)),
    ADD CONSTRAINT card_batches_suspension_consistency CHECK (
        (suspended_at IS NULL) = (suspend_reason IS NULL) AND (suspended_at IS NOT NULL OR suspended_by IS NULL)
    ),
    ADD CONSTRAINT card_batches_removal_consistency CHECK (
        (removed_at IS NULL) = (remove_reason IS NULL) AND (removed_at IS NOT NULL OR removed_by IS NULL)
    ),
    ADD CONSTRAINT card_batches_reason_length CHECK (
        (suspend_reason IS NULL OR length(suspend_reason) BETWEEN 1 AND 500)
        AND (remove_reason IS NULL OR length(remove_reason) BETWEEN 1 AND 500)
    );

-- Lists hide removed batches; support looks cards up by their last digits.
CREATE INDEX card_batches_live_idx ON card_batches (id DESC) WHERE removed_at IS NULL;
CREATE INDEX cards_hint_idx ON cards (code_hint);

-- Wallet ledger (append-only): new purchases are 'card_batch'.
ALTER TABLE reseller_transactions RENAME COLUMN voucher_batch_id TO card_batch_id;
ALTER INDEX reseller_transactions_batch_idx RENAME TO reseller_transactions_card_batch_idx;
ALTER TABLE reseller_transactions
    DROP CONSTRAINT reseller_transactions_kind_valid,
    DROP CONSTRAINT reseller_transactions_sign,
    DROP CONSTRAINT reseller_transactions_purchase_consistency,
    DROP CONSTRAINT reseller_transactions_quantity_range,
    ADD CONSTRAINT reseller_transactions_kind_valid CHECK (kind IN ('credit', 'adjustment', 'subscription', 'card_batch', 'voucher_batch')),
    ADD CONSTRAINT reseller_transactions_sign CHECK (
        (kind = 'credit' AND amount_minor > 0)
        OR (kind = 'adjustment' AND amount_minor <> 0)
        OR (kind IN ('subscription', 'card_batch', 'voucher_batch') AND amount_minor <= 0)
    ),
    ADD CONSTRAINT reseller_transactions_purchase_consistency CHECK (
        (kind IN ('subscription', 'card_batch', 'voucher_batch')) = (plan_id IS NOT NULL AND quantity IS NOT NULL AND unit_wholesale_minor IS NOT NULL)
        AND (kind <> 'subscription' OR (subscription_id IS NOT NULL AND customer_id IS NOT NULL))
        AND (kind NOT IN ('card_batch', 'voucher_batch') OR card_batch_id IS NOT NULL)
        AND (kind IN ('subscription', 'card_batch', 'voucher_batch') OR (subscription_id IS NULL AND customer_id IS NULL AND card_batch_id IS NULL))
    ),
    ADD CONSTRAINT reseller_transactions_quantity_range CHECK (quantity IS NULL OR quantity BETWEEN 1 AND 10000);

ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_source_valid;
UPDATE subscriptions SET source = 'card' WHERE source = 'voucher';
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_source_valid CHECK (source IN ('admin', 'payment', 'card', 'reseller'));

ALTER TABLE notifications DROP CONSTRAINT notifications_template_valid;
UPDATE notifications SET template = 'card_redeemed' WHERE template = 'voucher_redeemed';
ALTER TABLE notifications ADD CONSTRAINT notifications_template_valid CHECK (template IN (
    'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
    'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
    'new_sign_in', 'refresh_token_reused'
));

INSERT INTO permissions (name, description) VALUES
    ('cards:read',  'View scratch card batches, cards and their statistics'),
    ('cards:write', 'Create, suspend, reactivate and remove card batches, and reset cards');
UPDATE role_permissions SET permission = 'cards:read' WHERE permission = 'vouchers:read';
UPDATE role_permissions SET permission = 'cards:write' WHERE permission = 'vouchers:write';
DELETE FROM permissions WHERE name IN ('vouchers:read', 'vouchers:write');

-- +goose Down

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM reseller_transactions WHERE kind = 'card_batch') THEN
        RAISE EXCEPTION 'migration 00030: card batch purchases exist in the append-only wallet ledger; cannot roll back';
    END IF;
END
$$;
-- +goose StatementEnd

INSERT INTO permissions (name, description) VALUES
    ('vouchers:read',  'View voucher batches and voucher status'),
    ('vouchers:write', 'Create and revoke voucher batches');
UPDATE role_permissions SET permission = 'vouchers:read' WHERE permission = 'cards:read';
UPDATE role_permissions SET permission = 'vouchers:write' WHERE permission = 'cards:write';
DELETE FROM permissions WHERE name IN ('cards:read', 'cards:write');

ALTER TABLE notifications DROP CONSTRAINT notifications_template_valid;
UPDATE notifications SET template = 'voucher_redeemed' WHERE template = 'card_redeemed';
ALTER TABLE notifications ADD CONSTRAINT notifications_template_valid CHECK (template IN (
    'subscription_expiring', 'payment_receipt', 'payment_refunded', 'voucher_redeemed',
    'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
    'new_sign_in', 'refresh_token_reused'
));

ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_source_valid;
UPDATE subscriptions SET source = 'voucher' WHERE source = 'card';
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_source_valid CHECK (source IN ('admin', 'payment', 'voucher', 'reseller'));

ALTER TABLE reseller_transactions
    DROP CONSTRAINT reseller_transactions_kind_valid,
    DROP CONSTRAINT reseller_transactions_sign,
    DROP CONSTRAINT reseller_transactions_purchase_consistency,
    DROP CONSTRAINT reseller_transactions_quantity_range;
ALTER INDEX reseller_transactions_card_batch_idx RENAME TO reseller_transactions_batch_idx;
ALTER TABLE reseller_transactions RENAME COLUMN card_batch_id TO voucher_batch_id;
ALTER TABLE reseller_transactions
    ADD CONSTRAINT reseller_transactions_kind_valid CHECK (kind IN ('credit', 'adjustment', 'subscription', 'voucher_batch')),
    ADD CONSTRAINT reseller_transactions_sign CHECK (
        (kind = 'credit' AND amount_minor > 0)
        OR (kind = 'adjustment' AND amount_minor <> 0)
        OR (kind IN ('subscription', 'voucher_batch') AND amount_minor <= 0)
    ),
    ADD CONSTRAINT reseller_transactions_purchase_consistency CHECK (
        (kind IN ('subscription', 'voucher_batch')) = (plan_id IS NOT NULL AND quantity IS NOT NULL AND unit_wholesale_minor IS NOT NULL)
        AND (kind <> 'subscription' OR (subscription_id IS NOT NULL AND customer_id IS NOT NULL))
        AND (kind <> 'voucher_batch' OR voucher_batch_id IS NOT NULL)
        AND (kind IN ('subscription', 'voucher_batch') OR (subscription_id IS NULL AND customer_id IS NULL AND voucher_batch_id IS NULL))
    ),
    ADD CONSTRAINT reseller_transactions_quantity_range CHECK (quantity IS NULL OR quantity BETWEEN 1 AND 1000);

DROP INDEX cards_hint_idx;
DROP INDEX card_batches_live_idx;

-- Batches of more than 1000 cannot go back; suspended batches become
-- revoked, removed ones revoked legacy voucher batches.
ALTER TABLE card_batches
    DROP CONSTRAINT card_batches_reason_length,
    DROP CONSTRAINT card_batches_removal_consistency,
    DROP CONSTRAINT card_batches_suspension_consistency,
    DROP CONSTRAINT card_batches_name_valid,
    DROP CONSTRAINT card_batches_count_range,
    ADD COLUMN kind text NOT NULL DEFAULT 'card',
    ADD COLUMN note text,
    ADD COLUMN revoked_at timestamptz;
UPDATE card_batches SET kind = 'voucher' WHERE remove_reason = 'legacy voucher system removed (migration 00030)';
UPDATE card_batches SET note = name, revoked_at = COALESCE(removed_at, suspended_at),
    expires_at = COALESCE(expires_at, greatest(created_at + interval '5 years', now() + interval '1 hour'));
UPDATE cards c SET status = 'revoked', revoked_at = b.revoked_at
    FROM card_batches b WHERE b.id = c.batch_id AND b.revoked_at IS NOT NULL AND c.status = 'available';
ALTER TABLE card_batches
    DROP COLUMN name,
    DROP COLUMN suspended_at,
    DROP COLUMN suspended_by,
    DROP COLUMN suspend_reason,
    DROP COLUMN removed_at,
    DROP COLUMN removed_by,
    DROP COLUMN remove_reason,
    ALTER COLUMN expires_at SET NOT NULL,
    ADD CONSTRAINT voucher_batches_kind_valid CHECK (kind IN ('voucher', 'card')),
    ADD CONSTRAINT voucher_batches_count_range CHECK (count BETWEEN 1 AND 1000),
    ADD CONSTRAINT voucher_batches_expiry_valid CHECK (expires_at > created_at),
    ADD CONSTRAINT voucher_batches_note_length CHECK (note IS NULL OR length(note) BETWEEN 1 AND 500);

ALTER INDEX card_batches_created_by_idx RENAME TO voucher_batches_created_by_idx;
ALTER INDEX card_batches_plan_idx RENAME TO voucher_batches_plan_idx;
ALTER INDEX card_batches_reseller_idx RENAME TO voucher_batches_reseller_idx;
ALTER INDEX card_batches_list_idx RENAME TO voucher_batches_list_idx;
ALTER INDEX cards_subscription_idx RENAME TO vouchers_subscription_idx;
ALTER INDEX cards_redeemed_by_idx RENAME TO vouchers_redeemed_by_idx;
ALTER INDEX cards_batch_idx RENAME TO vouchers_batch_idx;
ALTER INDEX cards_code_hash_uq RENAME TO vouchers_code_hash_uq;
ALTER INDEX card_batches_pkey RENAME TO voucher_batches_pkey;
ALTER INDEX cards_pkey RENAME TO vouchers_pkey;
ALTER TABLE cards RENAME TO vouchers;
ALTER TABLE card_batches RENAME TO voucher_batches;
