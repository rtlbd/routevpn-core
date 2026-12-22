-- Migration 00068: drop the all-time unique index on node names
--
-- vpn_nodes_name_active_uq (00067) keeps names unique among the nodes
-- that are not decommissioned; this drops vpn_nodes_name_uq (00011), so a
-- new node may take the name of a decommissioned one. Dropped
-- CONCURRENTLY outside a transaction, so node writes are not blocked.
--
-- The previous release maps a duplicate name to 409 only by the name
-- vpn_nodes_name_uq: while it still runs against this schema, a duplicate
-- name of an active node answers 500 instead (nothing is written).
--
-- Down builds the old index again, which fails while two nodes share a
-- name; it therefore refuses first while any do (as 00055's Down does).
-- The DROP before the build makes a re-run after a failed build safe.

-- +goose NO TRANSACTION

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS vpn_nodes_name_uq;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_nodes GROUP BY name HAVING count(*) > 1) THEN
        RAISE EXCEPTION 'migration 00068 down: two or more nodes share a name; rename them first';
    END IF;
END
$$;
-- +goose StatementEnd
DROP INDEX CONCURRENTLY IF EXISTS vpn_nodes_name_uq;
CREATE UNIQUE INDEX CONCURRENTLY vpn_nodes_name_uq ON vpn_nodes (name);
