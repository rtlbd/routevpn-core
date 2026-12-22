// Package origin resolves where an API request comes from (ADR-0049
// decision 1): the client address, whether it is one of our nodes'
// addresses (a device calling through its own tunnel), and the country,
// city and point Cloudflare reported. A middleware resolves it once per
// request, before any transaction, and keeps it in the request context;
// the audit log, sessions and devices record it from there and the Auto
// placement of a connect uses it.
//
// Location is only ever dropped, never invented: a request through a node,
// a request that arrives before the node addresses were first loaded, a
// Tor exit, XX and malformed values carry no location (ADR-0049 §2).
//
// Privacy: an Origin is personal data. Never write it, or its location, to
// logs, traces or metric labels; it redacts itself when formatted or
// logged as a guard against accidents.
package origin

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// Origin is where one request comes from. The zero value is an unknown
// origin: no address and no location.
type Origin struct {
	// IP is the client address (middleware.ClientIP); invalid when
	// unknown.
	IP netip.Addr
	// ViaNode is true only when IP is confirmed as one of our nodes'
	// addresses. Country, City and Point are then empty. Before the node
	// addresses have loaded nothing is confirmed: ViaNode is false and the
	// location is dropped all the same (unknown, not guessed).
	ViaNode bool
	// Country is an ISO 3166-1 alpha-2 code, or "".
	Country string
	// City is the reported city, or "".
	City string
	// Point is the client's position, meaningful only when Known: the
	// reported latitude and longitude when Precise, else the country's
	// centroid.
	Point   geo.Point
	Known   bool
	Precise bool
}

// NodeSet reports whether an address is one of our nodes' addresses
// (implemented by *vpn.NodeAddresses). Lookup must not block; loaded is
// false until the set has been loaded once.
type NodeSet interface {
	Lookup(ip netip.Addr) (member, loaded bool)
}

// Resolve builds the origin of a request from ip and Cloudflare's headers
// h. Through a confirmed node address the location is dropped and ViaNode
// set. nodes may be nil, which counts as not loaded: until the set has
// loaded, the request keeps its address but its location is dropped and
// ViaNode stays false, since nothing says it came through a node.
func Resolve(ip netip.Addr, h http.Header, nodes NodeSet) Origin {
	o := Origin{IP: ip}
	member, loaded := false, false
	if nodes != nil {
		member, loaded = nodes.Lookup(ip)
	}
	if member {
		o.ViaNode = true
		return o
	}
	if !loaded {
		return o
	}
	c := geo.FromHeaders(h)
	o.Country, o.City, o.Point, o.Known, o.Precise = c.Country, c.City, c.Point, c.Known, c.Precise
	return o
}

// Middleware resolves the request's origin and stores it in the context.
// It must run after middleware.ClientIP.
func Middleware(nodes NodeSet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, _ := reqctx.ClientIP(r.Context())
			next.ServeHTTP(w, r.WithContext(With(r.Context(), Resolve(ip, r.Header, nodes))))
		})
	}
}

// HasLocation reports whether o carries a location worth recording: not
// through a node, and a country, a city or a reported point.
func (o Origin) HasLocation() bool {
	return !o.ViaNode && (o.Country != "" || o.City != "" || (o.Known && o.Precise))
}

// Placement is the location the scheduler may use for o (ADR-0040): unknown
// through a node.
func (o Origin) Placement() geo.Client {
	if o.ViaNode || !o.Known {
		return geo.Client{}
	}
	return geo.Client{Country: o.Country, City: o.City, Point: o.Point, Known: true, Precise: o.Precise}
}

// CountryArg is the country as a nullable SQL argument (nil when unknown
// or through a node).
func (o Origin) CountryArg() *string { return nullable(o.Country, o.ViaNode) }

// CityArg is the city as a nullable SQL argument.
func (o Origin) CityArg() *string { return nullable(o.City, o.ViaNode) }

// IPArg is the address as a nullable SQL argument for an inet column.
func (o Origin) IPArg() *string {
	if !o.IP.IsValid() {
		return nil
	}
	s := o.IP.Unmap().WithZone("").String()
	return &s
}

// RoundedPoint returns the reported point rounded to 0.1 degree, the form
// a device keeps (ADR-0049 §3); ok is false unless the point came from the
// latitude and longitude headers (a centroid is never stored).
func (o Origin) RoundedPoint() (lat, lon float64, ok bool) {
	if o.ViaNode || !o.Known || !o.Precise {
		return 0, 0, false
	}
	p := geo.RoundPoint(o.Point)
	return p.Lat, p.Lon, true
}

func nullable(s string, drop bool) *string {
	if s == "" || drop {
		return nil
	}
	return &s
}

// LogValue keeps an Origin out of logs even if it is passed to slog by
// mistake.
func (o Origin) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// String keeps an Origin out of formatted output (%v, %s) by mistake.
func (o Origin) String() string { return "origin.Origin{redacted}" }

// GoString keeps an Origin out of %#v output by mistake.
func (o Origin) GoString() string { return o.String() }

type key struct{}

// With returns a copy of ctx that carries o.
func With(ctx context.Context, o Origin) context.Context {
	return context.WithValue(ctx, key{}, o)
}

// From returns the origin stored by With, or the zero Origin.
func From(ctx context.Context) Origin {
	o, _ := ctx.Value(key{}).(Origin)
	return o
}
