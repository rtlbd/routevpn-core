package geo

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

var (
	dhaka     = Point{Lat: 23.8103, Lon: 90.4125}
	singapore = Point{Lat: 1.3521, Lon: 103.8198}
	london    = Point{Lat: 51.5074, Lon: -0.1278}
	newYork   = Point{Lat: 40.7128, Lon: -74.0060}
)

func headers(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

func TestFromHeaders(t *testing.T) {
	bd, _ := CountryCentroid("BD")
	tests := []struct {
		name string
		h    http.Header
		want Client
	}{
		{"no headers", http.Header{}, Client{}},
		{"country only", headers("CF-IPCountry", "BD"), Client{Country: "BD", Point: bd, Known: true}},
		{"country lower case and spaces", headers("CF-IPCountry", "  bd "), Client{Country: "BD", Point: bd, Known: true}},
		{"lower-case header name", headers("cf-ipcountry", "BD"), Client{Country: "BD", Point: bd, Known: true}},
		{"country and coordinates", headers("CF-IPCountry", "BD", "cf-iplatitude", "23.81030", "cf-iplongitude", "90.41250"),
			Client{Country: "BD", Point: Point{Lat: 23.8103, Lon: 90.4125}, Known: true, Precise: true}},
		{"coordinate header names in any case", headers("CF-IPCountry", "BD", "CF-IPLATITUDE", "23.8", "Cf-Iplongitude", " 90.4 "),
			Client{Country: "BD", Point: Point{Lat: 23.8, Lon: 90.4}, Known: true, Precise: true}},
		{"coordinates without country", headers("cf-iplatitude", "1.35", "cf-iplongitude", "103.82"),
			Client{Point: Point{Lat: 1.35, Lon: 103.82}, Known: true, Precise: true}},
		{"coordinates with XX", headers("CF-IPCountry", "XX", "cf-iplatitude", "1.35", "cf-iplongitude", "103.82"),
			Client{Point: Point{Lat: 1.35, Lon: 103.82}, Known: true, Precise: true}},
		{"coordinate bounds are inclusive", headers("CF-IPCountry", "AQ", "cf-iplatitude", "-90", "cf-iplongitude", "180"),
			Client{Country: "AQ", Point: Point{Lat: -90, Lon: 180}, Known: true, Precise: true}},
		{"XX is unknown", headers("CF-IPCountry", "XX"), Client{}},
		{"T1 (Tor) is unknown", headers("CF-IPCountry", "T1"), Client{}},
		{"t1 lower case is unknown", headers("CF-IPCountry", "t1"), Client{}},
		{"T1 with coordinates is unknown", headers("CF-IPCountry", "T1", "cf-iplatitude", "52.5", "cf-iplongitude", "13.4"), Client{}},
		{"empty country", headers("CF-IPCountry", " "), Client{}},
		{"three letters", headers("CF-IPCountry", "BGD"), Client{}},
		{"one letter", headers("CF-IPCountry", "B"), Client{}},
		{"digits", headers("CF-IPCountry", "12"), Client{}},
		{"unassigned code", headers("CF-IPCountry", "ZZ"), Client{}},
		{"non-ASCII", headers("CF-IPCountry", "BÐ"), Client{}},
		{"only latitude falls back to country", headers("CF-IPCountry", "BD", "cf-iplatitude", "23.8"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"only longitude falls back to country", headers("CF-IPCountry", "BD", "cf-iplongitude", "90.4"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"latitude out of range falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "90.1", "cf-iplongitude", "90.4"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"longitude out of range falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "23.8", "cf-iplongitude", "-180.5"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"NaN falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "NaN", "cf-iplongitude", "90.4"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"Inf falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "23.8", "cf-iplongitude", "+Inf"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"garbage falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "23,8", "cf-iplongitude", "east"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"overlong value falls back", headers("CF-IPCountry", "BD", "cf-iplatitude", "23."+strings.Repeat("1", 40), "cf-iplongitude", "90.4"),
			Client{Country: "BD", Point: bd, Known: true}},
		{"invalid coordinates and no country", headers("cf-iplatitude", "abc", "cf-iplongitude", "90.4"), Client{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FromHeaders(tt.h)
			if got.Country != tt.want.Country || got.Point != tt.want.Point || got.Known != tt.want.Known || got.Precise != tt.want.Precise {
				t.Fatalf("FromHeaders = {%q %+v known=%v precise=%v}, want {%q %+v known=%v precise=%v}",
					got.Country, got.Point, got.Known, got.Precise,
					tt.want.Country, tt.want.Point, tt.want.Known, tt.want.Precise)
			}
		})
	}
}

func TestCountryCentroid(t *testing.T) {
	for _, cc := range []string{"BD", "bd", " Bd ", "IN", "SG", "US", "DE", "NL", "GB", "JP", "XK"} {
		if _, ok := CountryCentroid(cc); !ok {
			t.Errorf("CountryCentroid(%q) not found", cc)
		}
	}
	for _, cc := range []string{"", "XX", "T1", "ZZ", "UK", "BGD", "B"} {
		if p, ok := CountryCentroid(cc); ok {
			t.Errorf("CountryCentroid(%q) = %+v, want not found", cc, p)
		}
	}
}

// TestCentroidsArePlausible checks the countries RouteVPN serves most
// against a box around each country's mainland.
func TestCentroidsArePlausible(t *testing.T) {
	boxes := map[string]struct{ latMin, latMax, lonMin, lonMax float64 }{
		"BD": {20.6, 26.7, 88.0, 92.7},
		"IN": {8.0, 35.5, 68.0, 97.5},
		"SG": {1.2, 1.5, 103.6, 104.1},
		"US": {24.5, 49.4, -125.0, -66.9},
		"DE": {47.3, 55.1, 5.9, 15.1},
		"NL": {50.7, 53.6, 3.3, 7.3},
		"GB": {49.9, 58.7, -8.2, 1.8},
		"JP": {30.0, 45.6, 129.0, 146.0},
	}
	for cc, b := range boxes {
		p, ok := CountryCentroid(cc)
		if !ok {
			t.Errorf("%s missing", cc)
			continue
		}
		if p.Lat < b.latMin || p.Lat > b.latMax || p.Lon < b.lonMin || p.Lon > b.lonMax {
			t.Errorf("%s centroid %+v outside its box %+v", cc, p, b)
		}
	}
}

func TestCentroidTableIsWellFormed(t *testing.T) {
	if len(centroids) < 249 {
		t.Fatalf("table has %d codes, want at least the 249 assigned ones", len(centroids))
	}
	for cc, p := range centroids {
		if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
			t.Errorf("key %q is not two upper-case letters", cc)
		}
		if !ValidPoint(p) {
			t.Errorf("%s: invalid point %+v", cc, p)
		}
	}
	for _, cc := range []string{"XX", "T1"} {
		if _, ok := centroids[cc]; ok {
			t.Errorf("%s must not be in the table: it means unknown", cc)
		}
	}
}

func TestValidPoint(t *testing.T) {
	tests := []struct {
		p    Point
		want bool
	}{
		{Point{0, 0}, true},
		{Point{90, 180}, true},
		{Point{-90, -180}, true},
		{dhaka, true},
		{Point{90.0001, 0}, false},
		{Point{-90.0001, 0}, false},
		{Point{0, 180.0001}, false},
		{Point{0, -180.0001}, false},
		{Point{math.NaN(), 0}, false},
		{Point{0, math.NaN()}, false},
		{Point{math.Inf(1), 0}, false},
		{Point{0, math.Inf(-1)}, false},
	}
	for _, tt := range tests {
		if got := ValidPoint(tt.p); got != tt.want {
			t.Errorf("ValidPoint(%+v) = %v, want %v", tt.p, got, tt.want)
		}
	}
}

func TestDistanceKm(t *testing.T) {
	tests := []struct {
		name string
		a, b Point
		want float64 // km
		tol  float64 // relative
	}{
		{"Dhaka-Singapore", dhaka, singapore, 2900, 0.05},
		{"London-New York", london, newYork, 5570, 0.02},
		{"same point", dhaka, dhaka, 0, 0},
		{"quarter of the equator", Point{0, 0}, Point{0, 90}, math.Pi / 2 * earthRadiusKm, 1e-9},
		{"pole to pole", Point{90, 0}, Point{-90, 0}, math.Pi * earthRadiusKm, 1e-9},
		{"antipodes", Point{10, 20}, Point{-10, -160}, math.Pi * earthRadiusKm, 1e-9},
		{"across the antimeridian", Point{0, 179.5}, Point{0, -179.5}, math.Pi / 180 * earthRadiusKm, 1e-9},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DistanceKm(tt.a, tt.b)
			if math.Abs(got-tt.want) > tt.tol*tt.want+1e-9 {
				t.Fatalf("DistanceKm = %.1f km, want %.1f km ±%.0f%%", got, tt.want, tt.tol*100)
			}
			if back := DistanceKm(tt.b, tt.a); math.Abs(back-got) > 1e-9 {
				t.Fatalf("not symmetric: %.6f vs %.6f", got, back)
			}
		})
	}
}

func TestEstimatedRTT(t *testing.T) {
	maxRTT := time.Duration(math.Round((2*maxSurfaceKm/100 + 10) * float64(time.Millisecond)))
	tests := []struct {
		km   float64
		want time.Duration
	}{
		{0, 10 * time.Millisecond},
		{50, 11 * time.Millisecond},
		{1000, 30 * time.Millisecond},
		{2900, 68 * time.Millisecond},
		{10000, 210 * time.Millisecond},
		{-5, 10 * time.Millisecond},
		{math.NaN(), 10 * time.Millisecond},
		{math.Inf(1), maxRTT},
		{1e12, maxRTT},
	}
	for _, tt := range tests {
		if got := EstimatedRTT(tt.km); got != tt.want {
			t.Errorf("EstimatedRTT(%v) = %v, want %v", tt.km, got, tt.want)
		}
	}
	// Dhaka is much closer to Singapore than to New York.
	if sg, ny := EstimatedRTT(DistanceKm(dhaka, singapore)), EstimatedRTT(DistanceKm(dhaka, newYork)); sg >= ny {
		t.Fatalf("Dhaka->SG %v should be below Dhaka->NY %v", sg, ny)
	}
}

func TestContextRoundTrip(t *testing.T) {
	if got := ClientFrom(context.Background()); got != (Client{}) {
		t.Fatal("empty context did not give the zero Client")
	}
	c := Client{Country: "SG", Point: singapore, Known: true, Precise: true}
	ctx := WithClient(context.Background(), c)
	if got := ClientFrom(ctx); got != c {
		t.Fatal("ClientFrom did not return the stored Client")
	}
	// A value of another type under a different key is not mistaken for it.
	type otherKey struct{}
	if got := ClientFrom(context.WithValue(context.Background(), otherKey{}, c)); got.Known {
		t.Fatal("ClientFrom read a value stored under another key")
	}
}

// TestClientIsRedacted guards the privacy rule: a Client formatted or
// logged by mistake shows no country or position.
func TestClientIsRedacted(t *testing.T) {
	c := Client{Country: "BD", Point: Point{Lat: 23.8103, Lon: 90.4125}, Known: true, Precise: true}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("connect", slog.Any("client", c))
	outputs := []string{
		buf.String(),
		fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprint(c),
	}
	for _, out := range outputs {
		for _, leak := range []string{"BD", "23.8", "90.4"} {
			if strings.Contains(out, leak) {
				t.Errorf("output %q contains %q", out, leak)
			}
		}
	}
}
