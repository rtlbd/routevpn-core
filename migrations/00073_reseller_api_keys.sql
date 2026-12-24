-- Migration 00073: API keys for resellers
--
-- ADR-0052. A reseller's own website or bot can use the reseller API with
-- a key instead of a signed-in session, once an administrator turned the
-- API on for that reseller.
--
-- * resellers.api_enabled, api_daily_limit_minor: whether the reseller may
--   use keys, and the most all its keys together may spend from the wallet
--   in any 24 hours. Off by default.
-- * reseller_api_keys: the keys. Only the SHA-256 of a key is stored (keys
--   are 256 random bits, so a fast hash is enough) with its last four
--   characters to recognise it. A key is never deleted, only revoked; the
--   application may change nothing but the revocation and the last use.
-- * reseller_card_orders: the reseller's own reference for a card batch.
--   (reseller_id, reference) is unique, so repeating an order after a lost
--   answer finds the batch already paid for instead of paying again.
--   Append-only.
-- * reseller_transactions.api_key_id: the key that made the purchase; the
--   spending limits are sums over it.
-- * Template reseller_api_key_created: the e-mail to the reseller when a
--   key is made.
--
-- Expand only: new tables, nullable columns and one boolean with a constant
-- default, so the previous release runs against this schema unchanged.
-- Constraints on existing tables are added NOT VALID; 00074 validates them
-- and builds the ledger's index CONCURRENTLY.

-- +goose Up

ALTER TABLE resellers
    ADD COLUMN api_enabled           boolean NOT NULL DEFAULT false,
    ADD COLUMN api_daily_limit_minor bigint;

ALTER TABLE resellers
    ADD CONSTRAINT resellers_api_daily_limit_range CHECK (
        api_daily_limit_minor IS NULL OR api_daily_limit_minor BETWEEN 1 AND 1000000000000) NOT VALID,
    ADD CONSTRAINT resellers_api_enabled_has_limit CHECK (NOT api_enabled OR api_daily_limit_minor IS NOT NULL) NOT VALID;

COMMENT ON COLUMN resellers.api_enabled IS 'An administrator lets this reseller use API keys (ADR-0052). Off: none of its keys works.';
COMMENT ON COLUMN resellers.api_daily_limit_minor IS 'The most all the reseller''s API keys together may spend in any 24 hours (minor units of the wallet currency).';

CREATE TABLE reseller_api_keys (
    id                uuid        NOT NULL,
    reseller_id       uuid        NOT NULL,
    name              text        NOT NULL,
    key_hash          bytea       NOT NULL,
    key_hint          text        NOT NULL,
    scopes            text[]      NOT NULL DEFAULT '{}',
    daily_limit_minor bigint,
    allowed_ips       cidr[]      NOT NULL DEFAULT '{}',
    created_at        timestamptz NOT NULL DEFAULT now(),
    last_used_at      timestamptz,
    last_used_ip      inet,
    revoked_at        timestamptz,
    revoked_by        uuid,

    CONSTRAINT reseller_api_keys_pkey PRIMARY KEY (id),
    CONSTRAINT reseller_api_keys_reseller_fk FOREIGN KEY (reseller_id) REFERENCES resellers (id) ON DELETE RESTRICT,
    CONSTRAINT reseller_api_keys_revoked_by_fk FOREIGN KEY (revoked_by) REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT reseller_api_keys_hash_uq UNIQUE (key_hash),
    CONSTRAINT reseller_api_keys_name_length CHECK (char_length(name) BETWEEN 1 AND 60),
    CONSTRAINT reseller_api_keys_hash_length CHECK (octet_length(key_hash) = 32),
    CONSTRAINT reseller_api_keys_hint_format CHECK (key_hint ~ '^[A-Za-z0-9_-]{4}$'),
    CONSTRAINT reseller_api_keys_scopes_valid CHECK (scopes <@ ARRAY['cards', 'customers']::text[]),
    CONSTRAINT reseller_api_keys_limit_range CHECK (daily_limit_minor IS NULL OR daily_limit_minor BETWEEN 1 AND 1000000000000),
    -- A key that can spend has a limit; one that only reads has none.
    CONSTRAINT reseller_api_keys_limit_matches_scopes CHECK ((cardinality(scopes) > 0) = (daily_limit_minor IS NOT NULL)),
    CONSTRAINT reseller_api_keys_allowed_ips_count CHECK (cardinality(allowed_ips) <= 10),
    CONSTRAINT reseller_api_keys_revoked_consistency CHECK (revoked_at IS NOT NULL OR revoked_by IS NULL)
);

CREATE INDEX reseller_api_keys_reseller_idx ON reseller_api_keys (reseller_id, created_at DESC);
CREATE INDEX reseller_api_keys_revoked_by_idx ON reseller_api_keys (revoked_by) WHERE revoked_by IS NOT NULL;

COMMENT ON TABLE reseller_api_keys IS 'API keys of resellers (ADR-0052). The key itself is shown once and never stored.';
COMMENT ON COLUMN reseller_api_keys.key_hash IS 'SHA-256 of the whole key.';
COMMENT ON COLUMN reseller_api_keys.key_hint IS 'The key''s last four characters, to recognise it.';
COMMENT ON COLUMN reseller_api_keys.scopes IS 'What the key may do besides reading: cards (make cards, export unused ones), customers (add customers, sell plans).';
COMMENT ON COLUMN reseller_api_keys.allowed_ips IS 'Networks the key may be used from; empty: any.';
COMMENT ON COLUMN reseller_api_keys.last_used_at IS 'Last request with the key, at most a minute behind.';

-- What a key may do never changes: make a new key and revoke the old one.
REVOKE UPDATE, DELETE ON reseller_api_keys FROM routevpn_app;
GRANT UPDATE (last_used_at, last_used_ip, revoked_at, revoked_by) ON reseller_api_keys TO routevpn_app;

CREATE TABLE reseller_card_orders (
    reseller_id uuid        NOT NULL,
    reference   text        NOT NULL,
    batch_id    uuid        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT reseller_card_orders_pkey PRIMARY KEY (reseller_id, reference),
    CONSTRAINT reseller_card_orders_reseller_fk FOREIGN KEY (reseller_id) REFERENCES resellers (id) ON DELETE RESTRICT,
    CONSTRAINT reseller_card_orders_batch_fk FOREIGN KEY (batch_id) REFERENCES card_batches (id) ON DELETE RESTRICT,
    CONSTRAINT reseller_card_orders_batch_uq UNIQUE (batch_id),
    CONSTRAINT reseller_card_orders_reference_length CHECK (char_length(reference) BETWEEN 1 AND 100)
);

COMMENT ON TABLE reseller_card_orders IS 'The reseller''s own reference of a card batch, so an order repeated after a lost answer is not paid twice (ADR-0052). Append-only.';

REVOKE UPDATE, DELETE ON reseller_card_orders FROM routevpn_app;

ALTER TABLE reseller_transactions ADD COLUMN api_key_id uuid;
ALTER TABLE reseller_transactions
    ADD CONSTRAINT reseller_transactions_api_key_fk FOREIGN KEY (api_key_id) REFERENCES reseller_api_keys (id) ON DELETE RESTRICT NOT VALID,
    ADD CONSTRAINT reseller_transactions_api_key_purchase CHECK (api_key_id IS NULL OR kind IN ('subscription', 'card_batch')) NOT VALID;

COMMENT ON COLUMN reseller_transactions.api_key_id IS 'The API key that made the purchase (ADR-0052); NULL for one made in the dashboard.';

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed', 'reseller_api_key_created'
    )) NOT VALID;

-- +goose Down

DELETE FROM notifications WHERE template = 'reseller_api_key_created';
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed'
    )) NOT VALID;

ALTER TABLE reseller_transactions DROP COLUMN api_key_id;
DROP TABLE reseller_card_orders;
DROP TABLE reseller_api_keys;
ALTER TABLE resellers
    DROP COLUMN api_daily_limit_minor,
    DROP COLUMN api_enabled;
