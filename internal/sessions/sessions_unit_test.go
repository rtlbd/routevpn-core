package sessions_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// StatusAt boundaries: connected up to and including IdleAfter since the
// last handshake, idle up to and including Timeout, then disconnected; an
// ended session is disconnected whatever its handshake.
func TestStatusAtBoundaries(t *testing.T) {
	hs := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ended := hs.Add(time.Minute)
	for _, tc := range []struct {
		name  string
		since time.Duration
		ended bool
		want  sessions.Status
	}{
		{"handshake now", 0, false, sessions.StatusConnected},
		{"handshake slightly in the future (node clock ahead)", -time.Minute, false, sessions.StatusConnected},
		{"just before IdleAfter", sessions.IdleAfter - time.Nanosecond, false, sessions.StatusConnected},
		{"exactly IdleAfter", sessions.IdleAfter, false, sessions.StatusConnected},
		{"just after IdleAfter", sessions.IdleAfter + time.Nanosecond, false, sessions.StatusIdle},
		{"just before Timeout", sessions.Timeout - time.Nanosecond, false, sessions.StatusIdle},
		{"exactly Timeout", sessions.Timeout, false, sessions.StatusIdle},
		{"just after Timeout", sessions.Timeout + time.Nanosecond, false, sessions.StatusDisconnected},
		{"long silent, not yet swept", 24 * time.Hour, false, sessions.StatusDisconnected},
		{"ended, fresh handshake", 0, true, sessions.StatusDisconnected},
		{"ended, future handshake", -time.Minute, true, sessions.StatusDisconnected},
	} {
		s := &sessions.Session{LastHandshakeAt: hs}
		if tc.ended {
			s.EndedAt = &ended
		}
		if got := s.StatusAt(hs.Add(tc.since)); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	// The timings the design relies on (docs/modules/sessions.md): WireGuard
	// re-handshakes about every 2 minutes, so a live tunnel never looks idle.
	if sessions.IdleAfter <= 2*time.Minute || sessions.IdleAfter >= sessions.Timeout || sessions.Timeout != 10*time.Minute {
		t.Fatalf("IdleAfter %v, Timeout %v", sessions.IdleAfter, sessions.Timeout)
	}
}

// An oversized report is refused before any database work (a nil pool
// would panic otherwise).
func TestObserveRejectsOversizedBatch(t *testing.T) {
	s, err := sessions.NewService(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := make([]sessions.Handshake, sessions.MaxBatch+1)
	for i := range hs {
		hs[i] = sessions.Handshake{PeerID: uuid.New(), At: time.Now()}
	}
	if n, err := s.Observe(context.Background(), uuid.New(), hs); n != 0 || !errors.Is(err, sessions.ErrBatchTooLarge) {
		t.Fatalf("Observe = %d, %v", n, err)
	}
}

func TestNewServiceMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := sessions.NewService(nil, reg); err != nil {
		t.Fatal(err)
	}
	// A second service on the same registry is a wiring mistake, reported.
	if _, err := sessions.NewService(nil, reg); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, mf := range mfs {
		names[mf.GetName()] = true
	}
	// The vector has no series until a handshake is ignored; the counter
	// and the gauge are exported from the start.
	for _, n := range []string{"routevpn_vpn_sessions_opened_total", "routevpn_vpn_sessions_open"} {
		if !names[n] {
			t.Errorf("metric %s not exported (have %v)", n, names)
		}
	}
}

func TestSweepTask(t *testing.T) {
	s, err := sessions.NewService(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	task := s.SweepTask()
	// Sweeping every minute bounds how long a dead session stays open to
	// Timeout plus one minute.
	if task.Name != "vpn_session_sweep" || task.Interval != time.Minute || task.Run == nil {
		t.Fatalf("task: %+v", task)
	}
}
