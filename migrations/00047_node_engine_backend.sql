-- Migration 00047: the node's engine backend and AmneziaWG version
--
-- Agents report which engine backend they drive (HostInfo.engine_backend:
-- "xui" for 3x-ui, "awg" for the direct AmneziaWG engines of ADR-0048) and,
-- with "awg", the pinned amneziawg-go release (HostInfo.awg_version). The
-- dashboard shows them on the node page; node readiness will use them
-- (instant-connect plan section 12.3).
--
-- * vpn_node_status: engine_backend, awg_version: the latest heartbeat's
--   values, NULL when it reported none (an older Agent). One row per node,
--   so the CHECK is validated at once.
--
-- Adding nullable columns without a default changes no row. The previous
-- release neither reads nor writes them, so it runs against this schema
-- unchanged (its heartbeats leave them NULL). No new grant: routevpn_app
-- already selects and updates this table's rows.

-- +goose Up

ALTER TABLE vpn_node_status
    ADD COLUMN engine_backend text,
    ADD COLUMN awg_version text;

ALTER TABLE vpn_node_status ADD CONSTRAINT vpn_node_status_engine_text_length CHECK (
    coalesce(char_length(engine_backend), 0) <= 200 AND coalesce(char_length(awg_version), 0) <= 200);

-- +goose Down

ALTER TABLE vpn_node_status DROP CONSTRAINT vpn_node_status_engine_text_length;
ALTER TABLE vpn_node_status
    DROP COLUMN awg_version,
    DROP COLUMN engine_backend;
