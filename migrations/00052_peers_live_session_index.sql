-- Migration 00052: one live session row per device (ADR-0048 Phase 3,
-- plan section 5.3 step 1)
--
-- The replacement of vpn_peers_one_live_per_device_uq (00013), narrowed
-- to scope 'session': a device still has at most one provisioning or
-- active session peer, while its fleet installations (00051) are bounded
-- per node by 00053. The old index is dropped by 00055, only after this
-- one exists; until then both apply and no fleet row exists, so building
-- it cannot find a duplicate.
--
-- Built CONCURRENTLY (vpn_peers is large; a plain build would block peer
-- writes), so goose runs this migration outside a transaction. The DROP
-- first makes a re-run safe: a concurrent build that failed half way
-- leaves an INVALID index of the same name behind, which is removed and
-- built again (docs/database/migration-policy.md).

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_session_per_device_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_peers_one_live_session_per_device_uq ON vpn_peers (device_id)
    WHERE scope = 'session' AND status IN ('provisioning', 'active');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_session_per_device_uq;
