package origin

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/geo"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// nodes is a fixed NodeSet.
type nodes struct {
	addrs  map[netip.Addr]bool
	loaded bool
}

func (n nodes) Lookup(ip netip.Addr) (bool, bool) { return n.addrs[ip], n.loaded }

var (
	home    = netip.MustParseAddr("192.0.2.33")
	node    = netip.MustParseAddr("198.51.100.20")
	fleet   = nodes{addrs: map[netip.Addr]bool{node: true}, loaded: true}
	located = http.Header{
		"Cf-Ipcountry":   {"BD"},
		"Cf-Ipcity":      {"Dhaka"},
		"Cf-Iplatitude":  {"23.8103"},
		"Cf-Iplongitude": {"90.4125"},
	}
)

func TestResolve(t *testing.T) {
	bd, _ := geo.CountryCentroid("BD")
	tests := []struct {
		name     string
		ip       netip.Addr
		h        http.Header
		nodes    NodeSet
		want     Origin
		location bool
	}{
		{"from home, full location", home, located, fleet,
			Origin{IP: home, Country: "BD", City: "Dhaka", Point: geo.Point{Lat: 23.8103, Lon: 90.4125}, Known: true, Precise: true}, true},
		{"country only", home, http.Header{"Cf-Ipcountry": {"BD"}}, fleet,
			Origin{IP: home, Country: "BD", Point: bd, Known: true}, true},
		{"city only", home, http.Header{"Cf-Ipcity": {"Dhaka"}}, fleet, Origin{IP: home, City: "Dhaka"}, true},
		{"no headers", home, http.Header{}, fleet, Origin{IP: home}, false},
		{"Tor", home, http.Header{"Cf-Ipcountry": {"T1"}, "Cf-Ipcity": {"Berlin"}}, fleet, Origin{IP: home}, false},
		// Through the device's own tunnel: Cloudflare saw the node.
		{"through a node", node, located, fleet, Origin{IP: node, ViaNode: true}, false},
		// Before the first load nothing is known: keep the address, drop
		// the location, never guess, and do not claim a node either.
		{"not loaded", home, located, nodes{}, Origin{IP: home}, false},
		{"not loaded, node address", node, located, nodes{}, Origin{IP: node}, false},
		{"no node set", home, located, nil, Origin{IP: home}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(tt.ip, tt.h, tt.nodes)
			if got != tt.want {
				t.Fatalf("Resolve = %#v", fieldsOf(got))
			}
			if got.HasLocation() != tt.location {
				t.Fatalf("HasLocation = %v, want %v", got.HasLocation(), tt.location)
			}
		})
	}
}

// fieldsOf shows an Origin's fields in a failure message (the type itself
// redacts).
func fieldsOf(o Origin) string {
	return fmt.Sprintf("ip=%s via=%v country=%q city=%q point=%v known=%v precise=%v",
		o.IP, o.ViaNode, o.Country, o.City, o.Point, o.Known, o.Precise)
}

func TestArgs(t *testing.T) {
	o := Resolve(home, located, fleet)
	if c, ci, ip := o.CountryArg(), o.CityArg(), o.IPArg(); c == nil || *c != "BD" || ci == nil || *ci != "Dhaka" || ip == nil || *ip != "192.0.2.33" {
		t.Fatal("args of a located origin")
	}
	if lat, lon, ok := o.RoundedPoint(); !ok || lat != 23.8 || lon != 90.4 {
		t.Fatalf("rounded point %v %v %v", lat, lon, ok)
	}
	if p := o.Placement(); !p.Known || !p.Precise || p.Country != "BD" || p.Point != o.Point {
		t.Fatal("placement of a located origin")
	}
	// A centroid is never stored as a point.
	if _, _, ok := Resolve(home, http.Header{"Cf-Ipcountry": {"BD"}}, fleet).RoundedPoint(); ok {
		t.Fatal("a centroid gave a point")
	}
	via := Origin{IP: netip.MustParseAddr("::ffff:198.51.100.20"), ViaNode: true, Country: "BD", City: "Dhaka", Known: true, Precise: true}
	if via.CountryArg() != nil || via.CityArg() != nil || via.Placement().Known || via.HasLocation() {
		t.Fatal("a via-node origin kept its location")
	}
	if _, _, ok := via.RoundedPoint(); ok {
		t.Fatal("a via-node origin gave a point")
	}
	if ip := via.IPArg(); ip == nil || *ip != "198.51.100.20" {
		t.Fatalf("mapped address: %v", ip)
	}
	if (Origin{}).IPArg() != nil {
		t.Fatal("unknown address gave an argument")
	}
}

func TestMiddleware(t *testing.T) {
	var got Origin
	h := Middleware(fleet)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = From(r.Context()) }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = located.Clone()
	r = r.WithContext(reqctx.WithClientIP(r.Context(), home))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got.IP != home || got.Country != "BD" || got.City != "Dhaka" || got.ViaNode {
		t.Fatalf("middleware: %s", fieldsOf(got))
	}
	r = r.WithContext(reqctx.WithClientIP(r.Context(), node))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if !got.ViaNode || got.Country != "" || got.City != "" {
		t.Fatalf("middleware via node: %s", fieldsOf(got))
	}
	// Without a node set (not loaded): the address only.
	h = Middleware(nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = From(r.Context()) }))
	r = r.WithContext(reqctx.WithClientIP(r.Context(), home))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got != (Origin{IP: home}) {
		t.Fatalf("middleware without a node set: %s", fieldsOf(got))
	}
	if From(context.Background()) != (Origin{}) {
		t.Fatal("empty context did not give the zero Origin")
	}
}

// TestOriginIsRedacted: an Origin formatted or logged by mistake shows no
// location.
func TestOriginIsRedacted(t *testing.T) {
	o := Resolve(home, located, fleet)
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", slog.Any("origin", o))
	for _, out := range []string{buf.String(), fmt.Sprintf("%v", o), fmt.Sprintf("%+v", o), fmt.Sprintf("%#v", o), fmt.Sprint(o)} {
		for _, leak := range []string{"BD", "Dhaka", "23.8", "90.4"} {
			if strings.Contains(out, leak) {
				t.Errorf("output %q contains %q", out, leak)
			}
		}
	}
}
