-- Migration 00069: where a customer connects from (ADR-0049)
--
-- Records the client address and the Cloudflare-reported country and city
-- of a request, so staff (and the customer, for their own account) can see
-- where an account signs in and connects from. ADR-0049 supersedes the
-- "never stored" rule of ADR-0040 §2 in part.
--
-- * audit_logs: client_country, client_city and hash_version. Existing
--   records keep hash_version 1 and their hash; records written by this
--   release are version 2, whose canonical form also covers the country
--   and the city (internal/audit). Adding nullable columns and a column
--   with a constant default does not rewrite the table or fire the
--   no-update trigger.
-- * user_sessions: the sign-in location (country, city) and the latest
--   seen address and location (last_ip, last_country, last_city,
--   last_location_at), refreshed with last_seen_at (at most every 5
--   minutes).
-- * devices: the device's last known address and location, written on a
--   successful connect. last_lat/last_lon are rounded to 0.1 degree and
--   only steer Auto placement when the request has no location of its own
--   (a device calling through its tunnel); the API never returns them.
-- * device_connections: one row per successful POST /api/v1/vpn/connect,
--   pruned after RETENTION_DEVICE_CONNECTIONS_DAYS (180). Append-only:
--   the application inserts and deletes (retention, account deletion),
--   never updates.
--
-- Location is never recorded for a request that comes from one of the
-- nodes' addresses (the device's own tunnel): via_node is true there and
-- country, city and the point stay NULL.
--
-- Expand only: the previous release ignores the new columns and the new
-- table. The CHECK constraints on the existing tables are added NOT VALID
-- (they hold for every new row at once); 00070 validates them and builds
-- the index on devices.last_location_at CONCURRENTLY, without blocking
-- writes.

-- +goose Up

ALTER TABLE audit_logs
    ADD COLUMN client_country text,
    ADD COLUMN client_city    text,
    ADD COLUMN hash_version   smallint NOT NULL DEFAULT 1;

ALTER TABLE audit_logs
    ADD CONSTRAINT audit_logs_client_country_valid CHECK (client_country IS NULL OR client_country ~ '^[A-Z]{2}$') NOT VALID,
    ADD CONSTRAINT audit_logs_client_city_length CHECK (client_city IS NULL OR length(client_city) BETWEEN 1 AND 100) NOT VALID,
    ADD CONSTRAINT audit_logs_hash_version_valid CHECK (hash_version IN (1, 2)) NOT VALID;

COMMENT ON COLUMN audit_logs.client_country IS 'ISO 3166-1 alpha-2 country of the client as reported by Cloudflare (ADR-0049); NULL when unknown or through a node.';
COMMENT ON COLUMN audit_logs.client_city IS 'City of the client as reported by Cloudflare (ADR-0049); NULL when unknown or through a node.';
COMMENT ON COLUMN audit_logs.hash_version IS 'Canonical form of the hash: 1 = before migration 00069, 2 = also covers client_country and client_city.';

ALTER TABLE user_sessions
    ADD COLUMN country          text,
    ADD COLUMN city             text,
    ADD COLUMN last_ip          inet,
    ADD COLUMN last_country     text,
    ADD COLUMN last_city        text,
    ADD COLUMN last_location_at timestamptz;

ALTER TABLE user_sessions
    ADD CONSTRAINT user_sessions_country_valid CHECK (country IS NULL OR country ~ '^[A-Z]{2}$') NOT VALID,
    ADD CONSTRAINT user_sessions_city_length CHECK (city IS NULL OR length(city) BETWEEN 1 AND 100) NOT VALID,
    ADD CONSTRAINT user_sessions_last_country_valid CHECK (last_country IS NULL OR last_country ~ '^[A-Z]{2}$') NOT VALID,
    ADD CONSTRAINT user_sessions_last_city_length CHECK (last_city IS NULL OR length(last_city) BETWEEN 1 AND 100) NOT VALID;

COMMENT ON COLUMN user_sessions.country IS 'Country at sign-in as reported by Cloudflare (ADR-0049).';
COMMENT ON COLUMN user_sessions.last_ip IS 'Latest client address seen for the session (updated with last_seen_at).';
COMMENT ON COLUMN user_sessions.last_location_at IS 'When last_country/last_city were last recorded (not through a node).';

ALTER TABLE devices
    ADD COLUMN last_ip          inet,
    ADD COLUMN last_via_node    boolean,
    ADD COLUMN last_country     text,
    ADD COLUMN last_city        text,
    ADD COLUMN last_lat         numeric(4,1),
    ADD COLUMN last_lon         numeric(4,1),
    ADD COLUMN last_location_at timestamptz;

ALTER TABLE devices
    ADD CONSTRAINT devices_last_country_valid CHECK (last_country IS NULL OR last_country ~ '^[A-Z]{2}$') NOT VALID,
    ADD CONSTRAINT devices_last_city_length CHECK (last_city IS NULL OR length(last_city) BETWEEN 1 AND 100) NOT VALID,
    ADD CONSTRAINT devices_last_point_valid CHECK (
        (last_lat IS NULL AND last_lon IS NULL)
        OR (last_lat BETWEEN -90 AND 90 AND last_lon BETWEEN -180 AND 180)
    ) NOT VALID;

COMMENT ON COLUMN devices.last_ip IS 'Client address of the device''s last successful connect (ADR-0049).';
COMMENT ON COLUMN devices.last_via_node IS 'The last connect came from a node address (through the device''s tunnel); its location was not recorded.';
COMMENT ON COLUMN devices.last_lat IS 'Last known latitude, rounded to 0.1 degree; placement only, never returned by the API.';
COMMENT ON COLUMN devices.last_location_at IS 'When last_country/last_city/last_lat/last_lon were recorded; cleared with them after the retention period.';

CREATE TABLE device_connections (
    id             bigint      GENERATED ALWAYS AS IDENTITY,
    device_id      uuid        NOT NULL,
    user_id        uuid        NOT NULL,
    connected_at   timestamptz NOT NULL DEFAULT now(),
    client_ip      inet,
    via_node       boolean     NOT NULL DEFAULT false,
    country        text,
    city           text,
    requested_region text,
    scope          text        NOT NULL,
    node_id        uuid,
    region_code    text,

    CONSTRAINT device_connections_pkey PRIMARY KEY (id),
    CONSTRAINT device_connections_device_fk FOREIGN KEY (device_id) REFERENCES devices (id) ON DELETE CASCADE,
    CONSTRAINT device_connections_user_fk FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
    CONSTRAINT device_connections_node_fk FOREIGN KEY (node_id) REFERENCES vpn_nodes (id) ON DELETE SET NULL,
    CONSTRAINT device_connections_country_valid CHECK (country IS NULL OR country ~ '^[A-Z]{2}$'),
    CONSTRAINT device_connections_city_length CHECK (city IS NULL OR length(city) BETWEEN 1 AND 100),
    CONSTRAINT device_connections_no_location_via_node CHECK (NOT via_node OR (country IS NULL AND city IS NULL)),
    CONSTRAINT device_connections_requested_region_length CHECK (requested_region IS NULL OR length(requested_region) BETWEEN 1 AND 64),
    CONSTRAINT device_connections_region_code_length CHECK (region_code IS NULL OR length(region_code) BETWEEN 1 AND 64),
    CONSTRAINT device_connections_scope_valid CHECK (scope IN ('session', 'fleet'))
);

CREATE INDEX device_connections_device_idx ON device_connections (device_id, id DESC);
CREATE INDEX device_connections_user_idx ON device_connections (user_id);
CREATE INDEX device_connections_connected_at_idx ON device_connections (connected_at);

COMMENT ON TABLE device_connections IS 'One row per successful connect of a device: when, from which address and Cloudflare-reported location, and which node answered (ADR-0049, migration 00069). Pruned after RETENTION_DEVICE_CONNECTIONS_DAYS; append-only.';

-- Append-only: the default privileges of 00020 grant UPDATE as well.
REVOKE UPDATE ON device_connections FROM routevpn_app;

-- +goose Down

DROP TABLE device_connections;

ALTER TABLE devices
    DROP COLUMN last_location_at,
    DROP COLUMN last_lon,
    DROP COLUMN last_lat,
    DROP COLUMN last_city,
    DROP COLUMN last_country,
    DROP COLUMN last_via_node,
    DROP COLUMN last_ip;

ALTER TABLE user_sessions
    DROP COLUMN last_location_at,
    DROP COLUMN last_city,
    DROP COLUMN last_country,
    DROP COLUMN last_ip,
    DROP COLUMN city,
    DROP COLUMN country;

-- Down refuses while version-2 audit records exist: their hash covers the
-- columns this would drop, so the chain could no longer be verified.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM audit_logs WHERE hash_version <> 1) THEN
        RAISE EXCEPTION 'migration 00069 down: audit_logs holds version-2 records whose hash covers client_country/client_city; dropping them would break the audit chain';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE audit_logs
    DROP COLUMN hash_version,
    DROP COLUMN client_city,
    DROP COLUMN client_country;
