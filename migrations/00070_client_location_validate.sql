-- Migration 00070: validate 00069's constraints and index the device
-- location age (ADR-0049)
--
-- VALIDATE CONSTRAINT takes a SHARE UPDATE EXCLUSIVE lock: it reads each
-- table once while writes go on. Every existing row has NULL location
-- columns and hash_version 1, so validation cannot fail.
--
-- devices_last_location_idx serves the retention rule that clears a
-- device's last known location after RETENTION_DEVICE_CONNECTIONS_DAYS.
-- Built CONCURRENTLY outside a transaction; the DROP first makes a re-run
-- after a failed build safe.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE audit_logs VALIDATE CONSTRAINT audit_logs_client_country_valid;
ALTER TABLE audit_logs VALIDATE CONSTRAINT audit_logs_client_city_length;
ALTER TABLE audit_logs VALIDATE CONSTRAINT audit_logs_hash_version_valid;
ALTER TABLE user_sessions VALIDATE CONSTRAINT user_sessions_country_valid;
ALTER TABLE user_sessions VALIDATE CONSTRAINT user_sessions_city_length;
ALTER TABLE user_sessions VALIDATE CONSTRAINT user_sessions_last_country_valid;
ALTER TABLE user_sessions VALIDATE CONSTRAINT user_sessions_last_city_length;
ALTER TABLE devices VALIDATE CONSTRAINT devices_last_country_valid;
ALTER TABLE devices VALIDATE CONSTRAINT devices_last_city_length;
ALTER TABLE devices VALIDATE CONSTRAINT devices_last_point_valid;
DROP INDEX CONCURRENTLY IF EXISTS devices_last_location_idx;
CREATE INDEX CONCURRENTLY devices_last_location_idx ON devices (last_location_at) WHERE last_location_at IS NOT NULL;

-- +goose Down
-- A validated constraint stays valid; only the index is removed.
DROP INDEX CONCURRENTLY IF EXISTS devices_last_location_idx;
