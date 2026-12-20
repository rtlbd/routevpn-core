-- Migration 00049: the node's last snapshot start, kept across sync leaves
--
-- The node gateway builds at most one revision sync snapshot per node per
-- minute (ADR-0048 Phase 2B), measured from vpn_node_sync.last_full_at. A
-- node that leaves revision sync loses its vpn_node_sync row, so a node that
-- alternated streams with and without Event.sync_status got a new row, and
-- with it an unlimited first snapshot, on every join.
--
-- * vpn_node_status.sync_snapshot_started_at: when the gateway last
--   started a snapshot of the node (database clock), written together with
--   vpn_node_sync.last_full_at. vpn_node_status has one row per node for
--   the node's lifetime, so the limit survives a leave; the gateway waits
--   for the later of the two timestamps.
--
-- A nullable column without a default changes no row. The previous release
-- neither reads nor writes it and runs against this schema unchanged (it
-- measures the limit from last_full_at only). No new grant: routevpn_app
-- already selects and updates this table's rows.

-- +goose Up

ALTER TABLE vpn_node_status ADD COLUMN sync_snapshot_started_at timestamptz;

-- +goose Down

ALTER TABLE vpn_node_status DROP COLUMN sync_snapshot_started_at;
