-- Migration 00081: where a VPN connection comes from (ADR-0058)
--
-- vpn_sessions gains the address the node saw the device connect from and
-- its country, twice: at the first report of the session (first_*) and at
-- the latest one (last_*), because a phone changes networks while its
-- tunnel stays up. The node reports the address with a handshake
-- (PeerHandshake.endpoint_ip, never the port); the Core works the country
-- out from the DB-IP Lite list built into it. All four stay NULL for
-- sessions of nodes that do not report an address (Agents before this
-- change, the 3x-ui backend).
--
-- Personal data: cleared RETENTION_DEVICE_CONNECTIONS_DAYS after the
-- session ends (or goes with the session, if that is sooner) and when the
-- account is deleted.
--
-- Expand only: the previous release ignores the columns. Adding nullable
-- columns does not rewrite the table. The CHECK constraints are added NOT
-- VALID (they hold for every new row at once); 00082 validates them.

-- +goose Up
ALTER TABLE vpn_sessions
    ADD COLUMN first_ip      inet,
    ADD COLUMN first_country text,
    ADD COLUMN last_ip       inet,
    ADD COLUMN last_country  text;

ALTER TABLE vpn_sessions
    ADD CONSTRAINT vpn_sessions_ip_pair CHECK ((first_ip IS NULL) = (last_ip IS NULL)) NOT VALID,
    ADD CONSTRAINT vpn_sessions_first_country_valid
        CHECK (first_country IS NULL OR (first_ip IS NOT NULL AND first_country ~ '^[A-Z]{2}$')) NOT VALID,
    ADD CONSTRAINT vpn_sessions_last_country_valid
        CHECK (last_country IS NULL OR (last_ip IS NOT NULL AND last_country ~ '^[A-Z]{2}$')) NOT VALID;

COMMENT ON COLUMN vpn_sessions.first_ip IS 'Address the device connected from when its node first reported one for this session (ADR-0058); NULL when never reported.';
COMMENT ON COLUMN vpn_sessions.first_country IS 'Country of first_ip (ISO 3166-1 alpha-2, DB-IP Lite); NULL when unknown.';
COMMENT ON COLUMN vpn_sessions.last_ip IS 'Latest address the device connected from (ADR-0058).';
COMMENT ON COLUMN vpn_sessions.last_country IS 'Country of last_ip (ISO 3166-1 alpha-2, DB-IP Lite); NULL when unknown.';

-- +goose Down
ALTER TABLE vpn_sessions
    DROP COLUMN first_ip,
    DROP COLUMN first_country,
    DROP COLUMN last_ip,
    DROP COLUMN last_country;
