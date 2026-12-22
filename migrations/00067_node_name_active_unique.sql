-- Migration 00067: node names unique among nodes that are not
-- decommissioned
--
-- vpn_nodes_name_uq (00011) keeps a name unique across every node ever
-- created. A node that customers used cannot be deleted, only
-- decommissioned (its peers, sessions and usage stay), so its name stayed
-- taken for good and a replacement server could not reuse it. This index
-- keeps names unique among the nodes that are not decommissioned; 00068
-- then drops vpn_nodes_name_uq, which frees the names of decommissioned
-- nodes. A decommissioned node keeps its name (its history, the audit log
-- and the admin list still show it). No query looks a node up by name:
-- nodes are identified by ID everywhere, their certificates included.
--
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe (docs/database/migration-policy.md). Both
-- indexes hold until 00068, so the previous release runs against this
-- schema unchanged.

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_nodes_name_active_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_nodes_name_active_uq ON vpn_nodes (name)
    WHERE decommissioned_at IS NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS vpn_nodes_name_active_uq;
