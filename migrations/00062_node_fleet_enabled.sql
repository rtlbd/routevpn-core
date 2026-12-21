-- Migration 00062: the operator's opt-in per fleet node (ADR-0048 Phase 3,
-- security review S1)
--
-- * vpn_nodes.fleet_enabled: an operator has opted the node into the fleet
--   (PUT /api/v1/admin/nodes/{nodeID}/fleet, permission nodes:write,
--   audited as admin.node_fleet_changed). Fleet eligibility requires it
--   (provisioning.FleetNotEnabled): a node that reports fleet_address.v1
--   gets no fleet installation until an operator enables it, and turning
--   it off revokes the node's installations (node_drained, priority 0,
--   at most 4,096 per node and minute), as for a disabled or draining
--   node. An Agent can therefore no longer make its node a fleet node by
--   itself.
--
-- A constant default adds the column without rewriting the table (no
-- long lock). Every existing node starts opted out: Phase 3 has not been
-- released, so no production node holds fleet installations; on a test
-- deployment that does, the reconciler revokes them until the operator
-- enables the node. The previous release neither reads nor writes the
-- column and runs against this schema unchanged. No new grant:
-- routevpn_app already updates vpn_nodes (00020 default privileges).

-- +goose Up

ALTER TABLE vpn_nodes ADD COLUMN fleet_enabled boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN vpn_nodes.fleet_enabled IS 'An operator opted the node into the fleet (ADR-0048, migration 00062); required for fleet eligibility. Turning it off revokes the node''s fleet installations.';

-- +goose Down

-- Refuse rather than silently forget an operator's opt-in: after a later
-- up every node would be opted out and its installations revoked. Turn
-- the nodes' fleet setting off first (the API, or as the owner).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_nodes WHERE fleet_enabled) THEN
        RAISE EXCEPTION 'migration 00062 down: nodes are opted into the fleet (vpn_nodes.fleet_enabled); turn it off first';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE vpn_nodes DROP COLUMN fleet_enabled;
