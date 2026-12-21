-- Migration 00061: fleet address reclaim and key-sharing detection
-- (ADR-0048 Phase 3, step 3D; decisions 30 and 38)
--
-- * device_addresses.reclaim_requested_at: the reclaim sweep found the
--   device's fleet address unused for 30 days (no handshake on any node,
--   ipam.FleetReclaimAfter) and revoked its fleet installations. While it
--   is set the fleet reconciler installs nothing for the device, so the
--   installations are not created again before the address can be
--   released (ipam releases only when none is live, revoking included).
--   The sweep releases the address once they are gone; a handshake, a
--   profile request or a connect before that clears it (the device is in
--   use again). NULL for every existing row; the previous release neither
--   reads nor writes it.
-- * vpn_key_share_suspects: devices whose key had handshakes on two or
--   more nodes within one 3-minute window (decision 38), one row per
--   device: when it was last seen so and how many windows in a row. Two
--   windows in a row raise routevpn_vpn_fleet_key_shared_devices; nothing
--   is blocked. The worker's vpn_fleet_key_share task writes and prunes
--   the rows (a row not seen for a day is deleted); they hold no key
--   material and no address, only identifiers and counts.

-- +goose Up

ALTER TABLE device_addresses ADD COLUMN reclaim_requested_at timestamptz;
-- Set only on a live address (a released one is not reclaimed again).
-- NOT VALID, then validated: the table is small and every row passes
-- (the column is new), so validation only reads it.
ALTER TABLE device_addresses ADD CONSTRAINT device_addresses_reclaim_live CHECK (
    reclaim_requested_at IS NULL OR released_at IS NULL) NOT VALID;
ALTER TABLE device_addresses VALIDATE CONSTRAINT device_addresses_reclaim_live;

COMMENT ON COLUMN device_addresses.reclaim_requested_at IS 'The reclaim sweep found the live address unused for 30 days and revoked the device''s fleet installations; no installation is created while set (ADR-0048 decision 30, migration 00061).';

CREATE TABLE vpn_key_share_suspects (
    device_id        uuid        NOT NULL CONSTRAINT vpn_key_share_suspects_device_id_fkey REFERENCES devices (id) ON DELETE CASCADE,
    user_id          uuid        NOT NULL CONSTRAINT vpn_key_share_suspects_user_id_fkey REFERENCES users (id) ON DELETE CASCADE,
    first_seen_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at     timestamptz NOT NULL DEFAULT now(),
    -- Consecutive windows with handshakes on two or more nodes.
    streak           integer     NOT NULL DEFAULT 1,
    -- Nodes with a handshake in the last such window.
    nodes            integer     NOT NULL,
    -- When the streak first reached two (the device counts as shared).
    confirmed_at     timestamptz,

    CONSTRAINT vpn_key_share_suspects_pkey PRIMARY KEY (device_id),
    CONSTRAINT vpn_key_share_suspects_streak_positive CHECK (streak >= 1),
    CONSTRAINT vpn_key_share_suspects_nodes_valid CHECK (nodes >= 2),
    CONSTRAINT vpn_key_share_suspects_seen_order CHECK (last_seen_at >= first_seen_at)
);

CREATE INDEX vpn_key_share_suspects_user_idx ON vpn_key_share_suspects (user_id);
CREATE INDEX vpn_key_share_suspects_last_seen_idx ON vpn_key_share_suspects (last_seen_at);

COMMENT ON TABLE vpn_key_share_suspects IS 'Devices whose key had handshakes on two or more nodes in one 3-minute window (ADR-0048 decision 38); detection only. Rows not seen for a day are deleted.';

-- routevpn_app gets SELECT, INSERT, UPDATE and DELETE through the default
-- privileges (00020).

-- +goose Down

-- Refuse rather than silently drop reclaim marks or key-sharing records
-- (security review L2): without its mark an address being reclaimed would
-- be installed again by an older reconciler, and the suspects are the only
-- record of a detected key sharing. Clear them first: wait for the reclaim
-- sweep to release the marked addresses (or clear the marks as the owner)
-- and delete the suspects once they have been looked at.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM device_addresses WHERE reclaim_requested_at IS NOT NULL)
       OR EXISTS (SELECT 1 FROM vpn_key_share_suspects) THEN
        RAISE EXCEPTION 'migration 00061 down: fleet addresses marked for reclaim or key-sharing suspects exist; remove them first';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TABLE vpn_key_share_suspects;
ALTER TABLE device_addresses DROP CONSTRAINT device_addresses_reclaim_live;
ALTER TABLE device_addresses DROP COLUMN reclaim_requested_at;
