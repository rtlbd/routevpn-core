package vpn

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/geo"
)

// fakeDNS answers from a table and counts lookups; a missing name fails.
type fakeDNS struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	lookups atomic.Int64
}

func (d *fakeDNS) set(host string, addrs ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.answers == nil {
		d.answers = map[string][]netip.Addr{}
	}
	if len(addrs) == 0 {
		delete(d.answers, host)
		return
	}
	var out []netip.Addr
	for _, a := range addrs {
		out = append(out, netip.MustParseAddr(a))
	}
	d.answers[host] = out
}

func (d *fakeDNS) resolve(_ context.Context, host string) ([]netip.Addr, error) {
	d.lookups.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.answers[host]; ok {
		return a, nil
	}
	return nil, errors.New("no such host")
}

// fakeHosts is a settable public_host list.
type fakeHosts struct {
	mu    sync.Mutex
	hosts []string
	err   error
	calls atomic.Int64
}

func (h *fakeHosts) set(err error, hosts ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hosts, h.err = hosts, err
}

func (h *fakeHosts) list(context.Context) ([]string, error) {
	h.calls.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hosts, h.err
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestNodeAddressesLookup(t *testing.T) {
	ctx := context.Background()
	dns := &fakeDNS{}
	hosts := &fakeHosts{}
	dns.set("sg-1.example.net", "198.51.100.1", "2001:db8::1")
	dns.set("us-1.example.net", "198.51.100.2")
	hosts.set(nil, "203.0.113.7", "SG-1.Example.NET", "us-1.example.net", "2001:db8::77", "gone.example.net")
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: dns.resolve})

	// Nothing is known before the first load, and nothing loads by itself.
	if member, loaded := n.Lookup(addr("203.0.113.7")); member || loaded {
		t.Fatal("answered before the first load")
	}
	if hosts.calls.Load() != 0 {
		t.Fatal("Lookup loaded the set")
	}
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]bool{
		"203.0.113.7":         true, // IP literal, never looked up
		"::ffff:203.0.113.7":  true, // IPv4-mapped form of the same address
		"2001:db8::77":        true,
		"198.51.100.1":        true, // host names, case-insensitive
		"2001:db8::1":         true,
		"198.51.100.2":        true,
		"198.51.100.3":        false,
		"192.0.2.1":           false,
		"::ffff:198.51.100.9": false,
	} {
		if member, loaded := n.Lookup(addr(ip)); member != want || !loaded {
			t.Errorf("Lookup(%s) = %v, %v; want %v, true", ip, member, loaded, want)
		}
	}
	if member, loaded := n.Lookup(netip.Addr{}); member || !loaded {
		t.Error("the zero address is a member")
	}
	// One load; IP literals are not looked up.
	if h, l := hosts.calls.Load(), dns.lookups.Load(); h != 1 || l != 3 {
		t.Fatalf("loads %d, lookups %d; want 1 and 3", h, l)
	}

	// The set follows the fleet: a removed node's address leaves.
	hosts.set(nil, "203.0.113.8")
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if m, _ := n.Lookup(addr("203.0.113.7")); m {
		t.Fatal("a removed node's address stayed")
	}
	if m, _ := n.Lookup(addr("203.0.113.8")); !m {
		t.Fatal("a new node's address is missing")
	}

	// A host whose lookup fails keeps the addresses it had.
	hosts.set(nil, "sg-1.example.net", "us-1.example.net")
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	dns.set("sg-1.example.net")
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if m, _ := n.Lookup(addr("198.51.100.1")); !m {
		t.Fatal("a failed lookup dropped the host's addresses")
	}

	// A failed load keeps the previous set.
	hosts.set(errors.New("database down"))
	if err := n.Refresh(ctx); err == nil {
		t.Fatal("a failed load reported success")
	}
	if m, loaded := n.Lookup(addr("198.51.100.2")); !m || !loaded {
		t.Fatal("a failed load dropped the set")
	}
}

func TestNodeAddressesFirstLoadFails(t *testing.T) {
	hosts := &fakeHosts{}
	hosts.set(errors.New("database down"))
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: (&fakeDNS{}).resolve})
	if err := n.Refresh(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if member, loaded := n.Lookup(addr("203.0.113.7")); member || loaded {
		t.Fatal("loaded without a set")
	}
}

// A slow resolver delays only the load, bounded by the lookup timeout;
// Lookup answers meanwhile from the previous set without waiting.
func TestNodeAddressesSlowDNS(t *testing.T) {
	ctx := context.Background()
	hosts := &fakeHosts{}
	hosts.set(nil, "203.0.113.7")
	entered := make(chan struct{}, 1)
	slow := func(ctx context.Context, _ string) ([]netip.Addr, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: slow})
	n.lookupTimeout = 200 * time.Millisecond
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	hosts.set(nil, "203.0.113.7", "slow.example.net")
	done := make(chan error)
	start := time.Now()
	go func() { done <- n.Refresh(ctx) }()
	<-entered
	// Meanwhile a request answers at once from the previous set.
	if m, loaded := n.Lookup(addr("203.0.113.7")); !m || !loaded {
		t.Fatal("previous set not used during a load")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("load took %v", d)
	}
}

// Run loads at once, again every TTL, and retries a failed load sooner; it
// stops when its context is cancelled.
func TestNodeAddressesRun(t *testing.T) {
	hosts := &fakeHosts{}
	hosts.set(errors.New("database down"))
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: (&fakeDNS{}).resolve,
		TTL: time.Hour, Retry: 10 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); n.Run(ctx, slog.New(slog.DiscardHandler)) }()

	// It keeps retrying until the database answers.
	waitFor(t, func() bool { return hosts.calls.Load() >= 3 })
	if _, loaded := n.Lookup(addr("203.0.113.7")); loaded {
		t.Fatal("loaded while every load failed")
	}
	hosts.set(nil, "203.0.113.7")
	waitFor(t, func() bool { m, _ := n.Lookup(addr("203.0.113.7")); return m })
	// Loaded: the next load is a TTL away.
	calls := hosts.calls.Load()
	time.Sleep(50 * time.Millisecond) // several retry intervals
	if hosts.calls.Load() != calls {
		t.Fatal("reloaded before the TTL")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNodeAddressesConcurrent(t *testing.T) {
	ctx := context.Background()
	dns := &fakeDNS{}
	dns.set("a.example.net", "198.51.100.1")
	hosts := &fakeHosts{}
	hosts.set(nil, "a.example.net", "203.0.113.7")
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: dns.resolve})
	if err := n.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			if i%10 == 0 {
				if err := n.Refresh(ctx); err != nil {
					t.Error(err)
				}
			}
			if m, _ := n.Lookup(addr("198.51.100.1")); !m {
				t.Error("wrong answer under concurrency")
			}
			if m, _ := n.Lookup(addr("192.0.2.1")); m {
				t.Error("wrong answer under concurrency")
			}
		})
	}
	wg.Wait()
}

func TestLastLocation(t *testing.T) {
	bd, _ := geo.CountryCentroid("BD")
	cc := func(s string) *string { return &s }
	f := func(v float64) *float64 { return &v }
	for name, tc := range map[string]struct {
		country  *string
		lat, lon *float64
		fresh    bool
		want     geo.Client
	}{
		"point":             {cc("BD"), f(23.8), f(90.4), true, geo.Client{Country: "BD", Point: geo.Point{Lat: 23.8, Lon: 90.4}, Known: true, Precise: true}},
		"point, no country": {nil, f(1.4), f(103.8), true, geo.Client{Point: geo.Point{Lat: 1.4, Lon: 103.8}, Known: true, Precise: true}},
		"country only":      {cc("BD"), nil, nil, true, geo.Client{Country: "BD", Point: bd, Known: true}},
		"stale point":       {cc("BD"), f(23.8), f(90.4), false, geo.Client{}},
		"stale country":     {cc("BD"), nil, nil, false, geo.Client{}},
		"nothing":           {nil, nil, nil, true, geo.Client{}},
		"unknown country":   {cc("ZZ"), nil, nil, true, geo.Client{}},
	} {
		if got := lastLocation(tc.country, tc.lat, tc.lon, tc.fresh); got != tc.want {
			t.Errorf("%s: wrong location (known %v, want %v)", name, got.Known, tc.want.Known)
		}
	}
}

func TestNormalizeRegion(t *testing.T) {
	for in, want := range map[string]string{
		"":          "",
		"   ":       "",
		"auto":      "",
		"AUTO":      "",
		" Auto ":    "",
		"sg":        "sg",
		" US-East ": "us-east",
		"bd-dhaka1": "bd-dhaka1",
	} {
		got, err := NormalizeRegion(in)
		if err != nil || got != want {
			t.Errorf("NormalizeRegion(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"automatic", "auto-sg", "a", "s g", "sg-", "sg_east", "xx-" + "abcdefghijklmnopq", "নিকট"} {
		if _, err := NormalizeRegion(in); !errors.Is(err, ErrInvalidRegion) {
			t.Errorf("NormalizeRegion(%q): %v, want ErrInvalidRegion", in, err)
		}
	}
}
