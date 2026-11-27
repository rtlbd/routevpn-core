-- Migration 00003: identity
--
-- Users, profiles, sessions, rotating refresh tokens, single-use email
-- verification / password reset tokens, and TOTP two-factor authentication.
-- See docs/database/schema-reference.md#00003_identity and
-- docs/modules/auth.md.
--
-- Secrets are never stored in plaintext: refresh, verification, reset and
-- MFA challenge tokens are stored as SHA-256 hashes; passwords as Argon2id
-- PHC strings; TOTP secrets as AES-256-GCM ciphertext.

-- +goose Up

CREATE TABLE users (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    email             text        NOT NULL,
    email_verified_at timestamptz,
    password_hash     text        NOT NULL,
    status            text        NOT NULL DEFAULT 'pending_verification',
    metadata          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    last_login_at     timestamptz,
    suspended_at      timestamptz,
    suspended_reason  text,
    deleted_at        timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),

    -- Emails are normalised (trimmed, lower-cased) by the application; the
    -- constraint guarantees uniqueness cannot be bypassed by letter case.
    CONSTRAINT users_email_lowercase CHECK (email = lower(email)),
    CONSTRAINT users_email_length CHECK (length(email) BETWEEN 3 AND 254),
    CONSTRAINT users_status_valid CHECK (
        status IN ('pending_verification', 'active', 'suspended', 'deleted')
    ),
    -- '!' marks an account without a usable password (invited by an admin,
    -- or deleted); it can never match a password.
    CONSTRAINT users_password_hash_format CHECK (
        password_hash = '!' OR password_hash LIKE '$argon2id$%'
    ),
    CONSTRAINT users_active_requires_verified CHECK (
        status <> 'active' OR email_verified_at IS NOT NULL
    ),
    CONSTRAINT users_pending_is_unverified CHECK (
        status <> 'pending_verification' OR email_verified_at IS NULL
    ),
    CONSTRAINT users_suspended_consistency CHECK ((status = 'suspended') = (suspended_at IS NOT NULL)),
    CONSTRAINT users_suspended_reason_length CHECK (suspended_reason IS NULL OR length(suspended_reason) <= 500),
    CONSTRAINT users_deleted_consistency CHECK ((status = 'deleted') = (deleted_at IS NOT NULL)),
    CONSTRAINT users_metadata_object CHECK (jsonb_typeof(metadata) = 'object'),
    CONSTRAINT users_metadata_size CHECK (octet_length(metadata::text) <= 16384)
);

COMMENT ON TABLE users IS 'Accounts. Never hard-deleted: deletion anonymises the row (status=deleted).';
COMMENT ON COLUMN users.password_hash IS 'Argon2id PHC string, or ''!'' for an account with no usable password.';

CREATE UNIQUE INDEX users_email_uq ON users (email);
-- Admin search by email prefix (LIKE 'abc%').
CREATE INDEX users_email_prefix_idx ON users (email text_pattern_ops);
-- Admin listing, newest first, optionally filtered by status.
CREATE INDEX users_created_idx ON users (created_at DESC, id DESC);
CREATE INDEX users_status_created_idx ON users (status, created_at DESC, id DESC);

CREATE TRIGGER users_set_updated_at
    BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE user_profiles (
    user_id      uuid        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    display_name text,
    locale       text        NOT NULL DEFAULT 'en',
    timezone     text        NOT NULL DEFAULT 'UTC',
    updated_at   timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT user_profiles_display_name_length CHECK (display_name IS NULL OR length(display_name) BETWEEN 1 AND 100),
    CONSTRAINT user_profiles_locale_format CHECK (
        length(locale) <= 35 AND locale ~ '^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$'
    ),
    CONSTRAINT user_profiles_timezone_length CHECK (length(timezone) BETWEEN 1 AND 64)
);

CREATE TRIGGER user_profiles_set_updated_at
    BEFORE UPDATE ON user_profiles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- A session is one login on one device. Its refresh tokens rotate; the
-- session is the refresh-token "family" used for reuse detection.
CREATE TABLE user_sessions (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_seen_at   timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL,
    revoked_at     timestamptz,
    revoked_reason text,
    user_agent     text,
    ip             inet,

    CONSTRAINT user_sessions_expiry_after_creation CHECK (expires_at > created_at),
    CONSTRAINT user_sessions_revocation_consistency CHECK ((revoked_at IS NULL) = (revoked_reason IS NULL)),
    CONSTRAINT user_sessions_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN (
            'logout', 'user_revoked', 'admin_revoked', 'password_changed', 'password_reset',
            'refresh_token_reuse', 'account_suspended', 'account_deleted', 'mfa_enabled', 'mfa_disabled'
        )
    ),
    CONSTRAINT user_sessions_user_agent_length CHECK (user_agent IS NULL OR length(user_agent) <= 512)
);

COMMENT ON COLUMN user_sessions.expires_at IS 'Absolute session lifetime; refresh tokens never outlive it.';

CREATE INDEX user_sessions_user_active_idx ON user_sessions (user_id, created_at DESC) WHERE revoked_at IS NULL;
CREATE INDEX user_sessions_expires_idx ON user_sessions (expires_at);

CREATE TABLE refresh_tokens (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id uuid        NOT NULL REFERENCES user_sessions (id) ON DELETE CASCADE,
    token_hash bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,

    CONSTRAINT refresh_tokens_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT refresh_tokens_expiry_after_creation CHECK (expires_at > created_at)
);

COMMENT ON TABLE refresh_tokens IS 'Rotating refresh tokens (SHA-256 of the token). Single use; a used token presented again revokes its session.';

CREATE UNIQUE INDEX refresh_tokens_hash_uq ON refresh_tokens (token_hash);
-- Rotation invariant: a session has at most one unused refresh token.
CREATE UNIQUE INDEX refresh_tokens_one_unused_per_session_uq ON refresh_tokens (session_id) WHERE used_at IS NULL;
-- Full FK index: session cascades and cleanup join on session_id for used tokens too.
CREATE INDEX refresh_tokens_session_idx ON refresh_tokens (session_id);
CREATE INDEX refresh_tokens_expires_idx ON refresh_tokens (expires_at);

CREATE TABLE email_verification_tokens (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,

    CONSTRAINT email_verification_tokens_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT email_verification_tokens_expiry_after_creation CHECK (expires_at > created_at)
);

CREATE UNIQUE INDEX email_verification_tokens_hash_uq ON email_verification_tokens (token_hash);
-- Issuing a new token replaces the previous unused one.
CREATE UNIQUE INDEX email_verification_tokens_one_unused_uq ON email_verification_tokens (user_id) WHERE used_at IS NULL;
CREATE INDEX email_verification_tokens_user_idx ON email_verification_tokens (user_id);
CREATE INDEX email_verification_tokens_expires_idx ON email_verification_tokens (expires_at);

CREATE TABLE password_reset_tokens (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    purpose    text        NOT NULL,
    token_hash bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,

    CONSTRAINT password_reset_tokens_purpose_valid CHECK (purpose IN ('reset', 'invite')),
    CONSTRAINT password_reset_tokens_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT password_reset_tokens_expiry_after_creation CHECK (expires_at > created_at)
);

COMMENT ON COLUMN password_reset_tokens.purpose IS 'reset: forgotten password; invite: first password for an admin-created account.';

CREATE UNIQUE INDEX password_reset_tokens_hash_uq ON password_reset_tokens (token_hash);
CREATE UNIQUE INDEX password_reset_tokens_one_unused_uq ON password_reset_tokens (user_id) WHERE used_at IS NULL;
CREATE INDEX password_reset_tokens_user_idx ON password_reset_tokens (user_id);
CREATE INDEX password_reset_tokens_expires_idx ON password_reset_tokens (expires_at);

-- Second step of a login for accounts with two-factor authentication.
CREATE TABLE mfa_challenges (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    attempts   integer     NOT NULL DEFAULT 0,
    used_at    timestamptz,
    user_agent text,
    ip         inet,

    CONSTRAINT mfa_challenges_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT mfa_challenges_expiry_after_creation CHECK (expires_at > created_at),
    CONSTRAINT mfa_challenges_attempts_range CHECK (attempts BETWEEN 0 AND 10),
    CONSTRAINT mfa_challenges_user_agent_length CHECK (user_agent IS NULL OR length(user_agent) <= 512)
);

CREATE UNIQUE INDEX mfa_challenges_hash_uq ON mfa_challenges (token_hash);
CREATE INDEX mfa_challenges_user_idx ON mfa_challenges (user_id);
CREATE INDEX mfa_challenges_expires_idx ON mfa_challenges (expires_at);

CREATE TABLE user_totp (
    user_id           uuid        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret_ciphertext bytea       NOT NULL,
    enabled_at        timestamptz,
    last_used_step    bigint      NOT NULL DEFAULT 0,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),

    -- nonce (12) + ciphertext (20-byte secret) + GCM tag (16) at minimum.
    CONSTRAINT user_totp_ciphertext_length CHECK (octet_length(secret_ciphertext) BETWEEN 48 AND 256),
    CONSTRAINT user_totp_last_used_step_nonnegative CHECK (last_used_step >= 0)
);

COMMENT ON TABLE user_totp IS 'TOTP (RFC 6238) secret per user, AES-256-GCM encrypted. enabled_at NULL = enrolment not yet confirmed.';
COMMENT ON COLUMN user_totp.last_used_step IS 'Highest accepted TOTP time step; codes for this or earlier steps are rejected (replay protection).';

CREATE TRIGGER user_totp_set_updated_at
    BEFORE UPDATE ON user_totp
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE user_recovery_codes (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz,

    CONSTRAINT user_recovery_codes_hash_length CHECK (octet_length(code_hash) = 32),
    CONSTRAINT user_recovery_codes_user_code_uq UNIQUE (user_id, code_hash)
);

-- +goose Down
DROP TABLE IF EXISTS user_recovery_codes;
DROP TABLE IF EXISTS user_totp;
DROP TABLE IF EXISTS mfa_challenges;
DROP TABLE IF EXISTS password_reset_tokens;
DROP TABLE IF EXISTS email_verification_tokens;
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS user_sessions;
DROP TABLE IF EXISTS user_profiles;
DROP TABLE IF EXISTS users;
