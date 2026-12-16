package scheduler

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestCandidatesReadPositionLoadAndProbe runs the candidate query against
// the database (as the application role): node positions with the
// country-centroid fallback, fresh and stale load figures, the probe
// result and the restart window (ADR-0040). Lock re-reads the same
// columns.
func TestCandidatesReadPositionLoadAndProbe(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	n := 0
	node := func(country string, lat, lon *float64, status string, args ...any) uuid.UUID {
		t.Helper()
		n++
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
			bandwidth_mbps, enrolment_status, enrolled_at, admin_state, latitude, longitude)
			VALUES ($1, $2, 'City', 'sg', $1 || '.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled', $3, $4) RETURNING id`,
			fmt.Sprintf("n-%d", n), country, lat, lon).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at`+status,
			append([]any{id}, args...)...); err != nil {
			t.Fatal(err)
		}
		key := make([]byte, 32)
		_, _ = rand.Read(key) // crypto/rand.Read never fails
		cidr := fmt.Sprintf("10.80.%d.0/24", n)
		if _, err := pool.Exec(ctx, `INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params)
			VALUES ($1, 'amneziawg', $2, 51820, $3, '{}')`, id, key, cidr); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO ip_pools (node_id, engine_id, family, cidr) VALUES ($1, 'default', 4, $2)`, id, cidr); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f := func(v float64) *float64 { return &v }

	// Own position, fresh load, a passed probe, up for an hour.
	sg := node("SG", f(1.29), f(103.85), `, cpu_ewma, memory_ratio, uplink_ratio_ewma, load_updated_at, booted_at,
			last_probe_at, last_probe_ok, last_probe_stage, last_probe_ms)
		VALUES ($1, 'healthy', 'gw', now(), '{peers.v1}', now(), 42.5, 0.5, 0.25, now() - interval '20 seconds', now() - interval '1 hour',
			now(), true, 'done', 120)`)
	// No position (the centroid of DE), stale load, a failed probe, just
	// restarted.
	de := node("DE", nil, nil, `, cpu_ewma, memory_ratio, uplink_ratio_ewma, load_updated_at, booted_at,
			last_probe_at, last_probe_ok, last_probe_stage, last_probe_ms, last_probe_error)
		VALUES ($1, 'healthy', 'gw', now(), '{peers.v1}', now(), 80, 0.9, 0.7, now() - interval '10 minutes', now() - interval '1 minute',
			now(), false, 'handshake', 3000, 'no handshake')`)
	// A country without a centroid, fresh load without a memory figure, no
	// probe yet, no boot time (an Agent through an older gateway).
	zz := node("ZZ", nil, nil, `, cpu_ewma, uplink_ratio_ewma, load_updated_at)
		VALUES ($1, 'healthy', 'gw', now(), '{peers.v1}', now(), 10, 0.05, now())`)
	// Nothing new at all: a node from before ADR-0040.
	old := node("SG", nil, nil, `) VALUES ($1, 'healthy', 'gw', now(), '{peers.v1}', now())`)

	cands, err := Candidates(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uuid.UUID]Candidate{}
	for _, c := range cands {
		byID[c.NodeID] = c
	}
	if len(byID) != 4 {
		t.Fatalf("%d candidates", len(cands))
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
	sgCentroid, _ := geo.CountryCentroid("SG")
	deCentroid, _ := geo.CountryCentroid("DE")
	for _, tc := range []struct {
		name                     string
		id                       uuid.UUID
		pos                      geo.Point
		hasPos, hasLoad          bool
		cpu, mem, uplink         float64
		probeFailing, justBooted bool
	}{
		{"sg", sg, geo.Point{Lat: 1.29, Lon: 103.85}, true, true, 42.5, 0.5, 0.25, false, false},
		{"de", de, deCentroid, true, false, 0, 0, 0, true, true},
		{"zz", zz, geo.Point{}, false, true, 10, 0, 0.05, false, false},
		{"old", old, sgCentroid, true, false, 0, 0, 0, false, false},
	} {
		c, ok := byID[tc.id]
		if !ok {
			t.Fatalf("%s missing", tc.name)
		}
		if !Eligible(c, Request{}) {
			t.Errorf("%s not eligible: %+v", tc.name, c)
		}
		if c.HasPosition != tc.hasPos || !near(c.Position.Lat, tc.pos.Lat) || !near(c.Position.Lon, tc.pos.Lon) {
			t.Errorf("%s position %v %v", tc.name, c.Position, c.HasPosition)
		}
		if c.HasLoad != tc.hasLoad || !near(c.CPU, tc.cpu) || !near(c.MemoryRatio, tc.mem) || !near(c.UplinkRatio, tc.uplink) {
			t.Errorf("%s load %v %v %v %v", tc.name, c.HasLoad, c.CPU, c.MemoryRatio, c.UplinkRatio)
		}
		if c.ProbeFailing != tc.probeFailing || c.JustBooted != tc.justBooted {
			t.Errorf("%s probe %v booted %v", tc.name, c.ProbeFailing, c.JustBooted)
		}
	}

	// A probe that passes again clears ProbeFailing.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET last_probe_ok = true, last_probe_stage = 'done', last_probe_error = NULL
		WHERE node_id = $1`, de); err != nil {
		t.Fatal(err)
	}
	// Lock reads the same columns, with its own parameters after them.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, id := range []uuid.UUID{sg, de} {
			c, err := Lock(ctx, tx, Placement{NodeID: id, EngineID: DefaultEngineID}, Request{})
			if err != nil {
				return err
			}
			if c.NodeID != id || c.ProbeFailing || !c.HasPosition {
				return fmt.Errorf("locked candidate %+v", c)
			}
			if id == sg && (!c.HasLoad || !near(c.CPU, 42.5)) {
				return fmt.Errorf("locked load %+v", c)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The geo scheduler places a client in Singapore on the nearest node
	// with load data in range, and the figures steer it (SG over its CPU
	// limit moves the choice elsewhere).
	s, err := NewWithOptions(Options{Mode: ModeGeo, Rand: seededSource(1)})
	if err != nil {
		t.Fatal(err)
	}
	client := geo.Client{Known: true, Point: geo.Point{Lat: 1.35, Lon: 103.8}}
	pl, err := s.Pick(cands, Request{Client: client, PreviousNode: sg})
	if err != nil || pl.NodeID != sg {
		t.Fatalf("pick %v %v", pl, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET cpu_ewma = 99 WHERE node_id = $1`, sg); err != nil {
		t.Fatal(err)
	}
	if cands, err = Candidates(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if pl, err := s.Pick(cands, Request{Client: client, PreviousNode: sg}); err != nil || pl.NodeID == sg {
		t.Fatalf("pick over the limit %v %v", pl, err)
	}
	if move, reason := s.ShouldMove(cands, Placement{NodeID: sg, EngineID: DefaultEngineID}, Request{Client: client}); !move || reason != MoveLimits {
		t.Fatalf("should move: %v %q", move, reason)
	}
}
