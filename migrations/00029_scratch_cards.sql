-- Migration 00029: scratch cards and e-mail sign-in codes
--
-- ADR-0031.
--
-- A scratch card is a voucher with a 12-digit number. It is activated from
-- the app without an account: activation creates a card account (no
-- e-mail, no password), starts the card's plan term and binds the card to
-- the device that activated it. A card account has at most one active
-- device. An administrator or the reseller that sold the card can reset
-- it, which revokes the bound device and lets the same card be activated
-- once more on a new device (the account and its subscription are kept).
--
-- Customers with an e-mail address sign in with a one-time code sent to
-- that address (email_login_codes) instead of a password.
--
-- See docs/modules/vouchers.md#scratch-cards and docs/modules/auth.md#e-mail-sign-in-codes.

-- +goose Up

-- 'card' accounts get a placeholder address in the reserved .invalid
-- domain (RFC 2606), like anonymised accounts, so nothing is ever sent.
ALTER TABLE users
    ADD COLUMN kind text NOT NULL DEFAULT 'email',
    ADD CONSTRAINT users_kind_valid CHECK (kind IN ('email', 'card')),
    ADD CONSTRAINT users_card_email_placeholder CHECK (kind <> 'card' OR email LIKE '%@card.invalid' OR status = 'deleted'),
    ADD CONSTRAINT users_card_no_password CHECK (kind <> 'card' OR password_hash = '!');

ALTER TABLE voucher_batches
    ADD COLUMN kind text NOT NULL DEFAULT 'voucher',
    ADD CONSTRAINT voucher_batches_kind_valid CHECK (kind IN ('voucher', 'card'));

-- rebind_allowed_at: set by a reset, cleared when the card is activated on
-- the new device.
ALTER TABLE vouchers
    ADD COLUMN rebind_allowed_at timestamptz,
    ADD COLUMN reset_count integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT vouchers_rebind_redeemed CHECK (rebind_allowed_at IS NULL OR status = 'redeemed'),
    ADD CONSTRAINT vouchers_reset_count_range CHECK (reset_count BETWEEN 0 AND 1000000);

-- A reset revokes the card's device and ends its sessions.
ALTER TABLE devices DROP CONSTRAINT devices_revoked_reason_valid,
    ADD CONSTRAINT devices_revoked_reason_valid CHECK (revoked_reason IS NULL OR revoked_reason IN ('user', 'admin', 'account_deleted', 'card_reset'));
ALTER TABLE user_sessions DROP CONSTRAINT user_sessions_revoked_reason_valid,
    ADD CONSTRAINT user_sessions_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN (
            'logout', 'user_revoked', 'admin_revoked', 'password_changed', 'password_reset',
            'refresh_token_reuse', 'account_suspended', 'account_deleted', 'mfa_enabled', 'mfa_disabled',
            'card_reset'
        )
    );

-- One-time sign-in codes. Only a hash of the code is stored. A new code
-- replaces the address's previous one (consumed_at is set on it).
CREATE TABLE email_login_codes (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    email       text        NOT NULL,
    code_hash   bytea       NOT NULL,
    attempts    integer     NOT NULL DEFAULT 0,
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT email_login_codes_email_lowercase CHECK (email = lower(email)),
    CONSTRAINT email_login_codes_email_length CHECK (length(email) BETWEEN 3 AND 254),
    CONSTRAINT email_login_codes_hash_length CHECK (octet_length(code_hash) = 32),
    CONSTRAINT email_login_codes_attempts_range CHECK (attempts BETWEEN 0 AND 100),
    CONSTRAINT email_login_codes_expiry_valid CHECK (expires_at > created_at)
);

-- At most one usable code per address.
CREATE UNIQUE INDEX email_login_codes_live_uq ON email_login_codes (email) WHERE consumed_at IS NULL;
CREATE INDEX email_login_codes_expires_idx ON email_login_codes (expires_at);

-- +goose Down

-- Card accounts cannot exist without the column: refuse instead of
-- silently turning them into e-mail accounts with an unusable address.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM users WHERE kind = 'card' AND status <> 'deleted') THEN
        RAISE EXCEPTION 'migration 00029: card accounts exist; delete them before rolling back';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TABLE email_login_codes;

UPDATE devices SET revoked_reason = 'admin' WHERE revoked_reason = 'card_reset';
ALTER TABLE devices DROP CONSTRAINT devices_revoked_reason_valid,
    ADD CONSTRAINT devices_revoked_reason_valid CHECK (revoked_reason IS NULL OR revoked_reason IN ('user', 'admin', 'account_deleted'));
UPDATE user_sessions SET revoked_reason = 'admin_revoked' WHERE revoked_reason = 'card_reset';
ALTER TABLE user_sessions DROP CONSTRAINT user_sessions_revoked_reason_valid,
    ADD CONSTRAINT user_sessions_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN (
            'logout', 'user_revoked', 'admin_revoked', 'password_changed', 'password_reset',
            'refresh_token_reuse', 'account_suspended', 'account_deleted', 'mfa_enabled', 'mfa_disabled'
        )
    );

ALTER TABLE vouchers
    DROP CONSTRAINT vouchers_reset_count_range,
    DROP CONSTRAINT vouchers_rebind_redeemed,
    DROP COLUMN reset_count,
    DROP COLUMN rebind_allowed_at;

ALTER TABLE voucher_batches
    DROP CONSTRAINT voucher_batches_kind_valid,
    DROP COLUMN kind;

ALTER TABLE users
    DROP CONSTRAINT users_card_no_password,
    DROP CONSTRAINT users_card_email_placeholder,
    DROP CONSTRAINT users_kind_valid,
    DROP COLUMN kind;
