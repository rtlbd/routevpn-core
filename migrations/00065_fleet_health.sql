-- Migration 00065: the fleet health snapshot (ADR-0048 Phase 3, security
-- review B2)
--
-- * vpn_fleet_health: one row, the result of the worker's last
--   vpn_fleet_health run (provisioning.ReadFleetHealth): the coverage
--   counts (missing installations and the coverage gap on healthy nodes),
--   the late renewals, the mode they were measured under and when.
--   GET /api/v1/admin/vpn/fleet reads it instead of counting coverage on
--   request, so an administrator's request costs one primary-key read and
--   cannot load the database at full scale. The counts are safe to lose:
--   the next run (every minute) writes them again.
--
-- A new table: the previous release neither reads nor writes it. The
-- application may read, insert and update the row; it never deletes it
-- (the DELETE right from the default privileges of 00020 is revoked).

-- +goose Up

CREATE TABLE vpn_fleet_health (
    id           smallint    NOT NULL DEFAULT 1,
    mode         text        NOT NULL,
    missing      bigint      NOT NULL,
    coverage_gap bigint      NOT NULL,
    renewal_late bigint      NOT NULL,
    measured_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT vpn_fleet_health_pkey PRIMARY KEY (id),
    CONSTRAINT vpn_fleet_health_one_row CHECK (id = 1),
    CONSTRAINT vpn_fleet_health_mode_valid CHECK (mode IN ('off', 'staff', 'all')),
    CONSTRAINT vpn_fleet_health_counts_valid CHECK (missing >= 0 AND coverage_gap >= 0 AND renewal_late >= 0)
);

COMMENT ON TABLE vpn_fleet_health IS 'The worker''s last fleet health measurement (vpn_fleet_health task, ADR-0048, migration 00065); one row, rewritten every minute.';

REVOKE DELETE ON vpn_fleet_health FROM routevpn_app;

-- +goose Down

DROP TABLE vpn_fleet_health;
