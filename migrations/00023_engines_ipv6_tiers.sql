-- Migration 00023: several engines per node, IPv6 tunnel addresses, node
-- tiers (ADR-0025, docs/modules/ipam.md, scheduler.md, vpn-provisioning.md)
--
-- Engines. A node may run several engines (for example two 3x-ui AmneziaWG
-- inbounds with different ports, subnets or obfuscation), each identified
-- by an engine_id the Agent chooses. Existing rows become engine "default",
-- the engine of an Agent that reports one. An engine the Agent stops
-- reporting is withdrawn (withdrawn_at): it keeps its history but gets no
-- new peers.
--
-- IPv6. An engine may add an IPv6 tunnel subnet to its mandatory IPv4 one
-- (3x-ui has no IPv6-only inbound, gate 8). Pools are per (node, engine,
-- family); a peer always has an IPv4 address and, on a dual-stack engine,
-- an IPv6 address from the engine's IPv6 pool. IPv6 pools are /64 to /120;
-- the network address and the first host (the server) are never allocated.
-- Pools of one node must not overlap (3x-ui enforces address uniqueness
-- across a whole instance); that is checked by the application under the
-- node's row lock.
--
-- Tiers. A node serves a set of plan tiers (default {standard}); a
-- subscription is placed only on nodes that serve its tier.

-- +goose Up

-- Engines --------------------------------------------------------------------
ALTER TABLE vpn_node_engines
    ADD COLUMN engine_id    text NOT NULL DEFAULT 'default',
    ADD COLUMN ipv6_subnet  cidr,
    ADD COLUMN withdrawn_at timestamptz,
    ADD CONSTRAINT vpn_node_engines_engine_id_format CHECK (engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    ADD CONSTRAINT vpn_node_engines_subnet_v6 CHECK (
        ipv6_subnet IS NULL OR (family(ipv6_subnet) = 6 AND masklen(ipv6_subnet) BETWEEN 64 AND 120));
ALTER TABLE vpn_node_engines DROP CONSTRAINT vpn_node_engines_pkey;
ALTER TABLE vpn_node_engines ADD CONSTRAINT vpn_node_engines_pkey PRIMARY KEY (node_id, engine_id);
-- Two present engines of a node cannot share a port.
CREATE UNIQUE INDEX vpn_node_engines_port_uq ON vpn_node_engines (node_id, listen_port) WHERE withdrawn_at IS NULL;

-- Pools ----------------------------------------------------------------------
ALTER TABLE ip_pools
    ADD COLUMN engine_id text NOT NULL DEFAULT 'default',
    ADD CONSTRAINT ip_pools_engine_id_format CHECK (engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$');
ALTER TABLE ip_pools DROP CONSTRAINT ip_pools_family_supported;
ALTER TABLE ip_pools ADD CONSTRAINT ip_pools_family_supported CHECK (family IN (4, 6));
ALTER TABLE ip_pools DROP CONSTRAINT ip_pools_prefix_range;
-- IPv4 /16 … /29 (5 to 65 533 peers); IPv6 /64 … /120 (/128 would leave no
-- room, and 3x-ui allocates nothing from it).
ALTER TABLE ip_pools ADD CONSTRAINT ip_pools_prefix_range CHECK (
    (family = 4 AND masklen(cidr) BETWEEN 16 AND 29) OR (family = 6 AND masklen(cidr) BETWEEN 64 AND 120));
DROP INDEX ip_pools_node_family_uq;
CREATE UNIQUE INDEX ip_pools_node_engine_family_uq ON ip_pools (node_id, engine_id, family);

-- Peers ----------------------------------------------------------------------
ALTER TABLE vpn_peers
    ADD COLUMN engine_id  text NOT NULL DEFAULT 'default',
    ADD COLUMN pool_v6_id uuid REFERENCES ip_pools (id) ON DELETE SET NULL (pool_v6_id),
    ADD COLUMN address_v6 inet,
    ADD CONSTRAINT vpn_peers_engine_id_format CHECK (engine_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    ADD CONSTRAINT vpn_peers_address_v6_host CHECK (
        address_v6 IS NULL OR (family(address_v6) = 6 AND masklen(address_v6) = 128)),
    -- A pool implies an address. A deleted IPv6 pool leaves the address of
    -- finished peers as history, but never of a live peer.
    ADD CONSTRAINT vpn_peers_v6_pool_needs_address CHECK (pool_v6_id IS NULL OR address_v6 IS NOT NULL),
    ADD CONSTRAINT vpn_peers_live_v6_has_pool CHECK (
        address_v6 IS NULL OR pool_v6_id IS NOT NULL OR status NOT IN ('provisioning', 'active', 'revoking'));

CREATE UNIQUE INDEX vpn_peers_live_address_v6_uq ON vpn_peers (pool_v6_id, address_v6)
    WHERE address_v6 IS NOT NULL AND status IN ('provisioning', 'active', 'revoking');
CREATE INDEX vpn_peers_pool_v6_released_idx ON vpn_peers (pool_v6_id, address_v6)
    WHERE address_v6 IS NOT NULL AND status IN ('revoked', 'failed');
CREATE INDEX vpn_peers_engine_live_idx ON vpn_peers (node_id, engine_id)
    WHERE status IN ('provisioning', 'active', 'revoking');
-- Quarantine is per node and address (ipam.Allocate), across pools.
CREATE INDEX vpn_peers_node_released_idx ON vpn_peers (node_id, address) WHERE status IN ('revoked', 'failed');
CREATE INDEX vpn_peers_node_v6_released_idx ON vpn_peers (node_id, address_v6)
    WHERE status IN ('revoked', 'failed') AND address_v6 IS NOT NULL;

-- Tiers ----------------------------------------------------------------------
ALTER TABLE vpn_nodes
    ADD COLUMN tiers text[] NOT NULL DEFAULT '{standard}',
    -- 1-16 tier names in the plans' tier format, no NULL elements
    -- (array_to_string skips NULLs, so they are excluded separately).
    ADD CONSTRAINT vpn_nodes_tiers_valid CHECK (
        cardinality(tiers) BETWEEN 1 AND 16
        AND array_position(tiers, NULL) IS NULL
        AND array_to_string(tiers, ',') ~ '^[a-z][a-z0-9_-]{0,31}(,[a-z][a-z0-9_-]{0,31})*$');

-- +goose Down

-- Refuse rather than silently drop data the earlier schema cannot hold.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_node_engines WHERE engine_id <> 'default')
       OR EXISTS (SELECT 1 FROM ip_pools WHERE engine_id <> 'default' OR family <> 4)
       OR EXISTS (SELECT 1 FROM vpn_peers WHERE engine_id <> 'default' OR address_v6 IS NOT NULL) THEN
        RAISE EXCEPTION 'migration 00023 down: non-default engines, IPv6 pools or IPv6 peer addresses exist; remove them first';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE vpn_nodes DROP CONSTRAINT vpn_nodes_tiers_valid, DROP COLUMN tiers;

DROP INDEX vpn_peers_node_v6_released_idx;
DROP INDEX vpn_peers_node_released_idx;
DROP INDEX vpn_peers_engine_live_idx;
DROP INDEX vpn_peers_pool_v6_released_idx;
DROP INDEX vpn_peers_live_address_v6_uq;
ALTER TABLE vpn_peers
    DROP CONSTRAINT vpn_peers_live_v6_has_pool,
    DROP CONSTRAINT vpn_peers_v6_pool_needs_address,
    DROP CONSTRAINT vpn_peers_address_v6_host,
    DROP CONSTRAINT vpn_peers_engine_id_format,
    DROP COLUMN address_v6,
    DROP COLUMN pool_v6_id,
    DROP COLUMN engine_id;

DROP INDEX ip_pools_node_engine_family_uq;
CREATE UNIQUE INDEX ip_pools_node_family_uq ON ip_pools (node_id, family);
ALTER TABLE ip_pools DROP CONSTRAINT ip_pools_prefix_range;
ALTER TABLE ip_pools ADD CONSTRAINT ip_pools_prefix_range CHECK (masklen(cidr) BETWEEN 16 AND 29);
ALTER TABLE ip_pools DROP CONSTRAINT ip_pools_family_supported;
ALTER TABLE ip_pools ADD CONSTRAINT ip_pools_family_supported CHECK (family = 4);
ALTER TABLE ip_pools DROP CONSTRAINT ip_pools_engine_id_format, DROP COLUMN engine_id;

DROP INDEX vpn_node_engines_port_uq;
ALTER TABLE vpn_node_engines DROP CONSTRAINT vpn_node_engines_pkey;
ALTER TABLE vpn_node_engines ADD CONSTRAINT vpn_node_engines_pkey PRIMARY KEY (node_id);
ALTER TABLE vpn_node_engines
    DROP CONSTRAINT vpn_node_engines_subnet_v6,
    DROP CONSTRAINT vpn_node_engines_engine_id_format,
    DROP COLUMN withdrawn_at,
    DROP COLUMN ipv6_subnet,
    DROP COLUMN engine_id;
