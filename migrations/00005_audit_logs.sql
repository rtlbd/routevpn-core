-- Migration 00005: audit log
--
-- Append-only, hash-chained audit trail. Each row stores the SHA-256 hash of
-- the previous row's hash and its own canonical content, so any modification,
-- deletion or reordering is detectable (`admin audit-verify`). UPDATE, DELETE
-- and TRUNCATE are rejected by triggers. See docs/modules/audit-logs.md.

-- +goose Up

CREATE TABLE audit_logs (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at    timestamptz NOT NULL,
    actor_type     text        NOT NULL,
    -- No foreign key: the audit trail must not depend on mutable tables.
    actor_id       uuid,
    action         text        NOT NULL,
    target_type    text,
    target_id      text,
    request_id     text,
    correlation_id text,
    client_ip      inet,
    user_agent     text,
    metadata       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    prev_hash      bytea       NOT NULL,
    hash           bytea       NOT NULL,

    CONSTRAINT audit_logs_actor_type_valid CHECK (actor_type IN ('user', 'system', 'anonymous')),
    CONSTRAINT audit_logs_actor_consistency CHECK ((actor_type = 'user') = (actor_id IS NOT NULL)),
    CONSTRAINT audit_logs_action_format CHECK (action ~ '^[a-z]+(\.[a-z_]+)+$' AND length(action) <= 100),
    CONSTRAINT audit_logs_target_type_format CHECK (target_type IS NULL OR target_type ~ '^[a-z_]{1,50}$'),
    CONSTRAINT audit_logs_target_id_length CHECK (target_id IS NULL OR length(target_id) BETWEEN 1 AND 200),
    CONSTRAINT audit_logs_request_id_length CHECK (request_id IS NULL OR length(request_id) <= 128),
    CONSTRAINT audit_logs_correlation_id_length CHECK (correlation_id IS NULL OR length(correlation_id) <= 128),
    CONSTRAINT audit_logs_user_agent_length CHECK (user_agent IS NULL OR length(user_agent) <= 512),
    CONSTRAINT audit_logs_metadata_object CHECK (jsonb_typeof(metadata) = 'object'),
    CONSTRAINT audit_logs_metadata_size CHECK (octet_length(metadata::text) <= 16384),
    CONSTRAINT audit_logs_prev_hash_length CHECK (octet_length(prev_hash) = 32),
    CONSTRAINT audit_logs_hash_length CHECK (octet_length(hash) = 32)
);

COMMENT ON TABLE audit_logs IS 'Append-only, hash-chained audit trail. hash = SHA-256(prev_hash || canonical record).';

CREATE UNIQUE INDEX audit_logs_hash_uq ON audit_logs (hash);
CREATE INDEX audit_logs_occurred_idx ON audit_logs (occurred_at DESC, id DESC);
CREATE INDEX audit_logs_actor_idx ON audit_logs (actor_id, id DESC) WHERE actor_id IS NOT NULL;
CREATE INDEX audit_logs_target_idx ON audit_logs (target_type, target_id, id DESC) WHERE target_type IS NOT NULL;
CREATE INDEX audit_logs_action_idx ON audit_logs (action, id DESC);

-- +goose StatementBegin
CREATE FUNCTION audit_logs_reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_logs is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_logs_no_update_delete
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION audit_logs_reject_change();

CREATE TRIGGER audit_logs_no_truncate
    BEFORE TRUNCATE ON audit_logs
    FOR EACH STATEMENT EXECUTE FUNCTION audit_logs_reject_change();

-- +goose Down
DROP TABLE IF EXISTS audit_logs;
DROP FUNCTION IF EXISTS audit_logs_reject_change();
