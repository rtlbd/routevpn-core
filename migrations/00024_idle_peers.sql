-- Peers outlive a disconnect (ADR-0025).
--
-- Every peer added to or removed from a 3x-ui AmneziaWG inbound resets the
-- sessions of every client on it (measured: about 15 s for each change).
-- A disconnect therefore no longer removes the peer; peers nobody uses are
-- removed by the vpn_idle_peer_sweep task instead, with reason 'idle'.

-- +goose Up

-- When a connect last returned or created the peer. With the latest
-- handshake, this tells the sweep whether a peer is idle.
ALTER TABLE vpn_peers ADD COLUMN last_used_at timestamptz NOT NULL DEFAULT now();

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded', 'idle'
    ));

-- The sweep: active peers by last use, and each peer's latest handshake.
CREATE INDEX vpn_peers_active_last_used_idx ON vpn_peers (last_used_at) WHERE status = 'active';
CREATE INDEX vpn_sessions_peer_handshake_idx ON vpn_sessions (peer_id, last_handshake_at DESC);

-- +goose Down

-- Refuse rather than rewrite a revocation reason the earlier schema cannot
-- hold.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_peers WHERE revoke_reason = 'idle') THEN
        RAISE EXCEPTION 'migration 00024 down: peers revoked as idle exist';
    END IF;
END
$$;
-- +goose StatementEnd

DROP INDEX vpn_sessions_peer_handshake_idx;
DROP INDEX vpn_peers_active_last_used_idx;
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded'
    ));
ALTER TABLE vpn_peers DROP COLUMN last_used_at;
