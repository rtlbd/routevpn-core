-- Migration 00038: the node's latency in its heartbeats
--
-- An Agent reports how long its previous Heartbeat call took
-- (HeartbeatRequest.previous_round_trip): the node's round trip to the
-- Core. The dashboard shows it as the node's latency.
--
-- * vpn_node_heartbeats.round_trip_ms: nullable. NULL when the Agent did
--   not report one (an older Agent, the first heartbeat after it starts, or
--   after a failed call). The application validates 0-60000 ms
--   (internal/nodes); the CHECK is a second guard.
-- * The CHECK is NOT VALID (docs/database/migration-policy.md): every
--   existing row is NULL and satisfies it, new rows are checked, and the
--   table is not scanned under a lock.
--
-- Adding a nullable column without a default changes no row. The previous
-- release neither reads nor writes the column, so it runs against this
-- schema unchanged. No new grant: routevpn_app already inserts and selects
-- the table's rows.

-- +goose Up

ALTER TABLE vpn_node_heartbeats ADD COLUMN round_trip_ms integer;
ALTER TABLE vpn_node_heartbeats ADD CONSTRAINT vpn_node_heartbeats_round_trip_valid
    CHECK (round_trip_ms IS NULL OR round_trip_ms BETWEEN 0 AND 60000) NOT VALID;

-- +goose Down

ALTER TABLE vpn_node_heartbeats DROP CONSTRAINT vpn_node_heartbeats_round_trip_valid;
ALTER TABLE vpn_node_heartbeats DROP COLUMN round_trip_ms;
