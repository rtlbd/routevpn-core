-- Migration 00053: one live fleet installation per device, node and engine
-- (ADR-0048 Phase 3, plan section 5.3 step 1)
--
-- A device has at most one provisioning or active fleet row on each
-- engine of each node (vpn_peers_one_live_per_device_node_engine_uq). No
-- fleet row exists yet, so the index starts empty.
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (see 00052).

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_per_device_node_engine_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_peers_one_live_per_device_node_engine_uq ON vpn_peers (device_id, node_id, engine_id)
    WHERE scope = 'fleet' AND status IN ('provisioning', 'active');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_per_device_node_engine_uq;
