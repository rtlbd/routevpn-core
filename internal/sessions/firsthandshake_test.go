package sessions_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/sessions"
)

const firstHandshakeMetric = "routevpn_vpn_first_handshake_seconds"

// histogram returns the sample count, sum and per-bucket cumulative counts
// of a histogram without labels in reg.
func histogram(t *testing.T, reg *prometheus.Registry, name string) (uint64, float64, []uint64) {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		h := mf.GetMetric()[0].GetHistogram()
		var buckets []uint64
		for _, b := range h.GetBucket() {
			buckets = append(buckets, b.GetCumulativeCount())
		}
		return h.GetSampleCount(), h.GetSampleSum(), buckets
	}
	t.Fatalf("%s not exported", name)
	return 0, 0, nil
}

// activatedAt sets the peer's activation time.
func (f *fixture) activatedAt(id uuid.UUID, at time.Time) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET activated_at = $2 WHERE id = $1`, id, at); err != nil {
		f.t.Fatal(err)
	}
}

// TestFirstHandshakeObservedOncePerPeer: the first session of an active
// peer is observed once, as the time from activation to the session's
// start; later handshakes of that session and later sessions are not.
func TestFirstHandshakeObservedOncePerPeer(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "active")
	now := f.now()
	f.activatedAt(p.id, now.Add(-90*time.Second))
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now.Add(-60 * time.Second)}) != 1 {
		t.Fatal("not opened")
	}
	if c, sum, _ := histogram(t, f.reg, firstHandshakeMetric); c != 1 || sum != 30 {
		t.Fatalf("first session: count %d, sum %v; want 1, 30", c, sum)
	}
	// A later handshake of the same session.
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now.Add(-30 * time.Second)}) != 0 {
		t.Fatal("a second session opened")
	}
	// A second session of the peer.
	if err := sessions.CloseForPeer(f.ctx, f.pool, p.id); err != nil {
		t.Fatal(err)
	}
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: f.now()}) != 1 {
		t.Fatal("second session not opened")
	}
	if c, sum, _ := histogram(t, f.reg, firstHandshakeMetric); c != 1 || sum != 30 {
		t.Fatalf("after the second session: count %d, sum %v; want 1, 30", c, sum)
	}
	if got := f.metric("routevpn_vpn_sessions_opened_total", ""); got != 2 {
		t.Fatalf("sessions opened = %v", got)
	}
}

// TestFirstHandshakeNeedsAnActivation: a peer that handshakes while still
// provisioning has its first session before any activation, so it is never
// observed, not even by the session after its activation.
func TestFirstHandshakeNeedsAnActivation(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	p := f.peer(n, f.user(), "provisioning")
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: f.now().Add(-time.Minute)}) != 1 {
		t.Fatal("not opened")
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = 1 WHERE id = $1`, p.id); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CloseForPeer(f.ctx, f.pool, p.id); err != nil {
		t.Fatal(err)
	}
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: f.now()}) != 1 {
		t.Fatal("second session not opened")
	}
	if c, _, _ := histogram(t, f.reg, firstHandshakeMetric); c != 0 {
		t.Fatalf("observed %d samples; want none", c)
	}
}

// TestFirstHandshakeBeforeActivationCountsAsZero: a node clock behind the
// database can report the first handshake before the activation; it is
// observed as 0 rather than dropped. Peers of other nodes are not observed.
func TestFirstHandshakeBeforeActivationCountsAsZero(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1", "10.66.0.0/24")
	other := f.node("sg-2", "10.67.0.0/24")
	u := f.user()
	p, foreign := f.peer(n, u, "active"), f.peer(other, u, "active")
	now := f.now()
	f.activatedAt(p.id, now)
	f.activatedAt(foreign.id, now.Add(-time.Minute))
	if f.observe(n, sessions.Handshake{PeerID: p.id, At: now.Add(-2 * time.Minute)},
		sessions.Handshake{PeerID: foreign.id, At: now}) != 1 {
		t.Fatal("want exactly one session")
	}
	c, sum, buckets := histogram(t, f.reg, firstHandshakeMetric)
	if c != 1 || sum != 0 || buckets[0] != 1 {
		t.Fatalf("count %d, sum %v, buckets %v; want one sample of 0", c, sum, buckets)
	}
}

// TestFirstHandshakeMetricRegistration: the histogram is exported from the
// start with the shared connect latency buckets.
func TestFirstHandshakeMetricRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := sessions.NewService(nil, reg); err != nil {
		t.Fatal(err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var bounds []float64
	for _, mf := range mfs {
		if mf.GetName() == firstHandshakeMetric {
			for _, b := range mf.GetMetric()[0].GetHistogram().GetBucket() {
				bounds = append(bounds, b.GetUpperBound())
			}
		}
	}
	want := []float64{0.25, 0.5, 1, 2, 3, 5, 10, 15, 20, 30, 60, 120}
	if !slices.Equal(bounds, want) || !slices.Equal(sessions.ConnectLatencyBuckets(), want) {
		t.Fatalf("buckets %v (shared %v), want %v", bounds, sessions.ConnectLatencyBuckets(), want)
	}
	// Each call returns a new slice: a caller cannot change the buckets.
	b := sessions.ConnectLatencyBuckets()
	b[0] = 99
	if sessions.ConnectLatencyBuckets()[0] != 0.25 {
		t.Fatal("ConnectLatencyBuckets shares its slice")
	}
}
