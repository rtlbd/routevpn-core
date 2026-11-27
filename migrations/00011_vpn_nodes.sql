-- Migration 00011: VPN node inventory, enrolment, certificates and health
--
-- A node is created by an operator, enrolled with a single-use token (stored
-- only as a SHA-256 hash) and then authenticates to the node gateway with
-- client certificates issued by the RouteVPN issuing CA. Every certificate
-- uses a fresh key pair. Live state (health, heartbeats) lives in
-- vpn_node_status so that heartbeats never rewrite the inventory row.
-- See docs/modules/nodes.md and docs/grpc/node-registration.md.

-- +goose Up

CREATE TABLE vpn_nodes (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name                   text        NOT NULL,
    country_code           text        NOT NULL,
    city                   text        NOT NULL,
    region_code            text        NOT NULL,
    public_host            text        NOT NULL,
    vpn_port               integer     NOT NULL,
    max_peers              integer     NOT NULL,
    bandwidth_mbps         integer     NOT NULL,
    enrolment_status       text        NOT NULL DEFAULT 'pending',
    enrolled_at            timestamptz,
    admin_state            text        NOT NULL DEFAULT 'disabled',
    admin_state_reason     text,
    admin_state_changed_at timestamptz NOT NULL DEFAULT now(),
    created_by             uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT vpn_nodes_name_format CHECK (name ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    CONSTRAINT vpn_nodes_country_format CHECK (country_code ~ '^[A-Z]{2}$'),
    CONSTRAINT vpn_nodes_city_length CHECK (length(city) BETWEEN 1 AND 100),
    -- Same format as plan region codes (plans.allowed_regions).
    CONSTRAINT vpn_nodes_region_format CHECK (region_code ~ '^[a-z]{2}(-[a-z0-9]{1,16})?$'),
    CONSTRAINT vpn_nodes_public_host_format CHECK (public_host ~ '^[A-Za-z0-9.:-]{1,253}$'),
    CONSTRAINT vpn_nodes_vpn_port_range CHECK (vpn_port BETWEEN 1 AND 65535),
    CONSTRAINT vpn_nodes_max_peers_range CHECK (max_peers BETWEEN 1 AND 100000),
    CONSTRAINT vpn_nodes_bandwidth_range CHECK (bandwidth_mbps BETWEEN 1 AND 1000000),
    CONSTRAINT vpn_nodes_enrolment_status_valid CHECK (enrolment_status IN ('pending', 'enrolled')),
    CONSTRAINT vpn_nodes_enrolled_consistency CHECK ((enrolment_status = 'enrolled') = (enrolled_at IS NOT NULL)),
    CONSTRAINT vpn_nodes_admin_state_valid CHECK (admin_state IN ('enabled', 'disabled', 'maintenance', 'draining')),
    -- Only an enrolled node can be enabled.
    CONSTRAINT vpn_nodes_enabled_requires_enrolment CHECK (admin_state <> 'enabled' OR enrolment_status = 'enrolled'),
    CONSTRAINT vpn_nodes_admin_state_reason_length CHECK (admin_state_reason IS NULL OR length(admin_state_reason) BETWEEN 1 AND 500)
);

CREATE UNIQUE INDEX vpn_nodes_name_uq ON vpn_nodes (name);
CREATE INDEX vpn_nodes_region_idx ON vpn_nodes (region_code);
CREATE INDEX vpn_nodes_created_by_idx ON vpn_nodes (created_by) WHERE created_by IS NOT NULL;

CREATE TRIGGER vpn_nodes_set_updated_at
    BEFORE UPDATE ON vpn_nodes
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Live state, one row per node (created with the node). Written by
-- heartbeats and by the health sweep.
CREATE TABLE vpn_node_status (
    node_id           uuid        PRIMARY KEY REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    health            text        NOT NULL DEFAULT 'unknown',
    health_reason     text,
    health_changed_at timestamptz NOT NULL DEFAULT now(),
    -- Consecutive heartbeats reporting a working engine; resets on a bad
    -- heartbeat or a missed heartbeat window.
    consecutive_ok    integer     NOT NULL DEFAULT 0,
    last_heartbeat_at timestamptz,
    agent_version     text,
    capabilities      text[]      NOT NULL DEFAULT '{}',

    CONSTRAINT vpn_node_status_health_valid CHECK (health IN ('unknown', 'healthy', 'unhealthy')),
    CONSTRAINT vpn_node_status_reason_valid CHECK (
        health_reason IS NULL OR health_reason IN ('heartbeat_missed', 'engine_degraded', 'engine_down')
    ),
    -- unhealthy always says why; unknown and healthy never carry a reason.
    CONSTRAINT vpn_node_status_reason_consistency CHECK ((health = 'unhealthy') = (health_reason IS NOT NULL)),
    CONSTRAINT vpn_node_status_consecutive_ok_range CHECK (consecutive_ok BETWEEN 0 AND 1000000),
    CONSTRAINT vpn_node_status_agent_version_format CHECK (
        agent_version IS NULL OR agent_version ~ '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]{1,32})?$'
    ),
    CONSTRAINT vpn_node_status_capabilities_count CHECK (cardinality(capabilities) <= 32)
);

-- Health sweep: nodes whose heartbeats stopped.
CREATE INDEX vpn_node_status_heartbeat_idx ON vpn_node_status (last_heartbeat_at) WHERE last_heartbeat_at IS NOT NULL;

CREATE TABLE vpn_node_enrolment_tokens (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id    uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    token_hash bytea       NOT NULL,
    created_by uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    revoked_at timestamptz,

    CONSTRAINT vpn_node_enrolment_tokens_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT vpn_node_enrolment_tokens_expiry_valid CHECK (expires_at > created_at),
    CONSTRAINT vpn_node_enrolment_tokens_single_outcome CHECK (used_at IS NULL OR revoked_at IS NULL)
);

CREATE UNIQUE INDEX vpn_node_enrolment_tokens_hash_uq ON vpn_node_enrolment_tokens (token_hash);
-- At most one unused, unrevoked token per node: issuing a new one revokes it.
CREATE UNIQUE INDEX vpn_node_enrolment_tokens_one_live_uq ON vpn_node_enrolment_tokens (node_id)
    WHERE used_at IS NULL AND revoked_at IS NULL;
CREATE INDEX vpn_node_enrolment_tokens_node_idx ON vpn_node_enrolment_tokens (node_id);
CREATE INDEX vpn_node_enrolment_tokens_created_by_idx ON vpn_node_enrolment_tokens (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX vpn_node_enrolment_tokens_expires_idx ON vpn_node_enrolment_tokens (expires_at);

CREATE TABLE vpn_node_certificates (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id          uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    -- Hex serial number, unique per issuing CA (random 127-bit values).
    serial           text        NOT NULL,
    -- SHA-256 of the certificate DER (identity lookup on every call).
    fingerprint      bytea       NOT NULL,
    -- SHA-256 of the SubjectPublicKeyInfo: every certificate needs a new key.
    spki_fingerprint bytea       NOT NULL,
    issuer           text        NOT NULL,
    not_before       timestamptz NOT NULL,
    not_after        timestamptz NOT NULL,
    issued_via       text        NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    revoked_at       timestamptz,
    revoked_reason   text,
    revoked_by       uuid        REFERENCES users (id) ON DELETE SET NULL,

    CONSTRAINT vpn_node_certificates_serial_format CHECK (serial ~ '^[0-9a-f]{1,64}$'),
    CONSTRAINT vpn_node_certificates_fingerprint_length CHECK (octet_length(fingerprint) = 32),
    CONSTRAINT vpn_node_certificates_spki_length CHECK (octet_length(spki_fingerprint) = 32),
    CONSTRAINT vpn_node_certificates_issuer_length CHECK (length(issuer) BETWEEN 1 AND 500),
    CONSTRAINT vpn_node_certificates_validity CHECK (not_after > not_before),
    CONSTRAINT vpn_node_certificates_issued_via_valid CHECK (issued_via IN ('enrolment', 'renewal')),
    CONSTRAINT vpn_node_certificates_revoked_consistency CHECK ((revoked_at IS NULL) = (revoked_reason IS NULL)),
    CONSTRAINT vpn_node_certificates_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN ('admin', 'superseded', 're_enrolled')
    ),
    CONSTRAINT vpn_node_certificates_revoked_by_only_when_revoked CHECK (revoked_by IS NULL OR revoked_at IS NOT NULL)
);

CREATE UNIQUE INDEX vpn_node_certificates_fingerprint_uq ON vpn_node_certificates (fingerprint);
CREATE UNIQUE INDEX vpn_node_certificates_spki_uq ON vpn_node_certificates (spki_fingerprint);
CREATE UNIQUE INDEX vpn_node_certificates_serial_uq ON vpn_node_certificates (issuer, serial);
CREATE INDEX vpn_node_certificates_node_idx ON vpn_node_certificates (node_id, created_at DESC, id DESC);
CREATE INDEX vpn_node_certificates_revoked_by_idx ON vpn_node_certificates (revoked_by) WHERE revoked_by IS NOT NULL;

-- Heartbeat samples (time series, pruned after the retention period).
CREATE TABLE vpn_node_heartbeats (
    id                 bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id            uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    received_at        timestamptz NOT NULL DEFAULT now(),
    engine_status      text        NOT NULL,
    engine_message     text,
    cpu_percent        real        NOT NULL,
    memory_used_bytes  bigint      NOT NULL,
    memory_total_bytes bigint      NOT NULL,
    rx_bytes_per_sec   bigint      NOT NULL,
    tx_bytes_per_sec   bigint      NOT NULL,
    active_peers       integer     NOT NULL,
    uptime_seconds     bigint      NOT NULL,

    CONSTRAINT vpn_node_heartbeats_engine_status_valid CHECK (engine_status IN ('ok', 'degraded', 'down')),
    CONSTRAINT vpn_node_heartbeats_engine_message_length CHECK (engine_message IS NULL OR length(engine_message) BETWEEN 1 AND 200),
    CONSTRAINT vpn_node_heartbeats_cpu_range CHECK (cpu_percent BETWEEN 0 AND 100),
    CONSTRAINT vpn_node_heartbeats_memory_valid CHECK (memory_used_bytes >= 0 AND memory_total_bytes >= memory_used_bytes),
    CONSTRAINT vpn_node_heartbeats_rates_valid CHECK (rx_bytes_per_sec >= 0 AND tx_bytes_per_sec >= 0),
    CONSTRAINT vpn_node_heartbeats_peers_valid CHECK (active_peers >= 0),
    CONSTRAINT vpn_node_heartbeats_uptime_valid CHECK (uptime_seconds >= 0)
);

-- Matches the reads: latest sample and recent history, newest first.
CREATE INDEX vpn_node_heartbeats_node_idx ON vpn_node_heartbeats (node_id, received_at DESC, id DESC);
CREATE INDEX vpn_node_heartbeats_received_idx ON vpn_node_heartbeats (received_at);

-- +goose Down
DROP TABLE vpn_node_heartbeats;
DROP TABLE vpn_node_certificates;
DROP TABLE vpn_node_enrolment_tokens;
DROP TABLE vpn_node_status;
DROP TABLE vpn_nodes;
