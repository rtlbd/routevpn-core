-- Migration 00040: the node's host details (load, swap, disk, system)
--
-- Agents from 0.1.3 report their host's load, swap and root filesystem
-- with every heartbeat (NodeMetrics.host) and facts about the host and its
-- software (HeartbeatRequest.host_info). The dashboard shows them on the
-- node page and in the node list.
--
-- * vpn_node_heartbeats: load_1m, load_5m, load_15m, swap_used_bytes,
--   swap_total_bytes, disk_used_bytes, disk_total_bytes. Nullable; all NULL
--   when the Agent did not report them (an older Agent, or one that could
--   not read all of them). The application validates them
--   (internal/nodes); the CHECKs are a second guard and are NOT VALID
--   (docs/database/migration-policy.md): existing rows are all NULL and
--   satisfy them, new rows are checked, and the table is not scanned under
--   a lock.
-- * vpn_node_status: os_name, kernel_release, architecture, cpu_model,
--   cpu_cores, panel_version, xray_version: the latest heartbeat's host
--   facts, NULL when it reported none. One row per node, so the CHECKs are
--   validated at once.
--
-- Adding nullable columns without a default changes no row. The previous
-- release neither reads nor writes them, so it runs against this schema
-- unchanged (its heartbeats leave them NULL). No new grant: routevpn_app
-- already inserts, selects and updates these tables' rows.

-- +goose Up

ALTER TABLE vpn_node_heartbeats
    ADD COLUMN load_1m real,
    ADD COLUMN load_5m real,
    ADD COLUMN load_15m real,
    ADD COLUMN swap_used_bytes bigint,
    ADD COLUMN swap_total_bytes bigint,
    ADD COLUMN disk_used_bytes bigint,
    ADD COLUMN disk_total_bytes bigint;

ALTER TABLE vpn_node_heartbeats ADD CONSTRAINT vpn_node_heartbeats_host_complete CHECK (
    (load_1m IS NULL AND load_5m IS NULL AND load_15m IS NULL AND swap_used_bytes IS NULL
        AND swap_total_bytes IS NULL AND disk_used_bytes IS NULL AND disk_total_bytes IS NULL)
    OR (load_1m IS NOT NULL AND load_5m IS NOT NULL AND load_15m IS NOT NULL AND swap_used_bytes IS NOT NULL
        AND swap_total_bytes IS NOT NULL AND disk_used_bytes IS NOT NULL AND disk_total_bytes IS NOT NULL)) NOT VALID;
ALTER TABLE vpn_node_heartbeats ADD CONSTRAINT vpn_node_heartbeats_load_valid CHECK (
    load_1m IS NULL OR (load_1m BETWEEN 0 AND 10000 AND load_5m BETWEEN 0 AND 10000 AND load_15m BETWEEN 0 AND 10000)) NOT VALID;
ALTER TABLE vpn_node_heartbeats ADD CONSTRAINT vpn_node_heartbeats_swap_valid CHECK (
    swap_total_bytes IS NULL OR (swap_used_bytes >= 0 AND swap_used_bytes <= swap_total_bytes)) NOT VALID;
ALTER TABLE vpn_node_heartbeats ADD CONSTRAINT vpn_node_heartbeats_disk_valid CHECK (
    disk_total_bytes IS NULL OR (disk_total_bytes > 0 AND disk_used_bytes >= 0 AND disk_used_bytes <= disk_total_bytes)) NOT VALID;

ALTER TABLE vpn_node_status
    ADD COLUMN os_name text,
    ADD COLUMN kernel_release text,
    ADD COLUMN architecture text,
    ADD COLUMN cpu_model text,
    ADD COLUMN cpu_cores integer,
    ADD COLUMN panel_version text,
    ADD COLUMN xray_version text;

ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_host_text_length CHECK (
    coalesce(char_length(os_name), 0) <= 200 AND coalesce(char_length(kernel_release), 0) <= 200
    AND coalesce(char_length(architecture), 0) <= 200 AND coalesce(char_length(cpu_model), 0) <= 200
    AND coalesce(char_length(panel_version), 0) <= 200 AND coalesce(char_length(xray_version), 0) <= 200);
ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_cpu_cores_valid CHECK (
    cpu_cores IS NULL OR cpu_cores BETWEEN 1 AND 4096);

-- +goose Down

ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_cpu_cores_valid;
ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_host_text_length;
ALTER TABLE vpn_node_status
    DROP COLUMN xray_version,
    DROP COLUMN panel_version,
    DROP COLUMN cpu_cores,
    DROP COLUMN cpu_model,
    DROP COLUMN architecture,
    DROP COLUMN kernel_release,
    DROP COLUMN os_name;

ALTER TABLE vpn_node_heartbeats DROP CONSTRAINT vpn_node_heartbeats_disk_valid;
ALTER TABLE vpn_node_heartbeats DROP CONSTRAINT vpn_node_heartbeats_swap_valid;
ALTER TABLE vpn_node_heartbeats DROP CONSTRAINT vpn_node_heartbeats_load_valid;
ALTER TABLE vpn_node_heartbeats DROP CONSTRAINT vpn_node_heartbeats_host_complete;
ALTER TABLE vpn_node_heartbeats
    DROP COLUMN disk_total_bytes,
    DROP COLUMN disk_used_bytes,
    DROP COLUMN swap_total_bytes,
    DROP COLUMN swap_used_bytes,
    DROP COLUMN load_15m,
    DROP COLUMN load_5m,
    DROP COLUMN load_1m;
