-- Migration 00066: the kind of a node's one-command setup (ADR-0030
-- amendment 2026-12-21, ADR-0048 decision 55)
--
-- * vpn_nodes.setup_kind: how POST /api/v1/admin/nodes/setup installs the
--   node's server: 'standard' (3x-ui and the Agent with a Core-chosen IPv4
--   pool, as before) or 'fleet' (the Agent with one AmneziaWG engine on
--   the IPv4 fleet range 10.200.0.0/16 and no pool). NULL for a node
--   created with POST /api/v1/admin/nodes and for every node set up before
--   this migration. Fixed at setup. A 'fleet' node needs no pool for a new
--   setup command, gets none from IPAM, and is opted into the fleet
--   (fleet_enabled) by the probe that auto-enables it.
--
-- A nullable column without a default adds no table rewrite; the CHECK
-- reads every row of vpn_nodes once (a small table: one row per server).
-- The previous release neither reads nor writes the column and runs
-- against this schema unchanged. No new grant: routevpn_app already
-- inserts into and updates vpn_nodes (00020 default privileges).

-- +goose Up

ALTER TABLE vpn_nodes ADD COLUMN setup_kind text
    CONSTRAINT vpn_nodes_setup_kind_valid CHECK (setup_kind IN ('standard', 'fleet'));

COMMENT ON COLUMN vpn_nodes.setup_kind IS 'How the one-command setup installs the node''s server: standard (3x-ui, Core-chosen IPv4 pool) or fleet (Agent with one AmneziaWG engine on the IPv4 fleet range, no pool; ADR-0048 decision 55, migration 00066). NULL for nodes created without the setup or before 00066. Fixed at setup.';

-- +goose Down

-- Forgets the kinds: afterwards a fleet node is an ordinary one to the
-- Core (a new setup command needs a pool; a pending auto-enable no longer
-- opts it into the fleet). Nothing else depends on the column.
ALTER TABLE vpn_nodes DROP COLUMN setup_kind;
