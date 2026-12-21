-- Migration 00051: fleet installations on vpn_peers (ADR-0048 Phase 3,
-- plan section 5.3 step 1 "expand"; owner decisions D1, D3, D9 and D11)
--
-- A vpn_peers row stays one device key on one node's engine. Phase 3 adds
-- a second kind of row, scope 'fleet': one installation per (device,
-- eligible fleet node, engine), whose address is the device's fleet
-- address (device_addresses, 00050) and whose pool is a fleet pool, not a
-- node's ip_pools row. Today's rows are scope 'session' and keep their
-- meaning: one live row per device, a per-node pool and address.
--
-- * scope: 'session' (default; every existing row) or 'fleet'.
-- * fleet_pool_id, fleet_pool_v6_id: the fleet pools of a fleet row's
--   IPv4 and IPv6 address (FK, ON DELETE RESTRICT: fleet pools are never
--   deleted). NULL on session rows.
-- * not_after: when the node must stop accepting the peer on its own
--   (Peer.not_after in the Agent protocol); for a fleet row the exact
--   subscriptions.ends_at (D9). Written from Phase 3D; NULL means no local
--   expiry, as today.
-- * pool_id becomes nullable: a fleet row has no per-node pool. Session
--   rows keep it set (vpn_peers_scope_pools_valid).
-- * vpn_peers_live_v6_has_pool is replaced by vpn_peers_live_v6_has_any_pool,
--   which also accepts a live IPv6 address from the fleet IPv6 pool.
-- * Revocation reasons node_drained (the node left the fleet: drained or
--   disabled) and fleet_disabled (VPN_FLEET_MODE turned off), and the
--   peer event 'renewed' (not_after moved by a renewal, Phase 3D).
--
-- Every new or replaced CHECK and both foreign keys are added NOT VALID
-- (docs/database/migration-policy.md): the existing rows satisfy them
-- (scope 'session', pool_id set, fleet columns NULL) and new writes are
-- checked at once; migration 00056 validates them. Adding columns that
-- are nullable or have a constant default rewrites no row, and DROP NOT
-- NULL changes only the catalogue.
--
-- Uniqueness per scope (one live session row per device, one live fleet
-- row per device, node and engine) needs new partial indexes, built
-- CONCURRENTLY one per migration (00052-00055). Until 00055 drops it, the
-- old vpn_peers_one_live_per_device_uq still allows one live row per
-- device in total; no fleet row is written before then.
--
-- The previous release neither reads nor writes the new columns and runs
-- against this schema unchanged while every row is a session row. It
-- cannot read a fleet row (it scans pool_id into a non-null value), so
-- VPN_FLEET_MODE must stay off until every replica runs the release that
-- reads them (docs/operations/configuration.md).

-- +goose Up

ALTER TABLE vpn_peers
    ADD COLUMN scope            text NOT NULL DEFAULT 'session',
    ADD COLUMN fleet_pool_id    uuid,
    ADD COLUMN fleet_pool_v6_id uuid,
    ADD COLUMN not_after        timestamptz;

ALTER TABLE vpn_peers ALTER COLUMN pool_id DROP NOT NULL;

ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_fleet_pool_id_fkey
    FOREIGN KEY (fleet_pool_id) REFERENCES vpn_fleet_pools (id) ON DELETE RESTRICT NOT VALID;
ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_fleet_pool_v6_id_fkey
    FOREIGN KEY (fleet_pool_v6_id) REFERENCES vpn_fleet_pools (id) ON DELETE RESTRICT NOT VALID;

ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_scope_valid CHECK (scope IN ('session', 'fleet')) NOT VALID;

-- A session row has its per-node IPv4 pool and no fleet pool; a fleet row
-- has the fleet IPv4 pool and no per-node pool. A fleet IPv6 pool implies
-- an IPv6 address (as vpn_peers_v6_pool_needs_address does for pool_v6_id).
ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_scope_pools_valid CHECK (
    CASE scope
        WHEN 'session' THEN pool_id IS NOT NULL AND fleet_pool_id IS NULL AND fleet_pool_v6_id IS NULL
        WHEN 'fleet' THEN pool_id IS NULL AND pool_v6_id IS NULL AND fleet_pool_id IS NOT NULL
            AND (fleet_pool_v6_id IS NULL OR address_v6 IS NOT NULL)
        ELSE false
    END) NOT VALID;

-- A live IPv6 address belongs to a pool: the node's (session) or the
-- fleet's (fleet). Replaces vpn_peers_live_v6_has_pool (00023), which knew
-- only pool_v6_id.
ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_live_v6_has_any_pool CHECK (
    address_v6 IS NULL OR pool_v6_id IS NOT NULL OR fleet_pool_v6_id IS NOT NULL
    OR status NOT IN ('provisioning', 'active', 'revoking')) NOT VALID;
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_live_v6_has_pool;

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded', 'idle',
        'node_decommissioned', 'node_drained', 'fleet_disabled'
    )) NOT VALID;

ALTER TABLE vpn_peer_events DROP CONSTRAINT vpn_peer_events_event_valid,
    ADD CONSTRAINT vpn_peer_events_event_valid CHECK (event IN (
        'requested', 'activated', 'revoke_requested', 'revoked', 'failed', 'command_failed', 'reconciled', 'renewed'
    )) NOT VALID;

COMMENT ON COLUMN vpn_peers.scope IS 'session: today''s one live peer per device on a per-node pool; fleet: one installation per (device, fleet node, engine) with the device''s fleet address (ADR-0048 Phase 3, migration 00051).';
COMMENT ON COLUMN vpn_peers.not_after IS 'When the node stops accepting the peer on its own (Peer.not_after); for fleet rows the subscription''s ends_at. NULL: no local expiry.';

-- No new table: the columns inherit routevpn_app's row privileges on
-- vpn_peers and vpn_peer_events (00020).

-- +goose Down

-- Refuse rather than silently drop installations, reasons or events the
-- earlier schema cannot hold. Fleet rows must be gone first (turn
-- VPN_FLEET_MODE off and let the revocations finish; peers are never
-- deleted by the application, so an operator removes them as the owner).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_peers WHERE scope <> 'session' OR pool_id IS NULL)
       OR EXISTS (SELECT 1 FROM vpn_peers WHERE revoke_reason IN ('node_drained', 'fleet_disabled'))
       OR EXISTS (SELECT 1 FROM vpn_peer_events WHERE event = 'renewed') THEN
        RAISE EXCEPTION 'migration 00051 down: fleet installations, the revoke reasons node_drained or fleet_disabled, or renewed peer events exist; remove them first';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE vpn_peer_events DROP CONSTRAINT vpn_peer_events_event_valid,
    ADD CONSTRAINT vpn_peer_events_event_valid CHECK (event IN (
        'requested', 'activated', 'revoke_requested', 'revoked', 'failed', 'command_failed', 'reconciled'
    ));

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded', 'idle',
        'node_decommissioned'
    ));

ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_live_v6_has_pool CHECK (
    address_v6 IS NULL OR pool_v6_id IS NOT NULL OR status NOT IN ('provisioning', 'active', 'revoking'));
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_live_v6_has_any_pool;

ALTER TABLE vpn_peers
    DROP CONSTRAINT vpn_peers_scope_pools_valid,
    DROP CONSTRAINT vpn_peers_scope_valid,
    DROP CONSTRAINT vpn_peers_fleet_pool_v6_id_fkey,
    DROP CONSTRAINT vpn_peers_fleet_pool_id_fkey;

ALTER TABLE vpn_peers ALTER COLUMN pool_id SET NOT NULL;

ALTER TABLE vpn_peers
    DROP COLUMN not_after,
    DROP COLUMN fleet_pool_v6_id,
    DROP COLUMN fleet_pool_id,
    DROP COLUMN scope;
