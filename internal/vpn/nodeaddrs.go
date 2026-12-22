package vpn

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// A device that is connected and calls the API goes through its node, so
// Cloudflare geolocates the node's egress address, not the customer
// (ADR-0040 §2). The API's origin middleware (internal/origin) therefore
// drops the location when the client address is one of the fleet's public
// addresses, and records the request as through a node (ADR-0049 §1).
// NodeAddresses keeps that set in memory; a background loop owned by the
// API process reloads it, so a request never waits on DNS.

// Defaults of NodeAddresses.
const (
	// NodeAddressTTL is how long a loaded set of node addresses is used
	// before Run loads it again.
	NodeAddressTTL = 5 * time.Minute
	// nodeAddressRetry is how soon Run tries a load that failed again; the
	// previous set stays in use meanwhile.
	nodeAddressRetry = 30 * time.Second
	// nodeAddressTimeout bounds a whole load (database and DNS).
	nodeAddressTimeout = 10 * time.Second
	// nodeLookupTimeout bounds one host name lookup.
	nodeLookupTimeout = 2 * time.Second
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
	// TTL is how often Run reloads the set (NodeAddressTTL when 0).
	TTL time.Duration
	// Retry is how soon Run retries a failed load (nodeAddressRetry when
	// 0).
	Retry time.Duration
}

// NodeAddresses is a cached set of the fleet's public addresses (the
// resolved vpn_nodes.public_host values). It is safe for concurrent use.
//
// Lookup never blocks: it answers from the set last loaded. Refresh loads
// the set (bounded by nodeAddressTimeout) and Run calls it every TTL. A host
// whose lookup fails keeps the addresses it had, so a DNS blip does not
// drop a node from the set; a load that fails keeps the previous set.
type NodeAddresses struct {
	hosts   func(ctx context.Context) ([]string, error)
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	ttl     time.Duration
	retry   time.Duration
	// The timeouts are the package's constants; tests shorten them.
	loadTimeout, lookupTimeout time.Duration

	// set is the loaded address set; nil until the first load succeeds.
	set atomic.Pointer[map[netip.Addr]struct{}]

	// loadMu serialises loads.
	loadMu sync.Mutex
	byHost map[string][]netip.Addr // guarded by loadMu; the last good lookup per host name
}

// NewNodeAddresses returns an empty set: Lookup reports it as not loaded
// until Refresh (or Run) has loaded it once.
func NewNodeAddresses(o NodeAddressOptions) *NodeAddresses {
	n := &NodeAddresses{hosts: o.Hosts, resolve: o.Resolve, ttl: o.TTL, retry: o.Retry,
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
	if n.retry <= 0 {
		n.retry = nodeAddressRetry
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

// Lookup reports whether ip is one of the nodes' public addresses, from
// the set last loaded, and whether a set has been loaded at all. It never
// blocks. An invalid ip is never a member. It implements origin.NodeSet.
func (n *NodeAddresses) Lookup(ip netip.Addr) (member, loaded bool) {
	set := n.set.Load()
	if set == nil {
		return false, false
	}
	if !ip.IsValid() {
		return false, true
	}
	_, member = (*set)[ip.Unmap().WithZone("")]
	return member, true
}

// Refresh loads the set now: it reads the hosts and resolves them, and
// publishes the new set. On error the previous set stays in use. It runs
// with its own deadline (nodeAddressTimeout).
func (n *NodeAddresses) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, n.loadTimeout)
	defer cancel()
	n.loadMu.Lock()
	defer n.loadMu.Unlock()
	addrs, byHost, err := n.fetch(ctx, n.byHost)
	if err != nil {
		return fmt.Errorf("vpn: load node addresses: %w", err)
	}
	n.byHost = byHost
	n.set.Store(&addrs)
	return nil
}

// Run loads the set at once and then every TTL (after a failure, every
// retry interval) until ctx is cancelled. The API process runs it in one
// goroutine for its lifetime. A failure is logged once until a load
// succeeds again; the addresses are not logged.
func (n *NodeAddresses) Run(ctx context.Context, log *slog.Logger) {
	failing := false
	for {
		wait := n.ttl
		if err := n.Refresh(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			wait = n.retry
			if !failing {
				log.WarnContext(ctx, "could not load the node addresses; locations of requests are not recorded until they load",
					slog.String("error", err.Error()))
			}
			failing = true
		} else if failing {
			log.InfoContext(ctx, "node addresses loaded again")
			failing = false
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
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
