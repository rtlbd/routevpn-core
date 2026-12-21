-- Migration 00058: one live fleet installation per address on a node's
-- engine (ADR-0048 Phase 3, step 3C)
--
-- A fleet installation's address is its device's fleet address
-- (device_addresses, 00050), not an address from a per-node pool, so the
-- per-pool guard vpn_peers_live_address_uq (00013; pool_id is NULL on
-- fleet rows) does not apply to it. The Agent refuses a peer whose address
-- another peer of the engine holds, and the engine would otherwise move a
-- duplicate address to the newest peer silently (ADR-0048 decision 9), so
-- the database refuses two provisioning or active fleet rows with one
-- address on one engine of one node.
--
-- The guard covers provisioning and active rows, as
-- vpn_peers_one_live_per_device_node_engine_uq (00053) does: a revoking
-- row is a remove in every desired state the node is sent, so it never
-- holds its address on the node next to a newer installation, and a
-- device whose key is rotated gets its new installation, with the same
-- fleet address, while the old one is still being removed. Addresses of
-- different devices cannot meet here as long as fleet IPAM holds: an
-- address is released only when none of the device's installations is
-- live, revoking included, and then kept in quarantine.
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (docs/database/migration-policy.md). No fleet
-- row exists before Phase 3D, so the index starts empty.

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_fleet_live_address_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_peers_fleet_live_address_uq ON vpn_peers (node_id, engine_id, address)
    WHERE scope = 'fleet' AND status IN ('provisioning', 'active');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_fleet_live_address_uq;
