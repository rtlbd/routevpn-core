-- Migration 00082: validate 00081's constraints and index a device's
-- latest VPN address (ADR-0058)
--
-- VALIDATE CONSTRAINT takes a SHARE UPDATE EXCLUSIVE lock: it reads the
-- table once while writes go on. Every row written before 00081 has NULL
-- in the new columns, so validation cannot fail.
--
-- vpn_sessions_device_origin_idx finds the address a device last connected
-- from (the device views). vpn_sessions_origin_ended_idx serves the
-- retention rule that clears old addresses while the sessions stay. Both
-- are built CONCURRENTLY outside a transaction; the DROP first makes a
-- re-run after a failed build safe.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE vpn_sessions VALIDATE CONSTRAINT vpn_sessions_ip_pair;
ALTER TABLE vpn_sessions VALIDATE CONSTRAINT vpn_sessions_first_country_valid;
ALTER TABLE vpn_sessions VALIDATE CONSTRAINT vpn_sessions_last_country_valid;
DROP INDEX CONCURRENTLY IF EXISTS vpn_sessions_device_origin_idx;
CREATE INDEX CONCURRENTLY vpn_sessions_device_origin_idx ON vpn_sessions (device_id, last_handshake_at DESC) WHERE last_ip IS NOT NULL;
DROP INDEX CONCURRENTLY IF EXISTS vpn_sessions_origin_ended_idx;
CREATE INDEX CONCURRENTLY vpn_sessions_origin_ended_idx ON vpn_sessions (ended_at) WHERE ended_at IS NOT NULL AND first_ip IS NOT NULL;

-- +goose Down
-- A validated constraint stays valid; only the indexes are removed.
DROP INDEX CONCURRENTLY IF EXISTS vpn_sessions_origin_ended_idx;
DROP INDEX CONCURRENTLY IF EXISTS vpn_sessions_device_origin_idx;
