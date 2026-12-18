-- Migration 00044: passkeys (WebAuthn)
--
-- ADR-0043.
--
-- * user_passkeys: the WebAuthn credentials (discoverable, user-verifying
--   passkeys) of an account, e-mail or card account alike. At most 10 per
--   account (enforced by the service). credential_id is unique across all
--   accounts: the authenticator's user handle is the account's users.id,
--   and a credential belongs to exactly one account. Only the public key is
--   stored; nothing here can sign in on its own.
-- * user_sessions.passkey_id: the passkey a session was started with. Such a
--   session counts as two-factor authentication (RequireMFA). Removing the
--   passkey sets it to NULL (ON DELETE SET NULL): the session keeps running
--   but stops counting as two-factor authentication.
-- * Templates passkey_added and passkey_removed (e-mail notices).
--
-- Expand only: the new table is unused by the previous release, and the new
-- column is nullable, so the previous release runs against this schema
-- unchanged (it creates sessions with passkey_id NULL, and does not send the
-- new templates). routevpn_app gets SELECT, INSERT, UPDATE and DELETE on
-- user_passkeys through the default privileges of 00020 (sign_count, name
-- and last_used_at change; passkeys are deleted); no other grant changes.
-- See docs/database/schema-reference.md#00044_passkeys.

-- +goose Up

CREATE TABLE user_passkeys (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id            uuid        NOT NULL,
    credential_id      bytea       NOT NULL,
    public_key         bytea       NOT NULL,
    sign_count         bigint      NOT NULL DEFAULT 0,
    aaguid             bytea,
    transports         text[]      NOT NULL DEFAULT '{}',
    backup_eligible    boolean     NOT NULL DEFAULT false,
    backup_state       boolean     NOT NULL DEFAULT false,
    attestation_format text,
    name               text        NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz,

    CONSTRAINT user_passkeys_user_fk FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
    CONSTRAINT user_passkeys_credential_id_uq UNIQUE (credential_id),
    CONSTRAINT user_passkeys_credential_id_length CHECK (octet_length(credential_id) BETWEEN 16 AND 1023),
    CONSTRAINT user_passkeys_public_key_length CHECK (octet_length(public_key) BETWEEN 32 AND 2048),
    CONSTRAINT user_passkeys_sign_count_range CHECK (sign_count BETWEEN 0 AND 4294967295),
    CONSTRAINT user_passkeys_aaguid_length CHECK (aaguid IS NULL OR octet_length(aaguid) = 16),
    CONSTRAINT user_passkeys_transports_valid CHECK (
        cardinality(transports) <= 8
        AND transports <@ ARRAY['usb', 'nfc', 'ble', 'smart-card', 'hybrid', 'internal', 'cable']::text[]
    ),
    CONSTRAINT user_passkeys_backup_consistency CHECK (backup_eligible OR NOT backup_state),
    CONSTRAINT user_passkeys_attestation_format_valid CHECK (
        attestation_format IS NULL OR attestation_format ~ '^[a-z0-9-]{1,32}$'
    ),
    CONSTRAINT user_passkeys_name_length CHECK (char_length(name) BETWEEN 1 AND 64 AND name !~ '[[:cntrl:]]'),
    CONSTRAINT user_passkeys_last_used_after_creation CHECK (last_used_at IS NULL OR last_used_at >= created_at)
);

CREATE INDEX user_passkeys_user_idx ON user_passkeys (user_id, created_at);

COMMENT ON TABLE user_passkeys IS
    'WebAuthn passkeys (discoverable, user-verifying credentials) of an account (ADR-0043). At most 10 per account.';
COMMENT ON COLUMN user_passkeys.credential_id IS
    'The credential ID the authenticator chose (16-1023 bytes); unique across all accounts. Never logged in full.';
COMMENT ON COLUMN user_passkeys.public_key IS
    'The credential public key as a COSE_Key (CBOR), from the attested credential data of the registration.';
COMMENT ON COLUMN user_passkeys.sign_count IS
    'The last signature counter the authenticator reported; 0 for authenticators without one. A sign-in whose counter does not increase past a non-zero value is refused as a cloned authenticator.';
COMMENT ON COLUMN user_passkeys.aaguid IS
    'The authenticator model (AAGUID, 16 bytes); all zeros for most synced passkeys and with attestation "none".';
COMMENT ON COLUMN user_passkeys.transports IS
    'The transports the browser reported at registration (usb, nfc, ble, smart-card, hybrid, internal).';
COMMENT ON COLUMN user_passkeys.backup_eligible IS
    'The authenticator data flag BE at registration: the passkey can be synced. It never changes.';
COMMENT ON COLUMN user_passkeys.backup_state IS
    'The flag BS at the last use: the passkey is backed up (synced by a password manager). Shown as "synced".';
COMMENT ON COLUMN user_passkeys.attestation_format IS
    'The attestation statement format of the registration (normally "none": attestation is not requested).';
COMMENT ON COLUMN user_passkeys.name IS 'A name the account owner chose, 1-64 characters without control characters.';
COMMENT ON COLUMN user_passkeys.last_used_at IS 'The last sign-in with the passkey; NULL if never used.';

-- user_sessions is pruned 30 days after a session ends (auth Cleanup), so it
-- holds about the live sessions and is not a large table. The column is
-- nullable without a default: no rewrite. The foreign key is added NOT
-- VALID and validated at once (every existing row is NULL), and the partial
-- index starts empty; together they cost one short scan of the table while
-- the migration holds its lock. The index serves ON DELETE SET NULL when a
-- passkey is removed.
ALTER TABLE user_sessions ADD COLUMN passkey_id uuid;
ALTER TABLE user_sessions ADD CONSTRAINT user_sessions_passkey_fk
    FOREIGN KEY (passkey_id) REFERENCES user_passkeys (id) ON DELETE SET NULL NOT VALID;
ALTER TABLE user_sessions VALIDATE CONSTRAINT user_sessions_passkey_fk;
CREATE INDEX user_sessions_passkey_idx ON user_sessions (passkey_id) WHERE passkey_id IS NOT NULL;

COMMENT ON COLUMN user_sessions.passkey_id IS
    'The passkey the session was started with (ADR-0043): the session counts as two-factor authentication. NULL for other sign-ins, and after the passkey was removed.';

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore',
        'passkey_added', 'passkey_removed'
    )) NOT VALID;

-- +goose Down

-- Notices of the new templates cannot stay under the old constraint. They
-- are only notices: anything still pending is not sent.
DELETE FROM notifications WHERE template IN ('passkey_added', 'passkey_removed');

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore'
    )) NOT VALID;

DROP INDEX IF EXISTS user_sessions_passkey_idx;
ALTER TABLE user_sessions DROP CONSTRAINT IF EXISTS user_sessions_passkey_fk;
ALTER TABLE user_sessions DROP COLUMN IF EXISTS passkey_id;
DROP TABLE IF EXISTS user_passkeys;
