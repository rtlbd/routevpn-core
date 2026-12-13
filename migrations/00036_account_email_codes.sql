-- Migration 00036: e-mail codes for verification and password reset; card
-- sign-in on a new device
--
-- ADR-0031, amendment of 2026-12-12 (the mobile app).
--
-- * account_email_codes: six-digit codes for an account, alongside the
--   links of email_verification_tokens and password_reset_tokens, which
--   the dashboard keeps using. The verification and reset e-mails carry
--   both. Only a hash of the code is stored; a new code replaces the
--   account's previous one for the same purpose (consumed_at is set on
--   it). Rows are deleted by the hourly auth cleanup a day after expiry.
-- * devices.revoked_reason and user_sessions.revoked_reason gain
--   'card_signin': signing in with a card account's card on a new device
--   revokes the account's previous device and ends its sessions.
--
-- The previous release neither reads the new table nor writes the new
-- reason, so it runs against this schema unchanged.
--
-- See docs/modules/auth.md#e-mail-codes and docs/modules/cards.md.

-- +goose Up

CREATE TABLE account_email_codes (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    purpose     text        NOT NULL,
    code_hash   bytea       NOT NULL,
    attempts    integer     NOT NULL DEFAULT 0,
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT account_email_codes_purpose_valid CHECK (purpose IN ('verify_email', 'reset_password')),
    CONSTRAINT account_email_codes_hash_length CHECK (octet_length(code_hash) = 32),
    CONSTRAINT account_email_codes_attempts_range CHECK (attempts BETWEEN 0 AND 100),
    CONSTRAINT account_email_codes_expiry_valid CHECK (expires_at > created_at)
);

-- At most one usable code per account and purpose.
CREATE UNIQUE INDEX account_email_codes_live_uq ON account_email_codes (user_id, purpose) WHERE consumed_at IS NULL;
CREATE INDEX account_email_codes_expires_idx ON account_email_codes (expires_at);

-- Default privileges (migration 00020) give routevpn_app SELECT, INSERT,
-- UPDATE and DELETE, which it needs: codes are consumed and cleaned up.

ALTER TABLE devices DROP CONSTRAINT devices_revoked_reason_valid,
    ADD CONSTRAINT devices_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN ('user', 'admin', 'account_deleted', 'card_reset', 'card_signin'));
ALTER TABLE user_sessions DROP CONSTRAINT user_sessions_revoked_reason_valid,
    ADD CONSTRAINT user_sessions_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN (
            'logout', 'user_revoked', 'admin_revoked', 'password_changed', 'password_reset',
            'refresh_token_reuse', 'account_suspended', 'account_deleted', 'mfa_enabled', 'mfa_disabled',
            'card_reset', 'card_signin'
        )
    );

-- +goose Down

-- A card sign-in revocation reads as a reset in the older schema.
UPDATE devices SET revoked_reason = 'card_reset' WHERE revoked_reason = 'card_signin';
ALTER TABLE devices DROP CONSTRAINT devices_revoked_reason_valid,
    ADD CONSTRAINT devices_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN ('user', 'admin', 'account_deleted', 'card_reset'));
UPDATE user_sessions SET revoked_reason = 'card_reset' WHERE revoked_reason = 'card_signin';
ALTER TABLE user_sessions DROP CONSTRAINT user_sessions_revoked_reason_valid,
    ADD CONSTRAINT user_sessions_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN (
            'logout', 'user_revoked', 'admin_revoked', 'password_changed', 'password_reset',
            'refresh_token_reuse', 'account_suspended', 'account_deleted', 'mfa_enabled', 'mfa_disabled',
            'card_reset'
        )
    );

DROP TABLE account_email_codes;
