-- Migration 00060: live fleet installations by local expiry (ADR-0048
-- Phase 3, step 3D)
--
-- A fleet installation carries not_after, the subscription's ends_at
-- (decision 37); the Agent removes it on its own at that time. A renewal
-- moves not_after (vpn.fleet_reconcile_device and the 15-minute renewal
-- sweep). The worker checks every minute for live installations whose
-- not_after is less than an hour away while their subscription runs
-- longer (routevpn_vpn_fleet_renewal_late, alert RouteVPNFleetRenewalLate):
-- without this index that check would read every live fleet row (up to
-- about 1.3 million at 65,000 devices and 20 nodes).
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (docs/database/migration-policy.md). Session
-- rows have no not_after and are not covered.

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_fleet_not_after_idx;
CREATE INDEX CONCURRENTLY vpn_peers_fleet_not_after_idx ON vpn_peers (not_after)
    WHERE scope = 'fleet' AND status IN ('provisioning', 'active');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_peers_fleet_not_after_idx;
