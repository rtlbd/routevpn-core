-- Migration 00035: Core-managed VPN engine settings and server keys
--
-- The Core holds the AmneziaWG client parameters every engine runs and the
-- engines' server private keys; Agents apply what the Core sends
-- (ADR-0035).
--
-- vpn_engine_settings: the parameter set, one row per set. Only "default"
-- is used (every engine of every node). params is a JSON object of
-- configuration-file keys to canonical values, validated by the
-- application (internal/nodes). generation grows with every change. No row
-- exists until an administrator saves the first set; until then nothing is
-- pushed to nodes.
--
-- vpn_managed_engines: one row per node and engine that the Core manages.
-- A row without a key is being adopted. private_key_sealed is the X25519
-- private key sealed with AES-256-GCM under a key derived from
-- AUTH_TOTP_ENCRYPTION_KEY (HKDF-SHA-256, label "routevpn engine private
-- keys v1"), with the row's id as additional data: nonce (12) ||
-- ciphertext (32) || tag (16) = 60 bytes. Rows outlive the engine's report
-- (a reinstalled node gets its key back) and go with the node.
--
-- vpn_node_status.sealing_public_key: the Agent's X25519 sealing key, to
-- which the Core seals server keys in EnsureEngine commands, so that no
-- key crosses agent_commands in clear.
--
-- agent_commands.kind gains ensure_engine and export_engine_key. Widening
-- the CHECK is compatible with the previous release, which uses a subset.
-- Both CHECKs on existing tables are added NOT VALID (migration policy):
-- every existing row already satisfies them (the old kinds are a subset;
-- the new column is NULL), and new rows are checked at once.
-- notifications.template gains vpn_configuration_changed: customers are
-- told when the settings change and their configurations stop working.
-- See docs/modules/engine-settings.md.

-- +goose Up

ALTER TABLE agent_commands
    DROP CONSTRAINT agent_commands_kind_valid,
    ADD CONSTRAINT agent_commands_kind_valid CHECK (
        kind IN ('ensure_peer', 'revoke_peer', 'reconcile', 'ensure_engine', 'export_engine_key')) NOT VALID;

ALTER TABLE vpn_node_status
    ADD COLUMN sealing_public_key bytea,
    ADD CONSTRAINT vpn_node_status_sealing_key_length CHECK (
        sealing_public_key IS NULL OR octet_length(sealing_public_key) = 32) NOT VALID;

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed'
    )) NOT VALID;

COMMENT ON COLUMN vpn_node_status.sealing_public_key IS
    'The Agent''s X25519 sealing public key from its last heartbeat (ADR-0035); NULL if not reported.';

CREATE TABLE vpn_engine_settings (
    name        text        PRIMARY KEY,
    params      jsonb       NOT NULL,
    generation  bigint      NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    updated_by  uuid        REFERENCES users (id) ON DELETE SET NULL,

    CONSTRAINT vpn_engine_settings_name_valid CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    CONSTRAINT vpn_engine_settings_params_object CHECK (jsonb_typeof(params) = 'object'),
    CONSTRAINT vpn_engine_settings_generation_positive CHECK (generation >= 1)
);

COMMENT ON TABLE vpn_engine_settings IS
    'AmneziaWG client parameters the Core pushes to every managed engine (ADR-0035). Only the set "default" is used.';

CREATE TABLE vpn_managed_engines (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id            uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    engine_id          text        NOT NULL,
    private_key_sealed bytea,
    public_key         bytea,
    key_source         text,
    applied_generation bigint      NOT NULL DEFAULT 0,
    applied_at         timestamptz,
    sync_attempts      integer     NOT NULL DEFAULT 0,
    last_attempt_at    timestamptz,
    last_error         text,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT vpn_managed_engines_node_engine_uq UNIQUE (node_id, engine_id),
    CONSTRAINT vpn_managed_engines_engine_id_valid CHECK (engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    CONSTRAINT vpn_managed_engines_key_complete CHECK (
        (private_key_sealed IS NULL AND public_key IS NULL AND key_source IS NULL)
        OR (private_key_sealed IS NOT NULL AND public_key IS NOT NULL AND key_source IS NOT NULL)),
    CONSTRAINT vpn_managed_engines_sealed_length CHECK (
        private_key_sealed IS NULL OR octet_length(private_key_sealed) = 60),
    CONSTRAINT vpn_managed_engines_public_key_length CHECK (
        public_key IS NULL OR octet_length(public_key) = 32),
    CONSTRAINT vpn_managed_engines_key_source_valid CHECK (
        key_source IS NULL OR key_source IN ('adopted', 'generated')),
    CONSTRAINT vpn_managed_engines_applied_generation_valid CHECK (applied_generation >= 0),
    CONSTRAINT vpn_managed_engines_sync_attempts_valid CHECK (sync_attempts >= 0),
    CONSTRAINT vpn_managed_engines_last_error_length CHECK (last_error IS NULL OR char_length(last_error) <= 500)
);

COMMENT ON TABLE vpn_managed_engines IS
    'Engines whose server key and settings the Core manages (ADR-0035); private_key_sealed per migration 00035.';

-- +goose Down

-- Dropping the table would destroy server private keys the Core holds: a
-- reinstalled node could no longer get its identity back.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_managed_engines WHERE private_key_sealed IS NOT NULL) THEN
        RAISE EXCEPTION 'migration 00035 down: the Core holds engine server keys; export them first';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TABLE vpn_managed_engines;
DROP TABLE vpn_engine_settings;
ALTER TABLE vpn_node_status
    DROP CONSTRAINT vpn_node_status_sealing_key_length,
    DROP COLUMN sealing_public_key;

DELETE FROM notifications WHERE template = 'vpn_configuration_changed';
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused'
    )) NOT VALID;

-- Commands of the new kinds are short-lived (pruned after a day); they are
-- deleted so that the original CHECK holds again.
DELETE FROM agent_commands WHERE kind IN ('ensure_engine', 'export_engine_key');
ALTER TABLE agent_commands
    DROP CONSTRAINT agent_commands_kind_valid,
    ADD CONSTRAINT agent_commands_kind_valid CHECK (kind IN ('ensure_peer', 'revoke_peer', 'reconcile')) NOT VALID;
