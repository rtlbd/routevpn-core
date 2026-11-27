-- Migration 00006: Idempotency-Key store
--
-- One row per (principal, method, path, key). The first request inserts the
-- row as in_progress; on completion the response (status, selected headers,
-- body) is stored and replayed for repeats within 24 hours. Rows are kept in
-- PostgreSQL, not Valkey, because they guard against duplicate side effects.
-- See docs/api/api-conventions.md#idempotency and ADR-0015.

-- +goose Up

CREATE TABLE idempotency_keys (
    id               bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    principal_id     uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    method           text        NOT NULL,
    path             text        NOT NULL,
    key              text        NOT NULL,
    request_hash     bytea       NOT NULL,
    status           text        NOT NULL DEFAULT 'in_progress',
    response_status  integer,
    response_headers jsonb,
    response_body    bytea,
    created_at       timestamptz NOT NULL DEFAULT now(),
    completed_at     timestamptz,
    expires_at       timestamptz NOT NULL,

    CONSTRAINT idempotency_keys_method_valid CHECK (method IN ('POST', 'PUT', 'PATCH', 'DELETE')),
    CONSTRAINT idempotency_keys_path_length CHECK (length(path) BETWEEN 1 AND 512),
    CONSTRAINT idempotency_keys_key_format CHECK (key ~ '^[\x21-\x7e]{8,200}$'),
    CONSTRAINT idempotency_keys_hash_length CHECK (octet_length(request_hash) = 32),
    CONSTRAINT idempotency_keys_status_valid CHECK (status IN ('in_progress', 'completed')),
    CONSTRAINT idempotency_keys_completed_consistency CHECK (
        (status = 'completed') = (response_status IS NOT NULL AND response_body IS NOT NULL
                                  AND response_headers IS NOT NULL AND completed_at IS NOT NULL)
    ),
    -- 5xx responses are never stored, so a retry can succeed.
    CONSTRAINT idempotency_keys_response_status_range CHECK (response_status IS NULL OR response_status BETWEEN 200 AND 499),
    CONSTRAINT idempotency_keys_response_headers_object CHECK (response_headers IS NULL OR jsonb_typeof(response_headers) = 'object'),
    CONSTRAINT idempotency_keys_response_body_size CHECK (response_body IS NULL OR octet_length(response_body) <= 1048576),
    CONSTRAINT idempotency_keys_expiry_after_creation CHECK (expires_at > created_at)
);

CREATE UNIQUE INDEX idempotency_keys_scope_uq ON idempotency_keys (principal_id, method, path, key);
CREATE INDEX idempotency_keys_expires_idx ON idempotency_keys (expires_at);

-- +goose Down
DROP TABLE IF EXISTS idempotency_keys;
