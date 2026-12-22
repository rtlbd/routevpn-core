// Package geo holds the client location Cloudflare reports for a request,
// which the API uses to place an "auto" connect on a nearby node
// (ADR-0040), and the distance arithmetic behind that choice.
//
// Privacy rule (ADR-0049, superseding ADR-0040 §2 in part): a Client
// describes where a customer's IP address is. Its country and city are
// recorded only where ADR-0049 §3 says (the audit log, sessions, devices
// and their connect history, through internal/origin), never when the
// request came through one of our nodes, and the point only as a device's
// rounded last position for placement. Never write a Client, or anything
// derived from it, to logs, traces or metric labels. Client redacts itself
// when formatted or logged as a guard against accidents, but code must not
// rely on that.
package geo

import (
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Header names set by Cloudflare. CF-IPCountry comes with IP geolocation;
// the city, latitude and longitude come with the "Add visitor location
// headers" managed transform (ADR-0036, ADR-0040, ADR-0049).
const (
	HeaderCountry   = "CF-IPCountry"
	HeaderCity      = "cf-ipcity"
	HeaderLatitude  = "cf-iplatitude"
	HeaderLongitude = "cf-iplongitude"
)

// MaxCityLen is the longest city name kept, in characters (the database
// checks the same bound).
const MaxCityLen = 100

// maxCityBytes bounds a city header before it is examined: 100 characters
// of at most 4 bytes each.
const maxCityBytes = 4 * MaxCityLen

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
	// City is the city Cloudflare reported (valid UTF-8, trimmed, 1-100
	// characters, no control or format characters), or "" when it is not
	// known. It does not make the location Known: placement needs a point.
	City string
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
// The city (cf-ipcity) is read on its own and dropped when it is not a
// plausible name (see City); a Tor exit drops it too (ADR-0049 §2).
//
// Header names are matched case-insensitively through http.Header's
// canonical form. Spoofed values steer only the sender's own placement
// within the nodes it may use anyway; ADR-0049 records them as reported.
func FromHeaders(h http.Header) Client {
	country := strings.ToUpper(strings.TrimSpace(h.Get(HeaderCountry)))
	if country == countryTor {
		return Client{}
	}
	city := cityFromHeader(h.Get(HeaderCity))
	centroid, inTable := CountryCentroid(country)
	if !inTable { // XX, malformed or unassigned codes
		country = ""
	}
	if p, ok := pointFromHeaders(h); ok {
		return Client{Country: country, City: city, Point: p, Known: true, Precise: true}
	}
	if inTable {
		return Client{Country: country, City: city, Point: centroid, Known: true}
	}
	return Client{City: city}
}

// cityFromHeader returns the city header's value trimmed, or "" when it is
// not valid UTF-8, empty, longer than MaxCityLen characters, or holds a
// control, format, private-use or line/paragraph separator character
// (ADR-0049 §2). Cloudflare sends non-ASCII names as UTF-8.
func cityFromHeader(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > maxCityBytes || !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxCityLen {
		return ""
	}
	for _, r := range v {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp) || r == utf8.RuneError {
			return ""
		}
	}
	return v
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

// RoundPoint rounds p to one decimal place (about 11 km), the precision a
// device's last position is kept at (ADR-0049 §3).
func RoundPoint(p Point) Point {
	return Point{Lat: math.Round(p.Lat*10) / 10, Lon: math.Round(p.Lon*10) / 10}
}
