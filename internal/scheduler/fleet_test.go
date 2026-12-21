package scheduler

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// schedNode inserts an enrolled, enabled, healthy node with a fresh stream,
// one default engine and its IPv4 pool, and the given capabilities.
func schedNode(t *testing.T, pool *pgxpool.Pool, name, cidr string, maxPeers int, caps ...string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ($1, 'SG', 'City', 'sg', $1 || '.example.net', 51820, $2, 1000, 'enrolled', now(), 'enabled') RETURNING id`,
		name, maxPeers).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at)
		VALUES ($1, 'healthy', 'gw', now(), $2, now())`, id, append([]string{CapabilityPeers}, caps...)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, 'amneziawg', decode(repeat('ab', 32), 'hex'), 51820, $2, '{}')`, id, cidr); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO ip_pools (node_id, engine_id, family, cidr) VALUES ($1, 'default', 4, $2)`, id, cidr); err != nil {
		t.Fatal(err)
	}
	return id
}

// fleetRows inserts n live fleet installations on the node, each for a new
// device with its fleet address.
func fleetRows(t *testing.T, pool *pgxpool.Pool, node uuid.UUID, n int) {
	t.Helper()
	ctx := context.Background()
	for range n {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var user, device, key uuid.UUID
			email := uuid.NewString() + "@example.com"
			if err := tx.QueryRow(ctx, `
				WITH u AS (INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id),
				     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
				     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($1) || md5($1), 'hex') FROM d RETURNING id, device_id)
				SELECT d.user_id, d.id, k.id FROM d JOIN k ON k.device_id = d.id`, email).Scan(&user, &device, &key); err != nil {
				return err
			}
			addr, err := ipam.AllocateFleet(ctx, tx, device, ipam.IPv4)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, scope, fleet_pool_id, address,
				status, generation, applied_generation, activated_at, not_after)
				VALUES ($1, $2, $3, $4, 'fleet', $5, $6, 'active', 1, 1, now(), now() + interval '30 days')`, user, device, key, node, addr.PoolID, addr.Address)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// sessionRow inserts a live session peer on the node at 10.x.y.host.
func sessionRow(t *testing.T, pool *pgxpool.Pool, node uuid.UUID, host int) {
	t.Helper()
	email := uuid.NewString() + "@example.com"
	if _, err := pool.Exec(context.Background(), `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($2, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($2) || md5($2), 'hex') FROM d RETURNING id, device_id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, generation, applied_generation, activated_at)
		SELECT d.user_id, d.id, k.id, $1, p.id, set_masklen(host(p.cidr)::inet + $3, 32), 'active', 1, 1, now()
		FROM d JOIN k ON k.device_id = d.id, ip_pools p WHERE p.node_id = $1 AND p.family = 4`, node, email, host); err != nil {
		t.Fatal(err)
	}
}

// TestFleetInstallationsDoNotFillNodes: capacity counts session peers
// only, so fleet installations never make a node look full (ADR-0048
// decision 31); a node that reports fleet_address.v1 never receives a
// session peer (decision 39); Lock re-reads both.
func TestFleetInstallationsDoNotFillNodes(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	plain := schedNode(t, pool, "plain", "10.81.0.0/24", 3)
	fleet := schedNode(t, pool, "fleet", "10.82.0.0/24", 3, ipam.CapabilityFleetAddress)
	sessionRow(t, pool, plain, 2)
	sessionRow(t, pool, plain, 3)
	// Fleet rows on the ordinary node (as during a conversion) beyond
	// max_peers.
	fleetRows(t, pool, plain, 5)

	cands, err := Candidates(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uuid.UUID]Candidate{}
	for _, c := range cands {
		byID[c.NodeID] = c
	}
	p, f := byID[plain], byID[fleet]
	if p.LivePeers != 2 || p.EngineLivePeers != 2 || p.FleetNode {
		t.Fatalf("plain node: live %d engine %d fleet %v", p.LivePeers, p.EngineLivePeers, p.FleetNode)
	}
	if !Eligible(p, Request{}) {
		t.Fatalf("fleet installations made the plain node look full: %+v", p)
	}
	if !f.FleetNode || Eligible(f, Request{}) {
		t.Fatalf("fleet node: FleetNode %v eligible %v", f.FleetNode, Eligible(f, Request{}))
	}

	pl, err := Pick(cands, Request{}, rand.New(rand.NewPCG(1, 2)))
	if err != nil || pl.NodeID != plain {
		t.Fatalf("placement %+v %v", pl, err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		c, err := Lock(ctx, tx, pl, Request{})
		if err != nil {
			return err
		}
		if c.LivePeers != 2 || c.FleetNode {
			return fmt.Errorf("locked candidate: live %d fleet %v", c.LivePeers, c.FleetNode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := Lock(ctx, tx, Placement{NodeID: fleet, EngineID: "default"}, Request{})
		if err == nil {
			return fmt.Errorf("a fleet node was locked for a session peer")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCapacityCountUsesSessionIndex: the capacity counts are answered by
// vpn_peers_session_live_idx (the predicate matches the partial index).
// Sequential and bitmap scans are switched off so that the planner shows
// which index can answer the count on a small table.
func TestCapacityCountUsesSessionIndex(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := schedNode(t, pool, "node-a", "10.81.0.0/24", 100)
	sessionRow(t, pool, node, 2)
	fleetRows(t, pool, node, 3)
	// ANALYZE needs the table owner: as the app role it is skipped with a
	// warning only.
	if _, err := dbtest.OwnerPool(t, dsn).Exec(ctx, `ANALYZE vpn_peers`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `EXPLAIN `+candidateQuery+` WHERE n.id = $8 AND e.engine_id = $9`,
			append(queryArgs(), node, "default")...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		plan := strings.Join(lines, "\n")
		if n := strings.Count(plan, "vpn_peers_session_live_idx"); n < 2 {
			return fmt.Errorf("the capacity counts do not use vpn_peers_session_live_idx (%d):\n%s", n, plan)
		}
		for _, l := range lines {
			if strings.Contains(l, "vpn_peers") {
				t.Log(strings.TrimSpace(l))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
