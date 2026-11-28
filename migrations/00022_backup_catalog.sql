-- Migration 00022: a catalogue of completed backups
--
-- The backup scripts (scripts/pitr-backup.sh for physical base backups,
-- scripts/backup.sh for logical dumps) record each successful run here as
-- the database owner. The worker exports the newest run per kind
-- (routevpn_backup_last_success_timestamp_seconds) so an alert fires when
-- backups stop (docs/operations/backup-restore.md). The services only read
-- it.

-- +goose Up

CREATE TABLE backup_runs (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind        text        NOT NULL,
    label       text        NOT NULL,
    started_at  timestamptz NOT NULL,
    finished_at timestamptz NOT NULL,
    bytes       bigint      NOT NULL,
    -- Where WAL replay starts for a physical backup; NULL for a dump.
    start_lsn   pg_lsn,
    recorded_at timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT backup_runs_kind_valid CHECK (kind IN ('full', 'incremental', 'logical')),
    CONSTRAINT backup_runs_label_format CHECK (label ~ '^[A-Za-z0-9._-]{1,100}$'),
    CONSTRAINT backup_runs_label_uq UNIQUE (label),
    CONSTRAINT backup_runs_times_ordered CHECK (finished_at >= started_at),
    CONSTRAINT backup_runs_bytes_nonnegative CHECK (bytes >= 0),
    CONSTRAINT backup_runs_lsn_matches_kind CHECK ((kind = 'logical') = (start_lsn IS NULL))
);

CREATE INDEX backup_runs_kind_finished_idx ON backup_runs (kind, finished_at DESC);

-- Written only by the owner (the backup scripts): the default privileges of
-- 00020 gave the application role row access.
REVOKE INSERT, UPDATE, DELETE ON backup_runs FROM routevpn_app;

-- +goose Down

DROP TABLE backup_runs;
