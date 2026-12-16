-- Migration 00039: permanent connection-probe peers
--
-- The connection probe (ADR-0030) used to add a temporary peer to the
-- node's inbound and remove it again. On 3x-ui every change of an
-- inbound's clients resets the sessions of all its clients for about 15 s
-- (ADR-0028), so a probe cost every customer on the inbound two outages
-- and live nodes could not be probed routinely. A probe peer now stays on
-- the node (ADR-0039): the first probe of a node adds it, later probes only
-- open a tunnel with it.
--
-- vpn_probe_peers: one row per node and engine (only "default" is
-- probed). id is the peer_id the Agent knows the peer by. The Core
-- generates the key pair; private_key_sealed is the X25519 private key
-- sealed with AES-256-GCM under a key derived from AUTH_TOTP_ENCRYPTION_KEY
-- (HKDF-SHA-256, label "routevpn probe peer private keys v1"), with the
-- row's id as additional data: nonce (12) || ciphertext (32) || tag (16) =
-- 60 bytes. address and address_v6 are the pool's probe addresses
-- (ipam.ProbeAddress) when the row was made; a row whose addresses no
-- longer match the pools (the pool changed) is left out of the node's
-- desired peers and replaced by the next probe. installed_at is set once
-- the Agent confirmed the peer; only nodes with an installed probe peer
-- are probed routinely. Rows go with the node.
--
-- A new table: the previous release neither reads nor writes it, so it
-- runs against this schema unchanged (its reconciliation leaves probe peers
-- out, and the Agent removes them; the next probe adds one again).
-- routevpn_app gets its privileges from the default privileges of
-- migration 00020.

-- +goose Up

CREATE TABLE vpn_probe_peers (
    id                 uuid        PRIMARY KEY,
    node_id            uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    engine_id          text        NOT NULL,
    public_key         bytea       NOT NULL,
    private_key_sealed bytea       NOT NULL,
    address            inet        NOT NULL,
    address_v6         inet,
    created_at         timestamptz NOT NULL DEFAULT now(),
    installed_at       timestamptz,

    CONSTRAINT vpn_probe_peers_node_engine_uq UNIQUE (node_id, engine_id),
    CONSTRAINT vpn_probe_peers_engine_id_valid CHECK (engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    CONSTRAINT vpn_probe_peers_public_key_length CHECK (octet_length(public_key) = 32),
    CONSTRAINT vpn_probe_peers_sealed_length CHECK (octet_length(private_key_sealed) = 60),
    CONSTRAINT vpn_probe_peers_address_v4 CHECK (family(address) = 4 AND masklen(address) = 32),
    CONSTRAINT vpn_probe_peers_address_v6 CHECK (
        address_v6 IS NULL OR (family(address_v6) = 6 AND masklen(address_v6) = 128))
);

COMMENT ON TABLE vpn_probe_peers IS
    'Permanent connection-probe peers, one per node and engine (ADR-0039); private_key_sealed per migration 00039.';

-- +goose Down

-- The keys only open tunnels for the probe, and the Agent removes peers the
-- Core no longer sends: dropping the table loses nothing a probe cannot
-- make again (at the cost of one session reset per node).
DROP TABLE vpn_probe_peers;
