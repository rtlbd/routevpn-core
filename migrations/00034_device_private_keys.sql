-- Migration 00034: Core-held device private keys
--
-- The Core can now generate a device's key pair itself and keep the private
-- key, so the customer can show the device's configuration (QR code and
-- .conf file) again at any time (ADR-0034, which supersedes ADR-0007). A
-- device that registers its own public key still works as before: its row
-- has no private key.
--
-- private_key_sealed is the X25519 private key sealed with AES-256-GCM
-- under a key derived from AUTH_TOTP_ENCRYPTION_KEY (HKDF-SHA-256, label
-- "routevpn device private keys v1"), with the key row's ID as additional
-- data: nonce (12) || ciphertext (32) || tag (16) = 60 bytes. It is never
-- stored in clear and never logged.
--
-- A revoked key is useless (it is never accepted again), so its private key
-- is wiped when the key is revoked. A trigger does it, so an older binary
-- that revokes keys during a rolling deploy wipes them too; the CHECK then
-- holds for every row. Both CHECKs are added NOT VALID: every existing row
-- has no sealed key and satisfies them, and new rows are checked.
-- See docs/modules/devices.md#core-held-keys.

-- +goose Up

ALTER TABLE device_keys
    ADD COLUMN private_key_sealed bytea,
    ADD CONSTRAINT device_keys_private_key_sealed_length CHECK (
        private_key_sealed IS NULL OR octet_length(private_key_sealed) = 60) NOT VALID,
    ADD CONSTRAINT device_keys_revoked_private_key_wiped CHECK (
        revoked_at IS NULL OR private_key_sealed IS NULL) NOT VALID;

COMMENT ON COLUMN device_keys.private_key_sealed IS
    'AES-256-GCM sealed X25519 private key of a Core-generated key (ADR-0034); NULL for a device-held key and once revoked. See migration 00034.';

-- +goose StatementBegin
CREATE FUNCTION device_keys_wipe_revoked_private_key() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.revoked_at IS NOT NULL THEN
        NEW.private_key_sealed := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

COMMENT ON FUNCTION device_keys_wipe_revoked_private_key() IS
    'Trigger function: clears device_keys.private_key_sealed once the key is revoked (migration 00034).';

CREATE TRIGGER device_keys_wipe_revoked_private_key
    BEFORE INSERT OR UPDATE ON device_keys
    FOR EACH ROW EXECUTE FUNCTION device_keys_wipe_revoked_private_key();

-- +goose Down

-- Dropping the column would destroy private keys the Core holds for active
-- devices: their configurations could not be shown again.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM device_keys WHERE private_key_sealed IS NOT NULL) THEN
        RAISE EXCEPTION 'migration 00034 down: Core-held device private keys exist; revoke or rotate those keys first';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER device_keys_wipe_revoked_private_key ON device_keys;
DROP FUNCTION device_keys_wipe_revoked_private_key();
ALTER TABLE device_keys
    DROP CONSTRAINT device_keys_revoked_private_key_wiped,
    DROP CONSTRAINT device_keys_private_key_sealed_length,
    DROP COLUMN private_key_sealed;
