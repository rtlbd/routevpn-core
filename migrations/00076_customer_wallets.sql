-- Migration 00076: prepaid wallets for customers
--
-- ADR-0054. A customer keeps a balance and buys plan terms with it. Money
-- enters as a top-up: the customer sends it to the bKash or Nagad number
-- of wallet_settings and submits the transaction ID, and staff approve it
-- once they see the money; or staff record a top-up themselves.
--
-- * wallet_settings: one row, the numbers customers send money to. Without
--   a number customers cannot submit top-ups, so the feature is off until
--   staff set one.
-- * customer_wallets: one row per customer with a wallet, made with the
--   first ledger row. The balance never goes below zero.
-- * wallet_topups: requests and their decision. A transaction ID belongs
--   to one payment, so one pending or approved top-up at a time has it,
--   whoever submitted it and with whichever method.
-- * payment_reference_key(): the form references are compared in, so that
--   money recorded as a manual payment is not added to a wallet again,
--   however the reference was typed. payments gets an index over it (a
--   plain CREATE INDEX: the table is small, staff enter manual payments by
--   hand, and no provider is connected).
-- * customer_wallet_transactions: the append-only ledger, with the balance
--   after every row. A purchase and its refund name the payment
--   (payments.provider = 'wallet').
-- * The description of payments:write names what it now also covers.
-- * Templates wallet_topped_up and wallet_topup_rejected: the messages to
--   the customer.
--
-- Expand only: new tables and a wider CHECK, so the previous release runs
-- against this schema unchanged. See docs/modules/wallet.md.

-- +goose Up

-- Capital letters and digits only: 'TrxID: 9kd3-xy71 qa' and '9KD3XY71QA'
-- are the same payment. Bangla digits count as digits. NULL with fewer
-- than four characters left: too short to say which payment it is.
-- billing.NormalizeReference does the same in Go; a test compares them.
CREATE FUNCTION payment_reference_key(ref text) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN (
        SELECT CASE WHEN length(k) >= 4 THEN k END
        FROM (SELECT regexp_replace(
            regexp_replace(upper(translate(ref, '০১২৩৪৫৬৭৮৯', '0123456789') COLLATE "C"), '[^A-Z0-9]', '', 'g'),
            '^(BKASH|NAGAD|TRXID|TXNID)+', '') AS k) AS s
    );

CREATE INDEX payments_manual_reference_key_idx ON payments (payment_reference_key(provider_ref)) WHERE provider = 'manual';

CREATE TABLE wallet_settings (
    singleton    boolean     NOT NULL DEFAULT true,
    bkash_number text,
    nagad_number text,
    updated_at   timestamptz,
    updated_by   uuid,

    CONSTRAINT wallet_settings_pkey PRIMARY KEY (singleton),
    CONSTRAINT wallet_settings_updated_by_fk FOREIGN KEY (updated_by) REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT wallet_settings_one_row CHECK (singleton),
    CONSTRAINT wallet_settings_bkash_format CHECK (bkash_number ~ '^01[3-9][0-9]{8}$'),
    CONSTRAINT wallet_settings_nagad_format CHECK (nagad_number ~ '^01[3-9][0-9]{8}$')
);

COMMENT ON TABLE wallet_settings IS 'Where customers send money for top-ups (ADR-0054). One seeded row, never deleted.';
COMMENT ON COLUMN wallet_settings.bkash_number IS 'NULL: bKash is not offered.';
COMMENT ON COLUMN wallet_settings.nagad_number IS 'NULL: Nagad is not offered.';

INSERT INTO wallet_settings DEFAULT VALUES;

CREATE TABLE customer_wallets (
    user_id       uuid        NOT NULL,
    balance_minor bigint      NOT NULL DEFAULT 0,
    currency      text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT customer_wallets_pkey PRIMARY KEY (user_id),
    CONSTRAINT customer_wallets_user_fk FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE RESTRICT,
    CONSTRAINT customer_wallets_balance_range CHECK (balance_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT customer_wallets_currency_format CHECK (currency ~ '^[A-Z]{3}$')
);

CREATE TRIGGER customer_wallets_set_updated_at
    BEFORE UPDATE ON customer_wallets
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

COMMENT ON TABLE customer_wallets IS 'Prepaid balance of a customer (ADR-0054); equals the sum of its customer_wallet_transactions rows.';

CREATE TABLE wallet_topups (
    id            uuid        NOT NULL,
    user_id       uuid        NOT NULL,
    method        text        NOT NULL,
    reference     text        NOT NULL,
    amount_minor  bigint      NOT NULL,
    currency      text        NOT NULL,
    status        text        NOT NULL DEFAULT 'pending',
    reject_reason text,
    recorded_by   uuid,
    decided_by    uuid,
    decided_at    timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT wallet_topups_pkey PRIMARY KEY (id),
    CONSTRAINT wallet_topups_user_fk FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE RESTRICT,
    CONSTRAINT wallet_topups_recorded_by_fk FOREIGN KEY (recorded_by) REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT wallet_topups_decided_by_fk FOREIGN KEY (decided_by) REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT wallet_topups_method_valid CHECK (method IN ('bkash', 'nagad', 'bank', 'cash')),
    -- As payment_reference_key returns it, so the same ID typed
    -- differently is the same.
    CONSTRAINT wallet_topups_reference_format CHECK (reference ~ '^[A-Z0-9]{4,64}$'),
    CONSTRAINT wallet_topups_amount_range CHECK (amount_minor BETWEEN 1 AND 1000000000000),
    CONSTRAINT wallet_topups_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT wallet_topups_status_valid CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    CONSTRAINT wallet_topups_decided_consistency CHECK ((status = 'pending') = (decided_at IS NULL)),
    CONSTRAINT wallet_topups_decided_by_consistency CHECK (decided_by IS NULL OR status IN ('approved', 'rejected')),
    CONSTRAINT wallet_topups_reason_consistency CHECK ((status = 'rejected') = (reject_reason IS NOT NULL)),
    CONSTRAINT wallet_topups_reason_length CHECK (reject_reason IS NULL OR char_length(reject_reason) BETWEEN 1 AND 500)
);

CREATE UNIQUE INDEX wallet_topups_reference_uq ON wallet_topups (reference) WHERE status IN ('pending', 'approved');
CREATE INDEX wallet_topups_user_idx ON wallet_topups (user_id, id DESC);
CREATE INDEX wallet_topups_status_idx ON wallet_topups (status, id DESC);
CREATE INDEX wallet_topups_recorded_by_idx ON wallet_topups (recorded_by) WHERE recorded_by IS NOT NULL;
CREATE INDEX wallet_topups_decided_by_idx ON wallet_topups (decided_by) WHERE decided_by IS NOT NULL;

COMMENT ON TABLE wallet_topups IS 'Money a customer says they sent, or staff received, for a wallet, and what was decided (ADR-0054). Never deleted.';
COMMENT ON COLUMN wallet_topups.reference IS 'The transaction ID of the payment (TrxID), or a receipt number for cash; capital letters and digits only.';
COMMENT ON COLUMN wallet_topups.recorded_by IS 'The administrator who entered the top-up; NULL when the customer submitted it.';

CREATE TABLE customer_wallet_transactions (
    id            bigint      GENERATED ALWAYS AS IDENTITY,
    user_id       uuid        NOT NULL,
    kind          text        NOT NULL,
    amount_minor  bigint      NOT NULL,
    balance_after bigint      NOT NULL,
    currency      text        NOT NULL,
    topup_id      uuid,
    payment_id    uuid,
    description   text        NOT NULL,
    -- No foreign key, as in audit_logs and transactions.
    actor_id      uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT customer_wallet_transactions_pkey PRIMARY KEY (id),
    CONSTRAINT customer_wallet_transactions_wallet_fk FOREIGN KEY (user_id) REFERENCES customer_wallets (user_id) ON DELETE RESTRICT,
    CONSTRAINT customer_wallet_transactions_topup_fk FOREIGN KEY (topup_id) REFERENCES wallet_topups (id) ON DELETE RESTRICT,
    CONSTRAINT customer_wallet_transactions_payment_fk FOREIGN KEY (payment_id) REFERENCES payments (id) ON DELETE RESTRICT,
    CONSTRAINT customer_wallet_transactions_kind_valid CHECK (kind IN ('topup', 'purchase', 'refund', 'adjustment', 'forfeit')),
    CONSTRAINT customer_wallet_transactions_sign CHECK (
        (kind IN ('topup', 'refund') AND amount_minor > 0)
        OR (kind IN ('purchase', 'forfeit') AND amount_minor < 0)
        OR (kind = 'adjustment' AND amount_minor <> 0)),
    CONSTRAINT customer_wallet_transactions_amount_range CHECK (amount_minor BETWEEN -1000000000000 AND 1000000000000),
    CONSTRAINT customer_wallet_transactions_balance_range CHECK (balance_after BETWEEN 0 AND 1000000000000),
    CONSTRAINT customer_wallet_transactions_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT customer_wallet_transactions_topup_consistency CHECK ((kind = 'topup') = (topup_id IS NOT NULL)),
    CONSTRAINT customer_wallet_transactions_payment_consistency CHECK ((kind IN ('purchase', 'refund')) = (payment_id IS NOT NULL)),
    CONSTRAINT customer_wallet_transactions_description_length CHECK (char_length(description) BETWEEN 1 AND 600)
);

CREATE INDEX customer_wallet_transactions_user_idx ON customer_wallet_transactions (user_id, id DESC);
CREATE INDEX customer_wallet_transactions_payment_idx ON customer_wallet_transactions (payment_id) WHERE payment_id IS NOT NULL;
CREATE INDEX customer_wallet_transactions_topped_up_idx ON customer_wallet_transactions (created_at) WHERE kind = 'topup';
-- A top-up is credited once, and a payment debited once.
CREATE UNIQUE INDEX customer_wallet_transactions_topup_uq ON customer_wallet_transactions (topup_id) WHERE topup_id IS NOT NULL;
CREATE UNIQUE INDEX customer_wallet_transactions_purchase_uq ON customer_wallet_transactions (payment_id) WHERE kind = 'purchase';

CREATE TRIGGER customer_wallet_transactions_no_update_delete
    BEFORE UPDATE OR DELETE ON customer_wallet_transactions
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER customer_wallet_transactions_no_truncate
    BEFORE TRUNCATE ON customer_wallet_transactions
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_reject_change();

COMMENT ON TABLE customer_wallet_transactions IS 'Append-only ledger of the customers'' wallets (ADR-0054). A correction is a new row.';
COMMENT ON COLUMN customer_wallet_transactions.kind IS 'topup, purchase (a plan term), refund (of a purchase), adjustment (by staff), forfeit (the balance left when the account was deleted).';

-- Least privilege: the default privileges (00020) grant everything.
REVOKE INSERT, DELETE ON wallet_settings FROM routevpn_app;
REVOKE DELETE ON customer_wallets FROM routevpn_app;
REVOKE UPDATE ON customer_wallets FROM routevpn_app;
GRANT UPDATE (balance_minor) ON customer_wallets TO routevpn_app;
REVOKE UPDATE, DELETE ON wallet_topups FROM routevpn_app;
GRANT UPDATE (status, reject_reason, decided_by, decided_at) ON wallet_topups TO routevpn_app;
REVOKE UPDATE, DELETE ON customer_wallet_transactions FROM routevpn_app;

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed', 'reseller_api_key_created',
        'wallet_topped_up', 'wallet_topup_rejected'
    )) NOT VALID;

UPDATE permissions SET description = 'Record manual payments, approve payments held for review, top up and correct customers'' wallets, and set the numbers customers send money to'
WHERE name = 'payments:write';

-- +goose Down

UPDATE permissions SET description = 'Record manual payments and approve payments held for review' WHERE name = 'payments:write';

DELETE FROM notifications WHERE template IN ('wallet_topped_up', 'wallet_topup_rejected');
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed', 'reseller_api_key_created'
    )) NOT VALID;

DROP TABLE customer_wallet_transactions;
DROP TABLE wallet_topups;
DROP TABLE customer_wallets;
DROP TABLE wallet_settings;
DROP INDEX payments_manual_reference_key_idx;
DROP FUNCTION payment_reference_key(text);
