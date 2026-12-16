-- Migration 00040: what location- and health-aware auto placement reads
--
-- ADR-0040: when a customer asks for "auto", the scheduler prefers a nearby
-- region and, inside it, a node that is not overloaded. It needs each
-- node's position and smoothed load figures that the candidate query can
-- read without scanning the heartbeat history.
--
-- * vpn_nodes.latitude / longitude: the node's position (accurate to a
--   city is enough), set by administrators. Nullable: without one the
--   scheduler uses the centroid of the node's country. Both or neither
--   (vpn_nodes_position_pair), in range (vpn_nodes_latitude_range,
--   vpn_nodes_longitude_range; NaN is out of range).
-- * vpn_node_status load columns, written by every heartbeat in the
--   transaction that already updates the row (internal/nodes):
--   - cpu_ewma: exponentially weighted mean of cpu_percent (half-life
--     5 min), 0-100;
--   - memory_ratio: memory_used_bytes / memory_total_bytes of the latest
--     heartbeat, 0-1 (NULL when the Agent reports no total);
--   - uplink_ratio_ewma: the same mean of max(rx, tx) * 8 / (bandwidth_mbps
--     * 10^6), capped at 1;
--   - load_updated_at: the heartbeat that last updated the means (a gap of
--     more than 15 minutes starts them again from the next sample);
--   - booted_at: when the node last started (heartbeat receive time minus
--     uptime_seconds), for the slow start after a restart.
--   The two means and load_updated_at are set together
--   (vpn_node_status_load_consistency). Re-enrolment clears all five.
--
-- Adding nullable columns without a default changes no row. Every CHECK is
-- added NOT VALID (docs/database/migration-policy.md): every existing row
-- is NULL in the new columns and satisfies it, new and updated rows are
-- checked, and neither table is scanned under a lock. The previous release
-- neither reads nor writes the columns, so it runs against this schema
-- unchanged (its heartbeats leave the load figures as they are; they start
-- again after a gap). No new grant: routevpn_app already updates and
-- selects both tables' rows.

-- +goose Up

ALTER TABLE vpn_nodes
    ADD COLUMN latitude  double precision,
    ADD COLUMN longitude double precision;
ALTER TABLE vpn_nodes ADD CONSTRAINT vpn_nodes_position_pair
    CHECK ((latitude IS NULL) = (longitude IS NULL)) NOT VALID;
ALTER TABLE vpn_nodes ADD CONSTRAINT vpn_nodes_latitude_range
    CHECK (latitude IS NULL OR latitude BETWEEN -90 AND 90) NOT VALID;
ALTER TABLE vpn_nodes ADD CONSTRAINT vpn_nodes_longitude_range
    CHECK (longitude IS NULL OR longitude BETWEEN -180 AND 180) NOT VALID;

COMMENT ON COLUMN vpn_nodes.latitude IS 'Node position (WGS 84 degrees, city accuracy); NULL: the country centroid is used (ADR-0040)';
COMMENT ON COLUMN vpn_nodes.longitude IS 'Node position (WGS 84 degrees, city accuracy); NULL: the country centroid is used (ADR-0040)';

ALTER TABLE vpn_node_status
    ADD COLUMN cpu_ewma          real,
    ADD COLUMN memory_ratio      real,
    ADD COLUMN uplink_ratio_ewma real,
    ADD COLUMN load_updated_at   timestamptz,
    ADD COLUMN booted_at         timestamptz;
ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_cpu_ewma_range
    CHECK (cpu_ewma IS NULL OR cpu_ewma BETWEEN 0 AND 100) NOT VALID;
ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_memory_ratio_range
    CHECK (memory_ratio IS NULL OR memory_ratio BETWEEN 0 AND 1) NOT VALID;
ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_uplink_ratio_range
    CHECK (uplink_ratio_ewma IS NULL OR uplink_ratio_ewma BETWEEN 0 AND 1) NOT VALID;
ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_load_consistency
    CHECK ((cpu_ewma IS NULL) = (load_updated_at IS NULL)
       AND (uplink_ratio_ewma IS NULL) = (load_updated_at IS NULL)) NOT VALID;

COMMENT ON COLUMN vpn_node_status.cpu_ewma IS 'EWMA of heartbeat cpu_percent, half-life 5 min (ADR-0040)';
COMMENT ON COLUMN vpn_node_status.memory_ratio IS 'memory_used_bytes / memory_total_bytes of the latest heartbeat (ADR-0040)';
COMMENT ON COLUMN vpn_node_status.uplink_ratio_ewma IS 'EWMA of max(rx, tx) * 8 / (bandwidth_mbps * 10^6), capped at 1, half-life 5 min (ADR-0040)';
COMMENT ON COLUMN vpn_node_status.load_updated_at IS 'Heartbeat that last updated cpu_ewma and uplink_ratio_ewma';
COMMENT ON COLUMN vpn_node_status.booted_at IS 'When the node last started: heartbeat receive time minus uptime_seconds';

-- +goose Down

ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_load_consistency;
ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_uplink_ratio_range;
ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_memory_ratio_range;
ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_cpu_ewma_range;
ALTER TABLE vpn_node_status
    DROP COLUMN booted_at,
    DROP COLUMN load_updated_at,
    DROP COLUMN uplink_ratio_ewma,
    DROP COLUMN memory_ratio,
    DROP COLUMN cpu_ewma;

ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_longitude_range;
ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_latitude_range;
ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_position_pair;
ALTER TABLE vpn_nodes
    DROP COLUMN longitude,
    DROP COLUMN latitude;
