-- Migration 00009: devices and their public keys
--
-- The Core stores only client-generated public keys (ADR-0007): 32-byte
-- canonical X25519 u-coordinates, validated in internal/devices. A public key
-- is never reused, not even after revocation. A device has at most one active
-- key. See docs/modules/devices.md.

-- +goose Up

CREATE TABLE devices (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    name           text        NOT NULL,
    platform       text        NOT NULL,
    app_version    text,
    status         text        NOT NULL DEFAULT 'active',
    revoked_at     timestamptz,
    revoked_reason text,
    revoked_by     uuid        REFERENCES users (id) ON DELETE SET NULL,
    last_seen_at   timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT devices_name_length CHECK (length(name) BETWEEN 1 AND 64),
    CONSTRAINT devices_platform_valid CHECK (platform IN ('android', 'ios', 'windows', 'macos', 'linux')),
    CONSTRAINT devices_app_version_format CHECK (app_version IS NULL OR app_version ~ '^[0-9A-Za-z.+_-]{1,32}$'),
    CONSTRAINT devices_status_valid CHECK (status IN ('active', 'revoked')),
    CONSTRAINT devices_revoked_consistency CHECK (
        (status = 'revoked') = (revoked_at IS NOT NULL)
        AND (revoked_at IS NULL) = (revoked_reason IS NULL)
    ),
    CONSTRAINT devices_revoked_reason_valid CHECK (revoked_reason IS NULL OR revoked_reason IN ('user', 'admin', 'account_deleted')),
    CONSTRAINT devices_revoked_by_only_when_revoked CHECK (revoked_by IS NULL OR status = 'revoked')
);

CREATE INDEX devices_user_active_idx ON devices (user_id) WHERE status = 'active';
CREATE INDEX devices_user_idx ON devices (user_id, created_at DESC, id DESC);
CREATE INDEX devices_revoked_by_idx ON devices (revoked_by) WHERE revoked_by IS NOT NULL;

CREATE TRIGGER devices_set_updated_at
    BEFORE UPDATE ON devices
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE device_keys (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    device_id      uuid        NOT NULL REFERENCES devices (id) ON DELETE RESTRICT,
    public_key     bytea       NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    revoked_at     timestamptz,
    revoked_reason text,

    CONSTRAINT device_keys_public_key_length CHECK (octet_length(public_key) = 32),
    CONSTRAINT device_keys_revoked_consistency CHECK ((revoked_at IS NULL) = (revoked_reason IS NULL)),
    CONSTRAINT device_keys_revoked_reason_valid CHECK (revoked_reason IS NULL OR revoked_reason IN ('rotated', 'device_revoked'))
);

-- A public key is unique forever: a revoked key is never accepted again.
CREATE UNIQUE INDEX device_keys_public_key_uq ON device_keys (public_key);
CREATE UNIQUE INDEX device_keys_one_active_per_device_uq ON device_keys (device_id) WHERE revoked_at IS NULL;
CREATE INDEX device_keys_device_idx ON device_keys (device_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS device_keys;
DROP TABLE IF EXISTS devices;
