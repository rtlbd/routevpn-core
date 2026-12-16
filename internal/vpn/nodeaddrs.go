package vpn

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// A device that is connected and calls the API goes through its node, so
// Cloudflare geolocates the node's egress address, not the customer
// (ADR-0040 §2). The API therefore treats the location as unknown when the
// client address is one of the fleet's public addresses. NodeAddresses
// keeps that set in memory.

// Defaults of NodeAddresses.
const (
	// NodeAddressTTL is how long a loaded set of node addresses is used
	// before it is loaded again.
	NodeAddressTTL = 5 * time.Minute
	// nodeAddressRetry is how soon a load that failed is tried again; the
	// previous set stays in use meanwhile.
	nodeAddressRetry = 30 * time.Second
	// nodeAddressTimeout bounds a whole load (database and DNS), and so
	// the longest a connect waits for it.
	nodeAddressTimeout = 2 * time.Second
	// nodeLookupTimeout bounds one host name lookup.
	nodeLookupTimeout = time.Second
	// nodeLookupConcurrency bounds the lookups running at once.
	nodeLookupConcurrency = 8
)

// NodeAddressOptions configure NewNodeAddresses.
type NodeAddressOptions struct {
	// Hosts returns the nodes' public_host values (host names or IP
	// literals). Required.
	Hosts func(ctx context.Context) ([]string, error)
	// Resolve looks up a host name (net.Resolver.LookupNetIP with "ip"
	// when nil). IP literals are never looked up.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// TTL is how long a loaded set is used (NodeAddressTTL when 0).
	TTL time.Duration
	// Now is the clock (time.Now when nil; tests).
	Now func() time.Time
}

// NodeAddresses is a cached set of the fleet's public addresses (the
// resolved vpn_nodes.public_host values). It is safe for concurrent use.
//
// A connect never waits for DNS longer than nodeAddressTimeout, and only
// the one connect that finds the set expired does: the others keep using
// the previous set while it loads, and wait only when there is no set yet.
// A host whose lookup fails keeps the addresses it had, so a DNS blip does
// not drop a node from the set.
type NodeAddresses struct {
	hosts   func(ctx context.Context) ([]string, error)
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	ttl     time.Duration
	now     func() time.Time
	// The timeouts are the package's constants; tests shorten them.
	loadTimeout, lookupTimeout time.Duration

	mu      sync.Mutex
	addrs   map[netip.Addr]struct{} // guarded by mu; nil until the first load
	byHost  map[string][]netip.Addr // guarded by mu; the last good lookup per host name
	next    time.Time               // guarded by mu; when to load again
	loading chan struct{}           // guarded by mu; closed when the running load ends, nil when none runs
}

// NewNodeAddresses returns an empty set that loads on first use.
func NewNodeAddresses(o NodeAddressOptions) *NodeAddresses {
	n := &NodeAddresses{hosts: o.Hosts, resolve: o.Resolve, ttl: o.TTL, now: o.Now,
		loadTimeout: nodeAddressTimeout, lookupTimeout: nodeLookupTimeout}
	if n.resolve == nil {
		r := &net.Resolver{}
		n.resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return r.LookupNetIP(ctx, "ip", host)
		}
	}
	if n.ttl <= 0 {
		n.ttl = NodeAddressTTL
	}
	if n.now == nil {
		n.now = time.Now
	}
	return n
}

// NodeHosts returns a NodeAddressOptions.Hosts that reads the public hosts
// of the nodes that are not decommissioned.
func NodeHosts(db database.DBTX) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		rows, err := db.Query(ctx, `SELECT DISTINCT public_host FROM vpn_nodes WHERE decommissioned_at IS NULL`)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[string])
	}
}

// Contains reports whether ip is one of the nodes' public addresses. It
// loads the set when it has expired (see NodeAddresses). An invalid ip is
// never contained.
func (n *NodeAddresses) Contains(ctx context.Context, ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap().WithZone("")
	n.mu.Lock()
	if n.loading == nil && !n.now().Before(n.next) {
		done := make(chan struct{})
		n.loading = done
		n.mu.Unlock()
		n.load(ctx, done)
		n.mu.Lock()
	} else if n.addrs == nil && n.loading != nil {
		// No set yet: wait for the first load rather than guess.
		wait := n.loading
		n.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
		n.mu.Lock()
	}
	_, ok := n.addrs[ip]
	n.mu.Unlock()
	return ok
}

// load reads the hosts and resolves them, publishes the new set and closes
// done. It runs with its own deadline, detached from ctx's cancellation: a
// client that goes away must not leave a half-loaded set.
func (n *NodeAddresses) load(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), n.loadTimeout)
	defer cancel()

	n.mu.Lock()
	previous := n.byHost
	n.mu.Unlock()

	addrs, byHost, err := n.fetch(ctx, previous)

	n.mu.Lock()
	defer n.mu.Unlock()
	defer close(done)
	n.loading = nil
	if err != nil {
		// Keep the previous set (or start with an empty one, so that
		// waiting connects go on) and try again soon.
		if n.addrs == nil {
			n.addrs = map[netip.Addr]struct{}{}
		}
		n.next = n.now().Add(nodeAddressRetry)
		return
	}
	n.addrs, n.byHost = addrs, byHost
	n.next = n.now().Add(n.ttl)
}

// fetch builds the address set: IP literals as they are, host names
// through the resolver, concurrently. A name whose lookup fails keeps its
// addresses from previous.
func (n *NodeAddresses) fetch(ctx context.Context, previous map[string][]netip.Addr) (map[netip.Addr]struct{}, map[string][]netip.Addr, error) {
	hosts, err := n.hosts(ctx)
	if err != nil {
		return nil, nil, err
	}
	addrs := map[netip.Addr]struct{}{}
	var names []string
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if a, err := netip.ParseAddr(h); err == nil {
			addrs[a.Unmap().WithZone("")] = struct{}{}
		} else if h != "" {
			names = append(names, h)
		}
	}

	found := make([][]netip.Addr, len(names))
	sem := make(chan struct{}, nodeLookupConcurrency)
	var wg sync.WaitGroup
	for i, h := range names {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			lctx, cancel := context.WithTimeout(ctx, n.lookupTimeout)
			defer cancel()
			if a, err := n.resolve(lctx, h); err == nil && len(a) > 0 {
				found[i] = a
			} else {
				found[i] = previous[h]
			}
		})
	}
	wg.Wait()

	byHost := map[string][]netip.Addr{}
	for i, h := range names {
		if len(found[i]) == 0 {
			continue
		}
		byHost[h] = found[i]
		for _, a := range found[i] {
			addrs[a.Unmap().WithZone("")] = struct{}{}
		}
	}
	return addrs, byHost, nil
}

// clientLocation is the request's client location for placement
// (ADR-0040 §2): the location the handler put in ctx (geo.WithClient), or
// unknown when the client address is one of the nodes' (a device calling
// through its own tunnel). The location is used for this decision only;
// it is never logged or stored.
func (s *Service) clientLocation(ctx context.Context) geo.Client {
	c := geo.ClientFrom(ctx)
	if !c.Known {
		return geo.Client{}
	}
	if ip, ok := reqctx.ClientIP(ctx); ok && s.nodeAddrs != nil && s.nodeAddrs.Contains(ctx, ip) {
		return geo.Client{}
	}
	return c
}
