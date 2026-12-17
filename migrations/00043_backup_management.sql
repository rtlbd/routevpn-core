-- Migration 00043: backups and restores managed from the dashboard
--
-- ADR-0042. Administrators manage backups from the dashboard; a root
-- service on the database host, the backup runner
-- (scripts/backup-runner.sh, routevpn-backup-runner.service), does the work
-- with the existing, tested scripts. The API never runs a script itself:
-- it queues an operation, and the runner, which polls this database as its
-- owner, re-validates and runs it.
--
-- * backup_destinations: S3-compatible off-host destinations (Cloudflare R2,
--   our own Garage, any other S3). The secret access key is sealed with
--   AES-256-GCM under its own HKDF label of AUTH_TOTP_ENCRYPTION_KEY, the
--   row ID as additional data; the API never returns it.
-- * backup_operations: the queue of work for the runner. Only the kinds of
--   backup_operations_kind_valid exist; their parameters are validated by
--   the API and again by the runner. secret_sealed holds a one-time secret
--   of a restore (the age identity that opens encrypted backups), sealed
--   like the destination secrets; it is wiped when the runner takes it, and
--   cannot outlive a running operation (backup_operations_secret_while_active).
-- * backup_runner_state: one row the runner keeps up to date (heartbeat,
--   the backups present on the host, the schedule it applied). Only the
--   owner writes it.
-- * backup_settings: one row with the schedule and the retention the runner
--   applies to the backup timers.
-- * backup_runs.destination_id: the destination of an off-host copy made for
--   a dashboard destination; NULL for the copies of /etc/routevpn/offsite.env
--   and for local backups.
-- * Permissions backups:read, backups:manage and backups:restore
--   (superadmin and admin).
-- * notifications.template gains database_restore: every superadmin, and the
--   administrator who asked, is e-mailed when a restore is requested and
--   when it ends.
--
-- Only new tables, one nullable column and permissions: the previous release
-- runs against this schema unchanged. See docs/operations/backup-restore.md.

-- +goose Up

CREATE TABLE backup_destinations (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name          text        NOT NULL,
    provider      text        NOT NULL,
    endpoint      text        NOT NULL,
    bucket        text        NOT NULL,
    prefix        text        NOT NULL DEFAULT 'routevpn',
    region        text        NOT NULL,
    access_key_id text        NOT NULL,
    secret_sealed bytea       NOT NULL,
    enabled       boolean     NOT NULL DEFAULT true,
    version       integer     NOT NULL DEFAULT 1,
    created_by    uuid,
    updated_by    uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT backup_destinations_name_format CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$'),
    CONSTRAINT backup_destinations_provider_valid CHECK (provider IN ('cloudflare_r2', 'garage', 's3')),
    CONSTRAINT backup_destinations_endpoint_format CHECK (endpoint ~ '^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$'),
    CONSTRAINT backup_destinations_bucket_format CHECK (bucket ~ '^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$'),
    CONSTRAINT backup_destinations_prefix_format CHECK (
        prefix ~ '^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$' AND length(prefix) <= 200 AND prefix !~ '(^|/)\.\.?(/|$)'
    ),
    CONSTRAINT backup_destinations_region_format CHECK (region ~ '^[a-z0-9-]{1,32}$'),
    CONSTRAINT backup_destinations_access_key_format CHECK (access_key_id ~ '^[A-Za-z0-9+/=_.-]{1,128}$'),
    CONSTRAINT backup_destinations_secret_length CHECK (length(secret_sealed) BETWEEN 29 AND 300),
    CONSTRAINT backup_destinations_version_positive CHECK (version > 0)
);

CREATE UNIQUE INDEX backup_destinations_name_uq ON backup_destinations (lower(name));

COMMENT ON TABLE backup_destinations IS 'S3-compatible off-host destinations of the backups, managed from the dashboard (ADR-0042).';
COMMENT ON COLUMN backup_destinations.secret_sealed IS 'The secret access key, AES-256-GCM sealed (HKDF label "routevpn backup secrets v1", row ID as additional data). Never returned by the API.';
COMMENT ON COLUMN backup_destinations.version IS 'Incremented by every change, so the runner knows when its cached settings are stale.';

CREATE TABLE backup_operations (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    kind          text        NOT NULL,
    params        jsonb       NOT NULL DEFAULT '{}',
    status        text        NOT NULL DEFAULT 'queued',
    step          text,
    log_tail      text,
    result        jsonb,
    error         text,
    reason        text,
    secret_sealed bytea,
    requested_by  uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz,
    updated_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT backup_operations_kind_valid CHECK (kind IN (
        'backup_logical', 'backup_full', 'backup_incremental', 'offsite_copy',
        'destination_test', 'destination_list', 'restore_logical', 'restore_pitr'
    )),
    CONSTRAINT backup_operations_status_valid CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    CONSTRAINT backup_operations_params_object CHECK (jsonb_typeof(params) = 'object' AND length(params::text) <= 2000),
    CONSTRAINT backup_operations_result_size CHECK (result IS NULL OR length(result::text) <= 200000),
    CONSTRAINT backup_operations_step_length CHECK (step IS NULL OR length(step) BETWEEN 1 AND 200),
    CONSTRAINT backup_operations_log_length CHECK (log_tail IS NULL OR length(log_tail) <= 20000),
    CONSTRAINT backup_operations_error_length CHECK (error IS NULL OR length(error) BETWEEN 1 AND 2000),
    CONSTRAINT backup_operations_reason_length CHECK (reason IS NULL OR length(reason) BETWEEN 1 AND 500),
    CONSTRAINT backup_operations_restore_reason CHECK (kind NOT IN ('restore_logical', 'restore_pitr') OR reason IS NOT NULL),
    CONSTRAINT backup_operations_secret_length CHECK (secret_sealed IS NULL OR length(secret_sealed) BETWEEN 29 AND 400),
    CONSTRAINT backup_operations_secret_while_active CHECK (secret_sealed IS NULL OR status IN ('queued', 'running')),
    CONSTRAINT backup_operations_times CHECK (
        (status = 'queued' OR status = 'cancelled' OR started_at IS NOT NULL)
        AND ((status IN ('queued', 'running')) = (finished_at IS NULL))
    )
);

CREATE INDEX backup_operations_created_idx ON backup_operations (created_at DESC, id DESC);
CREATE INDEX backup_operations_queued_idx ON backup_operations (created_at) WHERE status = 'queued';
-- The runner does one thing at a time, and there is at most one restore
-- waiting or running.
CREATE UNIQUE INDEX backup_operations_one_running ON backup_operations ((true)) WHERE status = 'running';
CREATE UNIQUE INDEX backup_operations_one_restore ON backup_operations ((true))
    WHERE kind IN ('restore_logical', 'restore_pitr') AND status IN ('queued', 'running');

COMMENT ON TABLE backup_operations IS 'Backup and restore work queued from the dashboard for the backup runner (ADR-0042).';
COMMENT ON COLUMN backup_operations.secret_sealed IS 'One-time secret of a restore (the age identity), sealed; wiped when the runner takes it.';
COMMENT ON COLUMN backup_operations.log_tail IS 'The last lines of the scripts'' output, as the runner saw them; secrets never reach it.';

CREATE TABLE backup_runner_state (
    id               boolean     PRIMARY KEY DEFAULT true,
    heartbeat_at     timestamptz NOT NULL,
    hostname         text        NOT NULL,
    runner_version   text        NOT NULL,
    age_recipient    text,
    inventory        jsonb       NOT NULL DEFAULT '{}',
    settings_version integer,
    settings_error   text,
    started_at       timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT backup_runner_state_single_row CHECK (id),
    CONSTRAINT backup_runner_state_hostname_length CHECK (length(hostname) BETWEEN 1 AND 253),
    CONSTRAINT backup_runner_state_version_length CHECK (length(runner_version) BETWEEN 1 AND 64),
    CONSTRAINT backup_runner_state_recipient_format CHECK (age_recipient IS NULL OR
        (age_recipient ~ '^age1(pq1)?[a-z0-9]+$' AND length(age_recipient) IN (62, 1959))),
    CONSTRAINT backup_runner_state_inventory_size CHECK (jsonb_typeof(inventory) = 'object' AND length(inventory::text) <= 500000),
    CONSTRAINT backup_runner_state_settings_error_length CHECK (settings_error IS NULL OR length(settings_error) <= 2000)
);

COMMENT ON TABLE backup_runner_state IS 'The backup runner''s heartbeat and what it sees on the host; written only by the runner as the owner.';

CREATE TABLE backup_settings (
    id                  boolean     PRIMARY KEY DEFAULT true,
    logical_keep_days   smallint    NOT NULL DEFAULT 14,
    pitr_keep_full      smallint    NOT NULL DEFAULT 2,
    full_weekday        smallint    NOT NULL DEFAULT 0,
    pitr_time           time        NOT NULL DEFAULT '02:30',
    prune_time          time        NOT NULL DEFAULT '03:15',
    logical_time        time        NOT NULL DEFAULT '03:45',
    offsite_time        time        NOT NULL DEFAULT '04:15',
    offsite_wal_minutes smallint    NOT NULL DEFAULT 5,
    version             integer     NOT NULL DEFAULT 1,
    updated_by          uuid,
    updated_at          timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT backup_settings_single_row CHECK (id),
    CONSTRAINT backup_settings_keep_days_range CHECK (logical_keep_days BETWEEN 1 AND 365),
    CONSTRAINT backup_settings_keep_full_range CHECK (pitr_keep_full BETWEEN 1 AND 52),
    CONSTRAINT backup_settings_weekday_range CHECK (full_weekday BETWEEN 0 AND 6),
    CONSTRAINT backup_settings_minute_times CHECK (
        date_trunc('minute', pitr_time) = pitr_time AND date_trunc('minute', prune_time) = prune_time
        AND date_trunc('minute', logical_time) = logical_time AND date_trunc('minute', offsite_time) = offsite_time
    ),
    CONSTRAINT backup_settings_wal_minutes_range CHECK (offsite_wal_minutes BETWEEN 1 AND 60),
    CONSTRAINT backup_settings_version_positive CHECK (version > 0)
);

-- The schedule of deployments/systemd and the retention of the units.
INSERT INTO backup_settings (id) VALUES (true);

COMMENT ON TABLE backup_settings IS 'The backup schedule and retention set in the dashboard; the runner applies them to the backup timers (ADR-0042).';
COMMENT ON COLUMN backup_settings.full_weekday IS 'Day of the weekly full base backup, 0 = Sunday; incremental backups run on the other days at pitr_time.';

-- An off-host copy made for a dashboard destination. backup_runs is a small
-- table (a few rows a day, 24 offsite_wal rows at most); every row is NULL
-- here, so the foreign key is added NOT VALID and validated at once without
-- a long lock.
ALTER TABLE backup_runs
    ADD COLUMN destination_id uuid,
    ADD CONSTRAINT backup_runs_destination_fk FOREIGN KEY (destination_id)
        REFERENCES backup_destinations (id) ON DELETE SET NULL NOT VALID,
    ADD CONSTRAINT backup_runs_destination_kind CHECK (destination_id IS NULL OR kind IN ('offsite', 'offsite_wal')) NOT VALID;
ALTER TABLE backup_runs VALIDATE CONSTRAINT backup_runs_destination_fk;
ALTER TABLE backup_runs VALIDATE CONSTRAINT backup_runs_destination_kind;
CREATE INDEX backup_runs_destination_idx ON backup_runs (destination_id, kind, finished_at DESC) WHERE destination_id IS NOT NULL;

COMMENT ON COLUMN backup_runs.destination_id IS 'The dashboard destination of an off-host copy; NULL for offsite.env copies and local backups.';

-- The application (API and admin CLI) queues operations, manages the
-- destinations and settings, and reads the runner's state. The runner
-- writes its state and backup_runs as the owner.
REVOKE INSERT, UPDATE, DELETE ON backup_runner_state FROM routevpn_app;
REVOKE INSERT, DELETE ON backup_settings FROM routevpn_app;
REVOKE DELETE ON backup_operations FROM routevpn_app;

-- notifications can be a big table: the new CHECK is NOT VALID (every
-- existing row satisfies it).
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed', 'database_restore'
    )) NOT VALID;

INSERT INTO permissions (name, description) VALUES
    ('backups:read',    'See backups, off-host destinations, the backup runner and backup operations'),
    ('backups:manage',  'Start backups and off-host copies, manage destinations and the backup schedule'),
    ('backups:restore', 'Restore the database from a backup (with password and authenticator code)');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p.name FROM roles r CROSS JOIN (VALUES ('backups:read'), ('backups:manage'), ('backups:restore')) AS p(name)
WHERE r.name IN ('superadmin', 'admin');

-- +goose Down

DELETE FROM notifications WHERE template = 'database_restore';
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'card_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused', 'vpn_configuration_changed'
    )) NOT VALID;

DELETE FROM role_permissions WHERE permission IN ('backups:read', 'backups:manage', 'backups:restore');
DELETE FROM permissions WHERE name IN ('backups:read', 'backups:manage', 'backups:restore');

DROP INDEX backup_runs_destination_idx;
ALTER TABLE backup_runs
    DROP CONSTRAINT backup_runs_destination_kind,
    DROP CONSTRAINT backup_runs_destination_fk,
    DROP COLUMN destination_id;

DROP TABLE backup_settings;
DROP TABLE backup_runner_state;
DROP TABLE backup_operations;
DROP TABLE backup_destinations;
