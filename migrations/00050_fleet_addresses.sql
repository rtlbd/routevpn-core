-- Migration 00050: the fleet pool and stable device addresses (ADR-0048
-- Phase 3, decisions 7, 15 and 19; owner decisions D1, D2 and D5)
--
-- Fleet-wide installations (scope 'fleet', migration 00051) give a device
-- one tunnel address that is the same on every fleet node, so the phone
-- can switch nodes without a new address. The address belongs to the
-- device and comes from a fleet pool, not from a node's ip_pools row
-- (decision 15, plan option B): the 3x-ui path's per-node IPAM is
-- untouched.
--
-- * vpn_fleet_pools: one row per address family. The IPv4 row is seeded
--   here and fixed at 10.200.0.0/16 (the Agent hard-codes the range);
--   65,532 addresses are usable after the network address, the engine's
--   own address 10.200.0.1, the probe address 10.200.255.254 and the
--   broadcast address. The IPv6 row, a unique local /64 (RFC 4193, inside
--   fd00::/8), is inserted by the API at start-up from
--   VPN_FLEET_IPV6_CIDR and never changed by the application (D5). The
--   application may read and insert rows and never change their range or
--   delete them, so a range cannot move under addresses that nodes hold.
--   Its only UPDATE right is the column last_allocated_at: SELECT ... FOR
--   UPDATE, the allocator's pool lock, needs UPDATE on at least one column
--   of the table, and the allocator records when it last handed out an
--   address there.
-- * device_addresses: a device's fleet address per family (PK device,
--   family). A live address (released_at NULL) is unique; a released one
--   stays in quarantine until quarantine_until (24 h after the release,
--   ipam.Quarantine) before another device may get it. Rows are kept for
--   the device's lifetime and re-used when the device needs an address
--   again, so the application may insert and update but never delete.
--   Allocation takes the lowest free address under a row lock on the
--   fleet pool (internal/ipam/fleet.go).
--
-- Nothing writes device_addresses before the Phase 3 release turns fleet
-- mode on (VPN_FLEET_MODE). The previous release neither reads nor writes
-- either table and runs against this schema unchanged.

-- +goose Up

CREATE TABLE vpn_fleet_pools (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    family     smallint    NOT NULL,
    cidr       cidr        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    -- When the allocator last handed out an address of the pool.
    last_allocated_at timestamptz,

    CONSTRAINT vpn_fleet_pools_family_valid CHECK (family IN (4, 6)),
    CONSTRAINT vpn_fleet_pools_family_matches CHECK (family(cidr) = family),
    -- The Agent hard-codes the IPv4 fleet range (ADR-0048 decision 7).
    CONSTRAINT vpn_fleet_pools_ipv4_fixed CHECK (family <> 4 OR cidr = '10.200.0.0/16'::cidr),
    -- One unique local /64 (RFC 4193).
    CONSTRAINT vpn_fleet_pools_ipv6_ula CHECK (family <> 6 OR (masklen(cidr) = 64 AND cidr << 'fd00::/8'::cidr))
);

CREATE UNIQUE INDEX vpn_fleet_pools_family_uq ON vpn_fleet_pools (family);

COMMENT ON TABLE vpn_fleet_pools IS 'Fleet address pools (ADR-0048 decision 15), one row per family; the application may only read and insert (migration 00050).';
COMMENT ON COLUMN vpn_fleet_pools.cidr IS 'IPv4: always 10.200.0.0/16. IPv6: the deployment''s ULA /64 (VPN_FLEET_IPV6_CIDR), inserted once by the API.';

INSERT INTO vpn_fleet_pools (family, cidr) VALUES (4, '10.200.0.0/16');

-- Read and insert only: a pool's range never changes and a pool is never
-- removed while addresses may refer to it. The one column grant lets the
-- allocator lock the row (SELECT ... FOR UPDATE needs UPDATE on a column)
-- and stamp last_allocated_at; family and cidr stay fixed.
REVOKE UPDATE, DELETE ON vpn_fleet_pools FROM routevpn_app;
GRANT UPDATE (last_allocated_at) ON vpn_fleet_pools TO routevpn_app;

CREATE TABLE device_addresses (
    device_id        uuid        NOT NULL CONSTRAINT device_addresses_device_id_fkey REFERENCES devices (id) ON DELETE RESTRICT,
    family           smallint    NOT NULL,
    pool_id          uuid        NOT NULL CONSTRAINT device_addresses_pool_id_fkey REFERENCES vpn_fleet_pools (id) ON DELETE RESTRICT,
    address          inet        NOT NULL,
    allocated_at     timestamptz NOT NULL DEFAULT now(),
    released_at      timestamptz,
    quarantine_until timestamptz,
    updated_at       timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT device_addresses_pkey PRIMARY KEY (device_id, family),
    CONSTRAINT device_addresses_family_valid CHECK (family IN (4, 6)),
    CONSTRAINT device_addresses_address_host CHECK (
        family(address) = family AND masklen(address) = CASE family WHEN 4 THEN 32 ELSE 128 END),
    -- Released and quarantined together; the quarantine ends after the
    -- release.
    CONSTRAINT device_addresses_release_consistency CHECK (
        (released_at IS NULL) = (quarantine_until IS NULL)
        AND (quarantine_until IS NULL OR quarantine_until >= released_at)),
    CONSTRAINT device_addresses_release_order CHECK (released_at IS NULL OR released_at >= allocated_at)
);

-- A live address belongs to one device.
CREATE UNIQUE INDEX device_addresses_live_address_uq ON device_addresses (address) WHERE released_at IS NULL;
-- Allocation skips addresses still in quarantine.
CREATE INDEX device_addresses_quarantine_idx ON device_addresses (address, quarantine_until) WHERE released_at IS NOT NULL;
-- The 30-day reclaim sweep reads live addresses by age.
CREATE INDEX device_addresses_live_allocated_idx ON device_addresses (allocated_at) WHERE released_at IS NULL;
-- The pool's foreign key (no pool is ever deleted, but RESTRICT checks
-- need an index to stay cheap) and per-pool usage counts.
CREATE INDEX device_addresses_pool_idx ON device_addresses (pool_id);

CREATE TRIGGER device_addresses_set_updated_at
    BEFORE UPDATE ON device_addresses
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

COMMENT ON TABLE device_addresses IS 'A device''s fleet address per family (ADR-0048 Phase 3); released addresses are quarantined until quarantine_until. Never deleted by the application.';
COMMENT ON COLUMN device_addresses.quarantine_until IS 'Set with released_at (24 h later, ipam.Quarantine): no other device gets the address before then.';

-- Rows are kept for the device's lifetime: no DELETE.
REVOKE DELETE ON device_addresses FROM routevpn_app;

-- +goose Down

-- Refuse rather than silently drop fleet addresses or the deployment's IPv6
-- range (security review L2): a device's address is what every fleet node
-- knows it by, and the IPv6 ULA /64 is generated once and must never
-- change (decision 33). Fleet addresses must be gone first: turn
-- VPN_FLEET_MODE off, let the revocations and the releases finish, then
-- remove the rows as the owner (the application never deletes them).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM device_addresses) OR EXISTS (SELECT 1 FROM vpn_fleet_pools WHERE family = 6) THEN
        RAISE EXCEPTION 'migration 00050 down: fleet addresses (device_addresses) or the IPv6 fleet range exist; remove them first';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TABLE device_addresses;
DROP TABLE vpn_fleet_pools;
