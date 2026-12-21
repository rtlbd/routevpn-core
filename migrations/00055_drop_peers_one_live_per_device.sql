-- Migration 00055: drop the one-live-peer-per-device index (ADR-0048
-- Phase 3, plan section 5.3 step 1)
--
-- vpn_peers_one_live_per_device_uq (00013) allows one provisioning or
-- active row per device in total, which a device with fleet installations
-- on several nodes cannot satisfy. Its replacement for session rows,
-- vpn_peers_one_live_session_per_device_uq, exists since 00052, so session
-- rows stay exactly as constrained as before. Dropped CONCURRENTLY outside
-- a transaction, so peer writes are not blocked.
--
-- Down builds the old index again, which fails while a device has more
-- than one live row; it therefore refuses first while any fleet row
-- exists (as 00051's Down does). IF EXISTS / the DROP before the build
-- make a re-run after a failed build safe (see 00052).

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_per_device_uq;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_peers WHERE scope <> 'session') THEN
        RAISE EXCEPTION 'migration 00055 down: fleet installations exist; remove them first';
    END IF;
END
$$;
-- +goose StatementEnd
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_one_live_per_device_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_peers_one_live_per_device_uq ON vpn_peers (device_id)
    WHERE status IN ('provisioning', 'active');
