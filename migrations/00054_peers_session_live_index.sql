-- Migration 00054: live session rows per node and engine (ADR-0048
-- Phase 3, plan section 1.3 gap 7)
--
-- The scheduler counts the live peers of every candidate node and engine
-- on each connect (internal/scheduler, candidateQuery). Fleet
-- installations do not count against max_peers (owner decision D3), and a
-- fleet node holds one row per eligible device (up to 65,532), so the
-- count moves to session rows only (Phase 3C) and reads this index
-- instead of vpn_peers_node_live_idx / vpn_peers_engine_live_idx, which
-- would also cover every fleet row.
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (see 00052).

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_session_live_idx;
CREATE INDEX CONCURRENTLY vpn_peers_session_live_idx ON vpn_peers (node_id, engine_id)
    WHERE scope = 'session' AND status IN ('provisioning', 'active', 'revoking');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_session_live_idx;
