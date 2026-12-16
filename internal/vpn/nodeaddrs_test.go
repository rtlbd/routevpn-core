package vpn

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
)

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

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

func TestNodeAddressesContains(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	dns := &fakeDNS{}
	hosts := &fakeHosts{}
	dns.set("sg-1.example.net", "198.51.100.1", "2001:db8::1")
	dns.set("us-1.example.net", "198.51.100.2")
	hosts.set(nil, "203.0.113.7", "SG-1.Example.NET", "us-1.example.net", "2001:db8::77", "gone.example.net")
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: dns.resolve, Now: clock.now})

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
		if got := n.Contains(ctx, addr(ip)); got != want {
			t.Errorf("Contains(%s) = %v, want %v", ip, got, want)
		}
	}
	if n.Contains(ctx, netip.Addr{}) {
		t.Error("the zero address is contained")
	}
	// One load for all of those; IP literals are not looked up.
	if h, l := hosts.calls.Load(), dns.lookups.Load(); h != 1 || l != 3 {
		t.Fatalf("loads %d, lookups %d; want 1 and 3", h, l)
	}

	// Within the TTL nothing is loaded again, even if the fleet changed.
	hosts.set(nil, "203.0.113.8")
	clock.add(NodeAddressTTL - time.Second)
	if !n.Contains(ctx, addr("203.0.113.7")) || n.Contains(ctx, addr("203.0.113.8")) || hosts.calls.Load() != 1 {
		t.Fatal("reloaded within the TTL")
	}

	// After it, the set follows the fleet: a removed node's address leaves.
	clock.add(2 * time.Second)
	if n.Contains(ctx, addr("203.0.113.7")) || !n.Contains(ctx, addr("203.0.113.8")) || hosts.calls.Load() != 2 {
		t.Fatal("not reloaded after the TTL")
	}

	// A host whose lookup fails keeps the addresses it had.
	hosts.set(nil, "sg-1.example.net", "us-1.example.net")
	clock.add(NodeAddressTTL)
	_ = n.Contains(ctx, addr("192.0.2.1"))
	dns.set("sg-1.example.net")
	clock.add(NodeAddressTTL)
	if !n.Contains(ctx, addr("198.51.100.1")) || !n.Contains(ctx, addr("198.51.100.2")) {
		t.Fatal("a failed lookup dropped the host's addresses")
	}

	// A failed load keeps the previous set and is tried again soon, not
	// after a whole TTL.
	calls := hosts.calls.Load()
	hosts.set(errors.New("database down"))
	clock.add(NodeAddressTTL)
	if !n.Contains(ctx, addr("198.51.100.2")) || hosts.calls.Load() != calls+1 {
		t.Fatal("a failed load dropped the set")
	}
	hosts.set(nil, "203.0.113.9")
	clock.add(nodeAddressRetry - time.Second)
	if n.Contains(ctx, addr("203.0.113.9")) {
		t.Fatal("retried before nodeAddressRetry")
	}
	clock.add(2 * time.Second)
	if !n.Contains(ctx, addr("203.0.113.9")) {
		t.Fatal("not retried after nodeAddressRetry")
	}
}

func TestNodeAddressesFirstLoadFails(t *testing.T) {
	hosts := &fakeHosts{}
	hosts.set(errors.New("database down"))
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: (&fakeDNS{}).resolve})
	if n.Contains(context.Background(), addr("203.0.113.7")) {
		t.Fatal("contained without a set")
	}
}

// A slow resolver delays only the load, bounded by the lookup timeout, and
// connects that arrive meanwhile use the previous set without waiting.
func TestNodeAddressesSlowDNS(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	hosts := &fakeHosts{}
	hosts.set(nil, "203.0.113.7")
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	slow := func(ctx context.Context, _ string) ([]netip.Addr, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return []netip.Addr{addr("198.51.100.5")}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: slow, Now: clock.now})
	n.lookupTimeout = 50 * time.Millisecond

	// No host names yet: the first load needs no DNS.
	if !n.Contains(ctx, addr("203.0.113.7")) {
		t.Fatal("literal not contained")
	}

	// The next load hangs in DNS until the lookup times out.
	hosts.set(nil, "203.0.113.7", "slow.example.net")
	clock.add(NodeAddressTTL)
	start := time.Now()
	done := make(chan bool)
	go func() { done <- n.Contains(ctx, addr("198.51.100.5")) }()
	<-entered
	// Meanwhile another connect answers at once from the previous set.
	if !n.Contains(ctx, addr("203.0.113.7")) {
		t.Fatal("previous set not used during a load")
	}
	if <-done {
		t.Fatal("a timed-out lookup produced an address")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("load took %v", d)
	}

	// The first load waits (bounded) instead of guessing: a client that
	// gives up stops waiting.
	m := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: slow, Now: clock.now})
	m.lookupTimeout = time.Hour
	m.loadTimeout = time.Hour
	go func() { done <- m.Contains(ctx, addr("198.51.100.5")) }()
	<-entered
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if m.Contains(cctx, addr("203.0.113.7")) {
		t.Fatal("contained before the first load finished")
	}
	close(release)
	if !<-done {
		t.Fatal("the first load did not finish")
	}
	if !m.Contains(ctx, addr("203.0.113.7")) {
		t.Fatal("the first load's set is not used")
	}
}

func TestNodeAddressesConcurrent(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	dns := &fakeDNS{}
	dns.set("a.example.net", "198.51.100.1")
	hosts := &fakeHosts{}
	hosts.set(nil, "a.example.net", "203.0.113.7")
	n := NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: dns.resolve, Now: clock.now})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			if i%10 == 0 {
				clock.add(NodeAddressTTL)
			}
			if !n.Contains(ctx, addr("198.51.100.1")) || n.Contains(ctx, addr("192.0.2.1")) {
				t.Error("wrong answer under concurrency")
			}
		})
	}
	wg.Wait()
}

func TestClientLocation(t *testing.T) {
	dhaka := geo.Client{Country: "BD", Point: geo.Point{Lat: 23.81, Lon: 90.41}, Known: true, Precise: true}
	hosts := &fakeHosts{}
	hosts.set(nil, "203.0.113.7")
	s := &Service{sched: scheduler.New(), nodeAddrs: NewNodeAddresses(NodeAddressOptions{Hosts: hosts.list, Resolve: (&fakeDNS{}).resolve})}
	base := context.Background()

	for name, tc := range map[string]struct {
		ctx  context.Context
		want geo.Client
	}{
		"no location":         {base, geo.Client{}},
		"location, no ip":     {geo.WithClient(base, dhaka), dhaka},
		"location, client ip": {reqctx.WithClientIP(geo.WithClient(base, dhaka), addr("192.0.2.1")), dhaka},
		// A device calling through its own tunnel: Cloudflare saw the node.
		"location, node ip":        {reqctx.WithClientIP(geo.WithClient(base, dhaka), addr("203.0.113.7")), geo.Client{}},
		"location, mapped node ip": {reqctx.WithClientIP(geo.WithClient(base, dhaka), addr("::ffff:203.0.113.7")), geo.Client{}},
		"unknown, node ip":         {reqctx.WithClientIP(geo.WithClient(base, geo.Client{Country: "XX"}), addr("203.0.113.7")), geo.Client{}},
	} {
		if got := s.clientLocation(tc.ctx); got.Known != tc.want.Known || got.Point != tc.want.Point || got.Country != tc.want.Country {
			t.Errorf("%s: wrong location (known %v, want %v)", name, got.Known, tc.want.Known)
		}
	}
	// An unknown location never needs the node addresses.
	if hosts.calls.Load() != 1 {
		t.Fatalf("node addresses loaded %d times", hosts.calls.Load())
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
