-- Migration 00028: one-command node setup and the connection probe
--
-- ADR-0030. A node created with POST /admin/nodes/setup gets an address
-- pool the Core chose and a setup command for the server. When
-- auto_enable is set, the worker enables the node itself once its Agent
-- has enrolled, reports a healthy engine, and a real AmneziaWG connection
-- through the node (the connection probe) has succeeded.
--
-- The probe columns record the last probe of the node, whoever asked for
-- it: the setup flow, or an operator (probe_requested_at).
-- See docs/modules/nodes.md#one-command-setup.

-- +goose Up

ALTER TABLE vpn_nodes ADD COLUMN auto_enable boolean NOT NULL DEFAULT false;

ALTER TABLE vpn_node_status
    ADD COLUMN probe_requested_at   timestamptz,
    ADD COLUMN probe_next_at        timestamptz,
    ADD COLUMN last_probe_at        timestamptz,
    ADD COLUMN last_probe_ok        boolean,
    ADD COLUMN last_probe_stage     text,
    ADD COLUMN last_probe_error     text,
    ADD COLUMN last_probe_ms        integer,
    ADD COLUMN probe_failures       integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT vpn_node_status_probe_stage_valid CHECK (
        last_probe_stage IS NULL OR last_probe_stage IN ('prepare', 'add_peer', 'handshake', 'traffic', 'done')
    ),
    ADD CONSTRAINT vpn_node_status_probe_error_length CHECK (
        last_probe_error IS NULL OR length(last_probe_error) BETWEEN 1 AND 500
    ),
    -- A probe result is complete: when, whether, how far and how long.
    ADD CONSTRAINT vpn_node_status_probe_consistency CHECK (
        (last_probe_at IS NULL) = (last_probe_ok IS NULL)
        AND (last_probe_at IS NULL) = (last_probe_stage IS NULL)
        AND (last_probe_at IS NULL) = (last_probe_ms IS NULL)
        AND (last_probe_ok IS NOT TRUE OR last_probe_error IS NULL)
        AND (last_probe_ok IS NOT FALSE OR last_probe_error IS NOT NULL)
    ),
    ADD CONSTRAINT vpn_node_status_probe_ms_range CHECK (last_probe_ms IS NULL OR last_probe_ms BETWEEN 0 AND 600000),
    ADD CONSTRAINT vpn_node_status_probe_failures_range CHECK (probe_failures BETWEEN 0 AND 1000000);

-- The probe sweep: nodes waiting to be enabled, and probes an operator asked for.
CREATE INDEX vpn_nodes_auto_enable_idx ON vpn_nodes (id) WHERE auto_enable;
CREATE INDEX vpn_node_status_probe_requested_idx ON vpn_node_status (probe_requested_at) WHERE probe_requested_at IS NOT NULL;

-- +goose Down

DROP INDEX vpn_node_status_probe_requested_idx;
DROP INDEX vpn_nodes_auto_enable_idx;
ALTER TABLE vpn_node_status
    DROP CONSTRAINT vpn_node_status_probe_failures_range,
    DROP CONSTRAINT vpn_node_status_probe_ms_range,
    DROP CONSTRAINT vpn_node_status_probe_consistency,
    DROP CONSTRAINT vpn_node_status_probe_error_length,
    DROP CONSTRAINT vpn_node_status_probe_stage_valid,
    DROP COLUMN probe_failures,
    DROP COLUMN last_probe_ms,
    DROP COLUMN last_probe_error,
    DROP COLUMN last_probe_stage,
    DROP COLUMN last_probe_ok,
    DROP COLUMN last_probe_at,
    DROP COLUMN probe_next_at,
    DROP COLUMN probe_requested_at;
ALTER TABLE vpn_nodes DROP COLUMN auto_enable;
