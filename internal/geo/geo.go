// Package geo holds the client location the API uses to place an "auto"
// connect on a nearby node (ADR-0040), and the distance arithmetic behind
// that choice.
//
// Privacy rule (ADR-0040 §2): a Client describes where a customer's IP
// address is. It lives only for one request. Never write it, or anything
// derived from it, to the database, logs, audit entries, traces or metric
// labels. Client redacts itself when formatted or logged as a guard against
// accidents, but code must not rely on that.
package geo

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Header names set by Cloudflare. CF-IPCountry comes with IP geolocation;
// the latitude and longitude come with the "Add visitor location headers"
// managed transform (ADR-0036, ADR-0040).
const (
	HeaderCountry   = "CF-IPCountry"
	HeaderLatitude  = "cf-iplatitude"
	HeaderLongitude = "cf-iplongitude"
)

// countryTor is the code Cloudflare sends for a Tor exit. The location
// would be the exit relay's, so it is treated as unknown even with
// coordinates. XX (no data) needs no constant: it is not in the table.
const countryTor = "T1"

// maxCoordLen bounds a latitude or longitude header before it is parsed.
// Real values are short ("23.81030"); anything longer is not worth parsing.
const maxCoordLen = 32

// Point is a position on the Earth in decimal degrees (WGS 84).
type Point struct {
	Lat, Lon float64
}

// Client is the approximate location of the client of one request.
//
// The zero value is an unknown location, which means "place as before
// ADR-0040". Do not log or store it (see the package comment).
type Client struct {
	// Country is an ISO 3166-1 alpha-2 code from the centroid table, in
	// upper case, or "" when it is not known.
	Country string
	// Point is the client's position. It is meaningful only when Known.
	Point Point
	// Known is false when the location is unknown.
	Known bool
	// Precise is true when Point comes from the latitude and longitude
	// headers, false when it is the country's centroid.
	Precise bool
}

// LogValue keeps a Client out of logs even if it is passed to slog by
// mistake.
func (c Client) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// String keeps a Client out of formatted output (%v, %s) by mistake.
func (c Client) String() string { return "geo.Client{redacted}" }

// GoString keeps a Client out of %#v output by mistake.
func (c Client) GoString() string { return c.String() }

// FromHeaders reads the client location from Cloudflare's headers.
//
// The order follows ADR-0040 §2:
//  1. latitude and longitude, when both parse as finite numbers in range;
//  2. the country's centroid, when CF-IPCountry is a known country;
//  3. unknown otherwise: no or malformed header, XX, or T1 (Tor, always
//     unknown because the position would be the exit relay's).
//
// Header names are matched case-insensitively through http.Header's
// canonical form. Spoofed values are harmless: they only steer the
// sender's own placement within the nodes it may use anyway.
func FromHeaders(h http.Header) Client {
	country := strings.ToUpper(strings.TrimSpace(h.Get(HeaderCountry)))
	if country == countryTor {
		return Client{}
	}
	centroid, inTable := CountryCentroid(country)
	if !inTable { // XX, malformed or unassigned codes
		country = ""
	}
	if p, ok := pointFromHeaders(h); ok {
		return Client{Country: country, Point: p, Known: true, Precise: true}
	}
	if inTable {
		return Client{Country: country, Point: centroid, Known: true}
	}
	return Client{}
}

// pointFromHeaders parses the latitude and longitude headers. Both must be
// present, finite and in range.
func pointFromHeaders(h http.Header) (Point, bool) {
	lat, ok := parseCoord(h.Get(HeaderLatitude))
	if !ok {
		return Point{}, false
	}
	lon, ok := parseCoord(h.Get(HeaderLongitude))
	if !ok {
		return Point{}, false
	}
	p := Point{Lat: lat, Lon: lon}
	return p, ValidPoint(p)
}

func parseCoord(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > maxCoordLen {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// CountryCentroid returns the approximate centre of the country with the
// ISO 3166-1 alpha-2 code cc (upper or lower case, surrounding spaces
// ignored). It reports false for codes not in the table, including XX and
// T1.
func CountryCentroid(cc string) (Point, bool) {
	p, ok := centroids[strings.ToUpper(strings.TrimSpace(cc))]
	return p, ok
}

// ValidPoint reports whether p has finite coordinates with latitude in
// [-90, 90] and longitude in [-180, 180].
func ValidPoint(p Point) bool {
	return isFinite(p.Lat) && isFinite(p.Lon) &&
		p.Lat >= -90 && p.Lat <= 90 &&
		p.Lon >= -180 && p.Lon <= 180
}

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// earthRadiusKm is the mean Earth radius (IUGG).
const earthRadiusKm = 6371.0088

// DistanceKm returns the great-circle distance between a and b in
// kilometres (haversine formula on a spherical Earth). The error against
// the ellipsoid is under 0.5 %, far below what placement needs.
func DistanceKm(a, b Point) float64 {
	lat1, lat2 := radians(a.Lat), radians(b.Lat)
	dLat := lat2 - lat1
	dLon := radians(b.Lon - a.Lon)
	s := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	// Rounding can push s a hair outside [0, 1] for (near) antipodes.
	s = math.Min(1, math.Max(0, s))
	return 2 * earthRadiusKm * math.Asin(math.Sqrt(s))
}

func radians(deg float64) float64 { return deg * math.Pi / 180 }

// Round-trip estimate from ADR-0040 §5: light in fibre covers about
// 200 km/ms; routes are rarely direct, so count 100 km/ms each way, plus a
// fixed cost for the access network and processing.
const (
	kmPerMs      = 100.0
	baseRTTMs    = 10.0
	maxSurfaceKm = 20038.0 // half the equatorial circumference: the longest great-circle distance
)

// EstimatedRTT returns the round-trip time ADR-0040 estimates for a
// great-circle distance of km kilometres: 2 × km / 100 ms + 10 ms.
// Negative or NaN distances count as 0, and distances are capped at the
// longest possible great-circle distance.
func EstimatedRTT(km float64) time.Duration {
	if !(km > 0) { // also catches NaN
		km = 0
	}
	km = math.Min(km, maxSurfaceKm)
	ms := 2*km/kmPerMs + baseRTTMs
	return time.Duration(math.Round(ms * float64(time.Millisecond)))
}

// clientKey is the context key for a Client.
type clientKey struct{}

// WithClient returns a copy of ctx that carries c for the rest of the
// request.
func WithClient(ctx context.Context, c Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// ClientFrom returns the Client stored by WithClient, or the zero Client
// (unknown location) if there is none.
func ClientFrom(ctx context.Context) Client {
	c, _ := ctx.Value(clientKey{}).(Client)
	return c
}
