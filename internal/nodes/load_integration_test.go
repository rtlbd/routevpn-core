package nodes_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// nodeLoadRow is a node's load figures as stored in vpn_node_status.
type nodeLoadRow struct {
	cpu, mem, uplink *float64
	updatedAt        *time.Time
	bootedAt         *time.Time
	lastBeat         *time.Time
}

func (f *fixture) load(id uuid.UUID) nodeLoadRow {
	f.t.Helper()
	var r nodeLoadRow
	if err := f.pool.QueryRow(f.ctx, `
		SELECT cpu_ewma::float8, memory_ratio::float8, uplink_ratio_ewma::float8, load_updated_at, booted_at, last_heartbeat_at
		FROM vpn_node_status WHERE node_id = $1`, id).Scan(&r.cpu, &r.mem, &r.uplink, &r.updatedAt, &r.bootedAt, &r.lastBeat); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// backdateLoad moves the load figures' time back, as if the previous heartbeat
// had come d earlier.
func (f *fixture) backdateLoad(id uuid.UUID, d time.Duration) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET load_updated_at = load_updated_at - $2::interval WHERE node_id = $1`,
		id, d.String()); err != nil {
		f.t.Fatal(err)
	}
}

func TestHeartbeatStoresLoad(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1") // 1000 Mbit/s
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	near := func(name string, got *float64, want float64) {
		t.Helper()
		if got == nil || math.Abs(*got-want) > 0.01 {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}
	beat := func(cpu float64, tx uint64) {
		t.Helper()
		in := okBeat()
		in.CPUPercent, in.TxBytesPerSec = cpu, tx
		if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
			t.Fatal(err)
		}
	}

	if got := f.load(n.ID); got.cpu != nil || got.updatedAt != nil || got.bootedAt != nil {
		t.Fatalf("load before the first heartbeat: %+v", got)
	}
	// The first heartbeat sets the figures: 1 of 4 GiB, 500 Mbit/s out.
	beat(40, 62_500_000)
	got := f.load(n.ID)
	near("cpu", got.cpu, 40)
	near("memory", got.mem, 0.25)
	near("uplink", got.uplink, 0.5)
	if got.updatedAt == nil || !got.updatedAt.Equal(*got.lastBeat) || got.bootedAt == nil ||
		!got.bootedAt.Equal(got.lastBeat.Add(-time.Hour)) {
		t.Fatalf("times: %+v", got)
	}

	// One half-life later the means are half way to the new sample.
	f.backdateLoad(n.ID, nodes.LoadHalfLife)
	beat(80, 0)
	got = f.load(n.ID)
	near("cpu", got.cpu, 60)
	near("uplink", got.uplink, 0.25)

	// After a gap longer than LoadResetGap they start again.
	f.backdateLoad(n.ID, nodes.LoadResetGap+time.Minute)
	beat(10, 125_000_000) // 1 Gbit/s on 1 Gbit/s
	got = f.load(n.ID)
	near("cpu", got.cpu, 10)
	near("uplink", got.uplink, 1)

	// No memory total: no ratio, the means carry on.
	in := okBeat()
	in.MemoryUsedBytes, in.MemoryTotalBytes = 0, 0
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatal(err)
	}
	if got = f.load(n.ID); got.mem != nil || got.cpu == nil {
		t.Fatalf("load without a memory total: %+v", got)
	}

	// A bandwidth change applies to the next sample.
	if _, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{BandwidthMbps: ptr(100)}); err != nil {
		t.Fatal(err)
	}
	f.backdateLoad(n.ID, nodes.LoadResetGap+time.Minute)
	beat(10, 6_250_000) // 50 Mbit/s on 100
	near("uplink", f.load(n.ID).uplink, 0.5)

	// Re-enrolment clears them.
	f.enrol(n.ID)
	if got = f.load(n.ID); got.cpu != nil || got.mem != nil || got.uplink != nil || got.updatedAt != nil || got.bootedAt != nil {
		t.Fatalf("load after re-enrolment: %+v", got)
	}
}

func TestNodePosition(t *testing.T) {
	f := newFixture(t)
	var ve *users.ValidationError
	fieldOf := func(err error) string {
		t.Helper()
		if !errors.As(err, &ve) || len(ve.Fields) != 1 {
			t.Fatalf("want one field error, got %v", err)
		}
		return ve.Fields[0].Field
	}

	n := f.node("bd-1")
	if n.Latitude != nil || n.Longitude != nil {
		t.Fatalf("position by default: %v %v", n.Latitude, n.Longitude)
	}
	with := fields("bd-2")
	with.Latitude, with.Longitude = ptr(23.8103), ptr(90.4125)
	m, err := f.svc.Create(f.ctx, f.boss, with)
	if err != nil || m.Latitude == nil || *m.Latitude != 23.8103 || *m.Longitude != 90.4125 {
		t.Fatalf("create with a position: %+v %v", m, err)
	}

	for _, c := range []struct {
		f    nodes.Fields
		want string
	}{
		{nodes.Fields{Latitude: ptr(1.0)}, "longitude"},
		{nodes.Fields{Longitude: ptr(1.0)}, "latitude"},
		{nodes.Fields{Latitude: ptr(90.0001), Longitude: ptr(0.0)}, "latitude"},
		{nodes.Fields{Latitude: ptr(0.0), Longitude: ptr(-180.5)}, "longitude"},
		{nodes.Fields{Latitude: ptr(math.NaN()), Longitude: ptr(0.0)}, "latitude"},
		{nodes.Fields{Latitude: ptr(0.0), Longitude: ptr(math.Inf(1))}, "longitude"},
		{nodes.Fields{Latitude: ptr(0.0), Longitude: ptr(0.0), ClearPosition: true}, "latitude"},
	} {
		if _, err := f.svc.Update(f.ctx, f.boss, n.ID, c.f); fieldOf(err) != c.want {
			t.Fatalf("%+v: field %s, want %s", c.f, ve.Fields[0].Field, c.want)
		}
	}

	up, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{Latitude: ptr(-90.0), Longitude: ptr(180.0)})
	if err != nil || *up.Latitude != -90 || *up.Longitude != 180 {
		t.Fatalf("set: %+v %v", up, err)
	}
	if up, err = f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{MaxPeers: ptr(10)}); err != nil || up.Latitude == nil {
		t.Fatalf("other change dropped the position: %+v %v", up, err)
	}
	if up, err = f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{ClearPosition: true}); err != nil || up.Latitude != nil || up.Longitude != nil {
		t.Fatalf("clear: %+v %v", up, err)
	}
	if got := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_updated'
		AND metadata->'fields' @> '["latitude", "longitude"]'`); got != 2 {
		t.Fatalf("position audits: %d", got)
	}
}
