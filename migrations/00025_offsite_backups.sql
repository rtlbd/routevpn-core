-- Migration 00025: off-host backup copies in the backup catalogue
--
-- scripts/offsite-copy.sh copies the encrypted logical dumps, the base
-- backups and the WAL archive to S3-compatible object storage and records
-- each successful run: kind 'offsite_wal' for the WAL copy (every few
-- minutes; one row per hour, its finished_at moved forward by each run) and
-- 'offsite' for the daily copy of everything. The worker exports both
-- (routevpn_backup_last_success_timestamp_seconds), and
-- RouteVPNOffsiteWALStale and RouteVPNOffsiteBackupStale fire when copies
-- stop (docs/operations/backup-restore.md#off-host-copies).

-- +goose Up

ALTER TABLE backup_runs
    DROP CONSTRAINT backup_runs_kind_valid,
    ADD CONSTRAINT backup_runs_kind_valid CHECK (kind IN ('full', 'incremental', 'logical', 'offsite', 'offsite_wal')),
    DROP CONSTRAINT backup_runs_lsn_matches_kind,
    ADD CONSTRAINT backup_runs_lsn_matches_kind CHECK ((kind IN ('logical', 'offsite', 'offsite_wal')) = (start_lsn IS NULL));

-- +goose Down

DELETE FROM backup_runs WHERE kind IN ('offsite', 'offsite_wal');
ALTER TABLE backup_runs
    DROP CONSTRAINT backup_runs_kind_valid,
    ADD CONSTRAINT backup_runs_kind_valid CHECK (kind IN ('full', 'incremental', 'logical')),
    DROP CONSTRAINT backup_runs_lsn_matches_kind,
    ADD CONSTRAINT backup_runs_lsn_matches_kind CHECK ((kind = 'logical') = (start_lsn IS NULL));
