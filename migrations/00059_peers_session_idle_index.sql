-- Migration 00059: active session rows by idle clock (ADR-0048 Phase 3,
-- step 3D)
--
-- The idle peer sweep (provisioning.SweepIdlePeers, every 5 minutes)
-- revokes active session peers whose idle clock (last_used_at) is older
-- than VPN_PEER_IDLE_TTL. It read vpn_peers_active_last_used_idx (00024),
-- which covers every active row: once fleet installations exist (up to
-- 65,532 per fleet node, their last_used_at set when they were created and
-- not moved by handshakes) the sweep would walk all of them in
-- last_used_at order on every run, only to drop them with the scope
-- filter. This index covers active session rows only; its predicate
-- matches the sweep's (TestIdleSweepUsesTheSessionIndex checks the plan).
-- vpn_peers_active_last_used_idx stays: the previous release's sweep reads
-- it, and it can be dropped in a later release.
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (docs/database/migration-policy.md).

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_session_active_last_used_idx;
CREATE INDEX CONCURRENTLY vpn_peers_session_active_last_used_idx ON vpn_peers (last_used_at)
    WHERE status = 'active' AND scope = 'session';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_session_active_last_used_idx;
