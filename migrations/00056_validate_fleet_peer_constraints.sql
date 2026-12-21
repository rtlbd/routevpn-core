-- Migration 00056: validate the constraints of 00051 (ADR-0048 Phase 3)
--
-- 00051 added its CHECKs and foreign keys NOT VALID, so adding them took
-- no long lock; new writes have been checked since. VALIDATE CONSTRAINT
-- scans the existing rows holding only a SHARE UPDATE EXCLUSIVE lock on
-- vpn_peers / vpn_peer_events (reads and writes go on; the foreign keys
-- also take a ROW SHARE lock on vpn_fleet_pools). Each runs in this
-- migration's transaction; existing rows are session rows and satisfy
-- every rule.
--
-- Down does nothing: a validated constraint enforces exactly what a NOT
-- VALID one does for new writes, and 00051's Down drops them.

-- +goose Up
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_fleet_pool_id_fkey;
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_fleet_pool_v6_id_fkey;
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_scope_valid;
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_scope_pools_valid;
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_live_v6_has_any_pool;
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_revoke_reason_valid;
ALTER TABLE vpn_peer_events VALIDATE CONSTRAINT vpn_peer_events_event_valid;

-- +goose Down
-- Nothing to undo (see above).
