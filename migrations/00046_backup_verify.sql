-- Migration 00046: test restores of a logical dump (ADR-0042)
--
-- An administrator can ask the backup runner to prove that a dump can be
-- restored, without touching the database: the runner restores it into a
-- separate scratch database, routevpn_verify, compares the row counts with
-- the dump's metadata, migrates it, verifies the audit chain and drops it
-- (POST /api/v1/admin/backups/verifications, scripts/restore.sh --verify).
--
-- * backup_operations.kind gains verify_logical.
-- * At most one test restore is queued or running
--   (backup_operations_one_verify).
--
-- Expand only: the previous release never writes verify_logical, and a
-- wider CHECK accepts everything it writes. The table is small (one row per
-- operation an administrator or the runner queued), so the CHECK is
-- validated at once.

-- +goose Up

ALTER TABLE backup_operations DROP CONSTRAINT backup_operations_kind_valid;
ALTER TABLE backup_operations ADD CONSTRAINT backup_operations_kind_valid CHECK (kind IN (
    'backup_logical', 'backup_full', 'backup_incremental', 'offsite_copy',
    'destination_test', 'destination_list', 'restore_logical', 'restore_pitr',
    'verify_logical'
));

CREATE UNIQUE INDEX backup_operations_one_verify ON backup_operations ((true))
    WHERE kind = 'verify_logical' AND status IN ('queued', 'running');

COMMENT ON COLUMN backup_operations.secret_sealed IS
    'One-time secret of a restore or a test restore (the age identity), sealed; wiped when the runner takes it.';

-- +goose Down

DROP INDEX backup_operations_one_verify;
-- The narrower CHECK cannot hold test restores: their records go.
DELETE FROM backup_operations WHERE kind = 'verify_logical';
ALTER TABLE backup_operations DROP CONSTRAINT backup_operations_kind_valid;
ALTER TABLE backup_operations ADD CONSTRAINT backup_operations_kind_valid CHECK (kind IN (
    'backup_logical', 'backup_full', 'backup_incremental', 'offsite_copy',
    'destination_test', 'destination_list', 'restore_logical', 'restore_pitr'
));

COMMENT ON COLUMN backup_operations.secret_sealed IS
    'One-time secret of a restore (the age identity), sealed; wiped when the runner takes it.';
