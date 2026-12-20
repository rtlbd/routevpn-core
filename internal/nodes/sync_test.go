package nodes

import (
	"testing"
	"time"
)

func TestSyncState(t *testing.T) {
	d := func(s float64) *time.Duration {
		v := time.Duration(s * float64(time.Second))
		return &v
	}
	for _, c := range []struct {
		name              string
		snapshotting      bool
		desired, durable  int64
		pending, unstored *time.Duration
		want              SyncState
	}{
		{"nothing at all", false, 0, 0, nil, nil, SyncInSync},
		{"stored everything", false, 7, 7, nil, nil, SyncInSync},
		{"fresh pending change", false, 7, 7, d(3), d(3), SyncInSync},
		{"pending exactly at the grace", false, 7, 7, d(10), d(10), SyncInSync},
		{"pending past the grace", false, 7, 7, d(11), d(11), SyncCatchingUp},
		{"pending past the lag", false, 7, 7, d(61), d(61), SyncLagging},
		{"behind, fresh", false, 9, 7, nil, d(2), SyncCatchingUp},
		{"behind exactly at the lag", false, 9, 7, nil, d(60), SyncCatchingUp},
		{"behind past the lag", false, 9, 7, nil, d(60.5), SyncLagging},
		{"behind, no change in the log", false, 9, 7, nil, nil, SyncCatchingUp},
		{"snapshot wins over lag", true, 9, 7, d(300), d(300), SyncSnapshot},
		{"snapshot wins over in sync", true, 7, 7, nil, nil, SyncSnapshot},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := syncState(c.snapshotting, c.desired, c.durable, c.pending, c.unstored); got != c.want {
				t.Fatalf("syncState = %s, want %s", got, c.want)
			}
		})
	}
}

func TestSyncAge(t *testing.T) {
	if age(nil) != nil {
		t.Fatal("age(nil) is not nil")
	}
	neg, pos := -0.25, 1.5
	if a := age(&neg); a == nil || *a != 0 {
		t.Fatalf("negative age not clamped: %v", a)
	}
	if a := age(&pos); a == nil || *a != 1500*time.Millisecond {
		t.Fatalf("age(1.5) = %v", a)
	}
	s := Sync{DesiredRevision: 12, DurableRevision: 9}
	if s.Behind() != 3 {
		t.Fatalf("Behind = %d", s.Behind())
	}
}
