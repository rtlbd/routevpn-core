-- Migration 00045: the Core's own system information
--
-- ADR-0044. Administrators see the server the Core runs on, every Core
-- process, the database, Valkey and the versions, on the dashboard's System
-- page (GET /api/v1/admin/system and /admin/system/metrics). Prometheus is
-- optional, so the processes report here:
--
-- * core_processes: one row per API, worker and node gateway process
--   (component and host name), upserted by the process every 30 seconds.
--   The worker deletes rows not seen for 7 days.
-- * core_host: one row, the server's static facts (OS, kernel, CPU, boot
--   time), upserted by the worker's system_sample task every minute.
-- * core_host_samples: one row per minute (CPU, load, memory, swap, disk)
--   written by the same task; the minute is the primary key, so two
--   workers never double one. Pruned by data_retention after
--   SYSTEM_SAMPLES_DAYS (default 30).
-- * Permission system:read (superadmin and admin; not support).
--
-- Only new tables and a permission: the previous release runs against this
-- schema unchanged. The application role gets the default row privileges
-- of 00020 on the new tables.

-- +goose Up

CREATE TABLE core_processes (
    component        text        NOT NULL,
    instance         text        NOT NULL,
    version          text        NOT NULL,
    commit           text        NOT NULL,
    build_time       timestamptz,
    go_version       text        NOT NULL,
    started_at       timestamptz NOT NULL,
    last_seen_at     timestamptz NOT NULL,
    memory_rss_bytes bigint,
    goroutines       integer     NOT NULL,

    CONSTRAINT core_processes_pkey PRIMARY KEY (component, instance),
    CONSTRAINT core_processes_component_valid CHECK (component IN ('api', 'worker', 'nodegw')),
    CONSTRAINT core_processes_instance_length CHECK (length(instance) BETWEEN 1 AND 255),
    CONSTRAINT core_processes_version_length CHECK (length(version) BETWEEN 1 AND 100),
    CONSTRAINT core_processes_commit_length CHECK (length(commit) <= 64),
    CONSTRAINT core_processes_go_version_length CHECK (length(go_version) BETWEEN 1 AND 64),
    CONSTRAINT core_processes_rss_nonnegative CHECK (memory_rss_bytes IS NULL OR memory_rss_bytes >= 0),
    CONSTRAINT core_processes_goroutines_nonnegative CHECK (goroutines >= 0)
);

CREATE INDEX core_processes_last_seen_idx ON core_processes (last_seen_at);

COMMENT ON TABLE core_processes IS 'Every API, worker and node gateway process, as it last reported itself (every 30 s; ADR-0044).';
COMMENT ON COLUMN core_processes.instance IS 'The process''s host name (the container''s).';
COMMENT ON COLUMN core_processes.commit IS 'The full commit hash of the build; empty when unknown.';
COMMENT ON COLUMN core_processes.started_at IS 'Database time of the process''s first report.';
COMMENT ON COLUMN core_processes.last_seen_at IS 'Database time of the latest report.';
COMMENT ON COLUMN core_processes.memory_rss_bytes IS 'Resident memory from /proc/self/statm; NULL where unavailable.';

CREATE TABLE core_host (
    id           smallint    NOT NULL DEFAULT 1,
    os_name      text,
    kernel       text        NOT NULL,
    architecture text        NOT NULL,
    cpu_model    text,
    cpu_cores    integer     NOT NULL,
    booted_at    timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT core_host_pkey PRIMARY KEY (id),
    CONSTRAINT core_host_single_row CHECK (id = 1),
    CONSTRAINT core_host_os_name_length CHECK (os_name IS NULL OR length(os_name) BETWEEN 1 AND 200),
    CONSTRAINT core_host_kernel_length CHECK (length(kernel) BETWEEN 1 AND 200),
    CONSTRAINT core_host_architecture_length CHECK (length(architecture) BETWEEN 1 AND 64),
    CONSTRAINT core_host_cpu_model_length CHECK (cpu_model IS NULL OR length(cpu_model) BETWEEN 1 AND 200),
    CONSTRAINT core_host_cpu_cores_range CHECK (cpu_cores BETWEEN 1 AND 4096)
);

COMMENT ON TABLE core_host IS 'The server the worker runs on, as its system_sample task last read it (one row; ADR-0044).';
COMMENT ON COLUMN core_host.os_name IS 'PRETTY_NAME of the host''s os-release (SYSTEM_OS_RELEASE_PATH); NULL when not mounted.';
COMMENT ON COLUMN core_host.updated_at IS 'Database time of the latest sample.';

CREATE TABLE core_host_samples (
    sampled_at         timestamptz NOT NULL,
    cpu_percent        real        NOT NULL,
    load_1m            real        NOT NULL,
    load_5m            real        NOT NULL,
    load_15m           real        NOT NULL,
    memory_used_bytes  bigint      NOT NULL,
    memory_total_bytes bigint      NOT NULL,
    swap_used_bytes    bigint      NOT NULL,
    swap_total_bytes   bigint      NOT NULL,
    disk_used_bytes    bigint,
    disk_total_bytes   bigint,

    CONSTRAINT core_host_samples_pkey PRIMARY KEY (sampled_at),
    -- date_bin is immutable (date_trunc on timestamptz depends on TimeZone).
    CONSTRAINT core_host_samples_whole_minute CHECK (
        sampled_at = date_bin('1 minute', sampled_at, timestamptz '2000-01-01 00:00:00+00')
    ),
    CONSTRAINT core_host_samples_cpu_range CHECK (cpu_percent BETWEEN 0 AND 100),
    CONSTRAINT core_host_samples_load_nonnegative CHECK (load_1m >= 0 AND load_5m >= 0 AND load_15m >= 0),
    CONSTRAINT core_host_samples_memory_range CHECK (
        memory_total_bytes > 0 AND memory_used_bytes BETWEEN 0 AND memory_total_bytes
    ),
    CONSTRAINT core_host_samples_swap_range CHECK (
        swap_total_bytes >= 0 AND swap_used_bytes BETWEEN 0 AND swap_total_bytes
    ),
    CONSTRAINT core_host_samples_disk_pair CHECK ((disk_used_bytes IS NULL) = (disk_total_bytes IS NULL)),
    CONSTRAINT core_host_samples_disk_range CHECK (
        disk_total_bytes IS NULL OR (disk_total_bytes > 0 AND disk_used_bytes BETWEEN 0 AND disk_total_bytes)
    )
);

COMMENT ON TABLE core_host_samples IS 'One sample of the Core server a minute (ADR-0044); pruned after SYSTEM_SAMPLES_DAYS.';
COMMENT ON COLUMN core_host_samples.sampled_at IS 'The database minute of the sample; a second worker in the same minute adds nothing.';
COMMENT ON COLUMN core_host_samples.cpu_percent IS 'Busy share of all cores over one second.';
COMMENT ON COLUMN core_host_samples.memory_used_bytes IS 'MemTotal minus MemAvailable.';
COMMENT ON COLUMN core_host_samples.disk_used_bytes IS 'The filesystem of SYSTEM_DISK_PATH (Docker''s volumes); NULL when not measured.';

INSERT INTO permissions (name, description) VALUES
    ('system:read', 'View the Core server, processes, database and versions');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, 'system:read' FROM roles r WHERE r.name IN ('superadmin', 'admin');

-- +goose Down

DELETE FROM role_permissions WHERE permission = 'system:read';
DELETE FROM permissions WHERE name = 'system:read';

DROP TABLE core_host_samples;
DROP TABLE core_host;
DROP TABLE core_processes;
