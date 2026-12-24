-- Migration 00077: automatic renewal from the wallet
--
-- ADR-0055. A customer may let their plan renew by itself: the worker buys
-- one more term with the wallet (ADR-0054) shortly before the current one
-- ends.
--
-- * wallet_auto_renewals: one row per customer who ever turned it on, with
--   what they agreed to: the subscription, the plan, the highest price and
--   the shortest term. It counts for that subscription only: once the plan
--   ended, the next one starts with it off.
--   Nothing is bought beyond that; a dearer or shorter term, or another
--   plan, needs a new agreement. A renewal itself is an ordinary payment
--   with the provider 'wallet'; its ledger row has no actor.
-- * Templates subscription_renewed, renewal_needs_money and
--   renewal_needs_agreement: the messages to the customer.
--
-- Expand only: a new table and a wider CHECK, so the previous release runs
-- against this schema unchanged (it renews nothing). See
-- docs/modules/wallet.md.

-- +goose Up

CREATE TABLE wallet_auto_renewals (
    user_id         uuid        NOT NULL,
    enabled         boolean     NOT NULL,
    subscription_id uuid        NOT NULL,
    plan_id         uuid        NOT NULL,
    agreed_minor    bigint      NOT NULL,
    currency        text        NOT NULL,
    agreed_days     integer     NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT wallet_auto_renewals_pkey PRIMARY KEY (user_id),
    CONSTRAINT wallet_auto_renewals_user_fk FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE RESTRICT,
    CONSTRAINT wallet_auto_renewals_subscription_fk FOREIGN KEY (subscription_id) REFERENCES subscriptions (id) ON DELETE RESTRICT,
    CONSTRAINT wallet_auto_renewals_plan_fk FOREIGN KEY (plan_id) REFERENCES plans (id) ON DELETE RESTRICT,
    CONSTRAINT wallet_auto_renewals_agreed_range CHECK (agreed_minor BETWEEN 1 AND 1000000000000),
    CONSTRAINT wallet_auto_renewals_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT wallet_auto_renewals_days_range CHECK (agreed_days >= 1)
);

CREATE INDEX wallet_auto_renewals_subscription_idx ON wallet_auto_renewals (subscription_id);
CREATE INDEX wallet_auto_renewals_plan_idx ON wallet_auto_renewals (plan_id);

CREATE TRIGGER wallet_auto_renewals_set_updated_at
    BEFORE UPDATE ON wallet_auto_renewals
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

COMMENT ON TABLE wallet_auto_renewals IS 'Customers who let their plan renew from the wallet, and what they agreed to (ADR-0055). Turning it off keeps the row.';
COMMENT ON COLUMN wallet_auto_renewals.subscription_id IS 'The subscription it was turned on for. For any other one it is off, whatever enabled says.';
COMMENT ON COLUMN wallet_auto_renewals.agreed_minor IS 'The highest price of one term the customer agreed to.';
COMMENT ON COLUMN wallet_auto_renewals.agreed_days IS 'The length of the term they agreed to; a shorter one needs a new agreement.';

-- Least privilege: the default privileges (00020) grant everything.
REVOKE UPDATE, DELETE ON wallet_auto_renewals FROM routevpn_app;
GRANT UPDATE (enabled, subscription_id, plan_id, agreed_minor, currency, agreed_days) ON wallet_auto_renewals TO routevpn_app;

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed', 'reseller_api_key_created',
        'wallet_topped_up', 'wallet_topup_rejected',
        'subscription_renewed', 'renewal_needs_money', 'renewal_needs_agreement'
    )) NOT VALID;

-- +goose Down

DELETE FROM notifications WHERE template IN ('subscription_renewed', 'renewal_needs_money', 'renewal_needs_agreement');
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed', 'reseller_api_key_created',
        'wallet_topped_up', 'wallet_topup_rejected'
    )) NOT VALID;

DROP TABLE wallet_auto_renewals;
