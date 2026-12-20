-- Migration 00057: when a node gained and lost the fleet capability
-- (ADR-0048 Phase 3, plan section 12 "capability flapping")
--
-- A node is a fleet node while its Agent reports the capability
-- fleet_address.v1 (provisioning.FleetNodeStates). Losing it removes the
-- node's fleet installations (up to 65,532 peers), so a capability that
-- disappears for a moment (an Agent restart, a rollback and a quick
-- roll-forward) must not count: the node stays fleet-capable for
-- provisioning.FleetCapabilityHysteresis (10 minutes) after the first
-- heartbeat without it.
--
-- * vpn_node_status.fleet_capable_since: the heartbeat (database clock)
--   that started the node's current fleet-capable period; kept while the
--   capability is reported, and when it comes back within the hysteresis.
--   NULL: never reported.
-- * vpn_node_status.fleet_capable_lost_at: the first heartbeat without the
--   capability since it was last reported; NULL while it is reported.
--   The node is fleet-capable while fleet_capable_since is set and
--   fleet_capable_lost_at is NULL or less than the hysteresis ago.
--
-- Written by the heartbeat (nodes.Service.Heartbeat). One row per node, so
-- the CHECK is validated at once. Nullable columns without a default
-- change no row; the previous release neither reads nor writes them and
-- runs against this schema unchanged (its heartbeats leave them as they
-- are, so a node becomes fleet-capable only once this release handles its
-- heartbeats). No new grant: routevpn_app already selects and updates this
-- table's rows.

-- +goose Up

ALTER TABLE vpn_node_status
    ADD COLUMN fleet_capable_since timestamptz,
    ADD COLUMN fleet_capable_lost_at timestamptz;

ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_fleet_capability_valid CHECK (
    fleet_capable_lost_at IS NULL OR fleet_capable_since IS NOT NULL);

COMMENT ON COLUMN vpn_node_status.fleet_capable_since IS 'Start of the node''s current fleet_address.v1 period (heartbeat, database clock); NULL if never reported (ADR-0048 Phase 3, migration 00057).';
COMMENT ON COLUMN vpn_node_status.fleet_capable_lost_at IS 'First heartbeat without fleet_address.v1 since it was last reported; NULL while reported. The node stays fleet-capable for 10 minutes after it.';

-- +goose Down

ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_fleet_capability_valid;
ALTER TABLE vpn_node_status
    DROP COLUMN fleet_capable_lost_at,
    DROP COLUMN fleet_capable_since;
