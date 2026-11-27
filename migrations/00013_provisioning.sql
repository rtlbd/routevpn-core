-- Migration 00013: VPN provisioning — engine info, IP pools, peers, the
-- Agent command mailbox, peer history and sessions
--
-- A peer is one device key configured on one node with one tunnel address.
-- Its status follows the control-plane state machine
-- (docs/architecture/control-plane.md); `generation` increases with every
-- change of desired state and fences commands on the Agent. Commands to
-- Agents go through agent_commands: workers insert them, the node gateway
-- that holds the node's Connect stream delivers them and stores the result.
-- See docs/modules/vpn-provisioning.md, ipam.md, scheduler.md, sessions.md.

-- +goose Up

-- What the Agent reports about its VPN engine (Heartbeat). The client
-- configuration uses the server public key and the obfuscation parameters.
CREATE TABLE vpn_node_engines (
    node_id           uuid        PRIMARY KEY REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    kind              text        NOT NULL,
    server_public_key bytea       NOT NULL,
    listen_port       integer     NOT NULL,
    -- The engine's IPv4 tunnel subnet; peers are placed on the node only
    -- while its address pool equals it.
    ipv4_subnet       cidr        NOT NULL,
    -- Engine-specific parameters (AmneziaWG obfuscation), validated by the
    -- application before they are stored.
    params            jsonb       NOT NULL DEFAULT '{}',
    reported_at       timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT vpn_node_engines_kind_valid CHECK (kind IN ('amneziawg')),
    CONSTRAINT vpn_node_engines_key_length CHECK (octet_length(server_public_key) = 32),
    CONSTRAINT vpn_node_engines_port_range CHECK (listen_port BETWEEN 1 AND 65535),
    CONSTRAINT vpn_node_engines_subnet_v4 CHECK (family(ipv4_subnet) = 4),
    CONSTRAINT vpn_node_engines_params_object CHECK (jsonb_typeof(params) = 'object'),
    CONSTRAINT vpn_node_engines_params_size CHECK (octet_length(params::text) <= 8192)
);

-- A full Reconcile command must fit one 4 MiB gRPC message (about 95 bytes
-- per peer), so a node holds at most 20 000 peers (was 100 000 in 00011).
ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_max_peers_range,
    ADD CONSTRAINT vpn_nodes_max_peers_range CHECK (max_peers BETWEEN 1 AND 20000);

-- Which gateway holds the node's Connect stream (refreshed while open).
ALTER TABLE vpn_node_status
    ADD COLUMN stream_gateway text,
    ADD COLUMN stream_seen_at timestamptz,
    ADD CONSTRAINT vpn_node_status_stream_consistency CHECK ((stream_gateway IS NULL) = (stream_seen_at IS NULL)),
    ADD CONSTRAINT vpn_node_status_stream_gateway_length CHECK (stream_gateway IS NULL OR length(stream_gateway) BETWEEN 1 AND 200);

-- Tunnel address pools, one IPv4 pool per node for now (the schema keeps
-- the family so IPv6 pools can be added without rework).
CREATE TABLE ip_pools (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id    uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    family     smallint    NOT NULL,
    cidr       cidr        NOT NULL,
    created_by uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT ip_pools_family_supported CHECK (family = 4),
    CONSTRAINT ip_pools_family_matches CHECK (family(cidr) = family),
    -- /16 … /29: at least 5 usable addresses, at most 65 533.
    CONSTRAINT ip_pools_prefix_range CHECK (masklen(cidr) BETWEEN 16 AND 29)
);

CREATE UNIQUE INDEX ip_pools_node_family_uq ON ip_pools (node_id, family);
CREATE INDEX ip_pools_created_by_idx ON ip_pools (created_by) WHERE created_by IS NOT NULL;

CREATE TRIGGER ip_pools_set_updated_at
    BEFORE UPDATE ON ip_pools
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE vpn_peers (
    id                  uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    device_id           uuid        NOT NULL REFERENCES devices (id) ON DELETE RESTRICT,
    device_key_id       uuid        NOT NULL REFERENCES device_keys (id) ON DELETE RESTRICT,
    node_id             uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE RESTRICT,
    pool_id             uuid        NOT NULL REFERENCES ip_pools (id) ON DELETE RESTRICT,
    address             inet        NOT NULL,
    status              text        NOT NULL DEFAULT 'provisioning',
    generation          bigint      NOT NULL DEFAULT 1,
    applied_generation  bigint      NOT NULL DEFAULT 0,
    revoke_reason       text,
    last_error          text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    activated_at        timestamptz,
    revoke_requested_at timestamptz,
    revoked_at          timestamptz,

    CONSTRAINT vpn_peers_status_valid CHECK (status IN ('provisioning', 'active', 'revoking', 'revoked', 'failed')),
    CONSTRAINT vpn_peers_address_host CHECK (family(address) = 4 AND masklen(address) = 32),
    CONSTRAINT vpn_peers_generation_positive CHECK (generation >= 1 AND applied_generation >= 0 AND applied_generation <= generation),
    CONSTRAINT vpn_peers_activated_consistency CHECK (status <> 'active' OR activated_at IS NOT NULL),
    CONSTRAINT vpn_peers_revoke_consistency CHECK (
        (status IN ('revoking', 'revoked')) = (revoke_requested_at IS NOT NULL)
        AND (status IN ('revoking', 'revoked')) = (revoke_reason IS NOT NULL)
    ),
    CONSTRAINT vpn_peers_revoked_consistency CHECK ((status = 'revoked') = (revoked_at IS NOT NULL)),
    CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted'
    )),
    CONSTRAINT vpn_peers_last_error_length CHECK (last_error IS NULL OR length(last_error) BETWEEN 1 AND 500)
);

-- One live peer per device; addresses unique among peers that may still
-- exist on the node (quarantine of released addresses is enforced by IPAM).
CREATE UNIQUE INDEX vpn_peers_one_live_per_device_uq ON vpn_peers (device_id) WHERE status IN ('provisioning', 'active');
CREATE UNIQUE INDEX vpn_peers_live_address_uq ON vpn_peers (pool_id, address) WHERE status IN ('provisioning', 'active', 'revoking');
CREATE INDEX vpn_peers_node_live_idx ON vpn_peers (node_id, status) WHERE status IN ('provisioning', 'active', 'revoking');
CREATE INDEX vpn_peers_pool_released_idx ON vpn_peers (pool_id, address) WHERE status IN ('revoked', 'failed');
CREATE INDEX vpn_peers_user_idx ON vpn_peers (user_id, created_at DESC);
CREATE INDEX vpn_peers_device_idx ON vpn_peers (device_id, created_at DESC);
CREATE INDEX vpn_peers_device_key_idx ON vpn_peers (device_key_id);
CREATE INDEX vpn_peers_node_idx ON vpn_peers (node_id, created_at DESC);

CREATE TRIGGER vpn_peers_set_updated_at
    BEFORE UPDATE ON vpn_peers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Peer history (state changes and command outcomes).
CREATE TABLE vpn_peer_events (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    peer_id     uuid        NOT NULL REFERENCES vpn_peers (id) ON DELETE CASCADE,
    event       text        NOT NULL,
    from_status text,
    to_status   text        NOT NULL,
    generation  bigint      NOT NULL,
    detail      text,
    created_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT vpn_peer_events_event_valid CHECK (event IN (
        'requested', 'activated', 'revoke_requested', 'revoked', 'failed', 'command_failed', 'reconciled'
    )),
    CONSTRAINT vpn_peer_events_detail_length CHECK (detail IS NULL OR length(detail) BETWEEN 1 AND 500)
);

CREATE INDEX vpn_peer_events_peer_idx ON vpn_peer_events (peer_id, id);

-- Commands for Agents (mailbox between workers and the node gateway).
CREATE TABLE agent_commands (
    id            uuid        PRIMARY KEY,
    node_id       uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    kind          text        NOT NULL,
    -- Serialized routevpn.agent.v1.ConnectResponse.
    message       bytea       NOT NULL,
    status        text        NOT NULL DEFAULT 'pending',
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    sent_at       timestamptz,
    sent_by       text,
    completed_at  timestamptz,
    result_status text,
    -- Serialized routevpn.agent.v1.CommandResult.
    result        bytea,

    CONSTRAINT agent_commands_kind_valid CHECK (kind IN ('ensure_peer', 'revoke_peer', 'reconcile')),
    CONSTRAINT agent_commands_status_valid CHECK (status IN ('pending', 'sent', 'completed', 'expired')),
    CONSTRAINT agent_commands_message_size CHECK (octet_length(message) BETWEEN 1 AND 4194304),
    CONSTRAINT agent_commands_expiry_valid CHECK (expires_at > created_at),
    CONSTRAINT agent_commands_sent_consistency CHECK ((sent_at IS NULL) = (sent_by IS NULL)),
    CONSTRAINT agent_commands_completed_consistency CHECK (
        (status = 'completed') = (completed_at IS NOT NULL)
        AND (completed_at IS NULL) = (result_status IS NULL)
        AND (completed_at IS NULL) = (result IS NULL)
    ),
    CONSTRAINT agent_commands_result_status_valid CHECK (result_status IS NULL OR result_status IN (
        'ok', 'invalid_argument', 'unavailable', 'failed_precondition', 'internal'
    )),
    CONSTRAINT agent_commands_result_size CHECK (result IS NULL OR octet_length(result) <= 4194304)
);

CREATE INDEX agent_commands_pending_idx ON agent_commands (node_id, created_at) WHERE status = 'pending';
CREATE INDEX agent_commands_created_idx ON agent_commands (created_at);

-- VPN sessions from handshake telemetry (never from provisioning success).
CREATE TABLE vpn_sessions (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    peer_id           uuid        NOT NULL REFERENCES vpn_peers (id) ON DELETE RESTRICT,
    user_id           uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    device_id         uuid        NOT NULL REFERENCES devices (id) ON DELETE RESTRICT,
    node_id           uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE RESTRICT,
    started_at        timestamptz NOT NULL,
    last_handshake_at timestamptz NOT NULL,
    ended_at          timestamptz,
    end_reason        text,

    CONSTRAINT vpn_sessions_handshake_order CHECK (last_handshake_at >= started_at),
    CONSTRAINT vpn_sessions_end_consistency CHECK ((ended_at IS NULL) = (end_reason IS NULL)),
    CONSTRAINT vpn_sessions_end_order CHECK (ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT vpn_sessions_end_reason_valid CHECK (end_reason IS NULL OR end_reason IN ('timeout', 'peer_revoked'))
);

-- At most one open session per peer.
CREATE UNIQUE INDEX vpn_sessions_one_open_per_peer_uq ON vpn_sessions (peer_id) WHERE ended_at IS NULL;
CREATE INDEX vpn_sessions_open_handshake_idx ON vpn_sessions (last_handshake_at) WHERE ended_at IS NULL;
CREATE INDEX vpn_sessions_user_idx ON vpn_sessions (user_id, started_at DESC);
CREATE INDEX vpn_sessions_node_idx ON vpn_sessions (node_id, started_at DESC);
CREATE INDEX vpn_sessions_device_idx ON vpn_sessions (device_id);

-- +goose Down
DROP TABLE vpn_sessions;
DROP TABLE agent_commands;
DROP TABLE vpn_peer_events;
DROP TABLE vpn_peers;
DROP TABLE ip_pools;
ALTER TABLE vpn_node_status
    DROP CONSTRAINT vpn_node_status_stream_gateway_length,
    DROP CONSTRAINT vpn_node_status_stream_consistency,
    DROP COLUMN stream_seen_at,
    DROP COLUMN stream_gateway;
DROP TABLE vpn_node_engines;
ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_max_peers_range,
    ADD CONSTRAINT vpn_nodes_max_peers_range CHECK (max_peers BETWEEN 1 AND 100000);
