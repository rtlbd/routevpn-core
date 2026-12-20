-- Migration 00064: validate vpn_peers_fleet_not_after_set (00063)
--
-- VALIDATE CONSTRAINT scans vpn_peers holding only a SHARE UPDATE
-- EXCLUSIVE lock: reads and writes go on. It fails if a fleet row without
-- not_after exists (none can: every release that writes fleet rows sets
-- it); fix such a row (set not_after to the subscription's ends_at, or
-- revoke the installation) and run the migration again.
--
-- Down does nothing: a validated constraint enforces exactly what the NOT
-- VALID one does for new writes, and 00063's Down drops it.

-- +goose Up
ALTER TABLE vpn_peers VALIDATE CONSTRAINT vpn_peers_fleet_not_after_set;

-- +goose Down
-- Nothing to undo (see above).
