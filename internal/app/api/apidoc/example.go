package apidoc

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// opaqueToken has the shape of the API's opaque tokens (refresh, e-mail and
// second-factor tokens): 32 random bytes in unpadded base64url.
//
// The made-up tokens in this file are allowlisted for gitleaks by exact
// value in .gitleaks.toml; change both together.
const opaqueToken = "q7JmV0c3dKx2Lr9a8bW3nYt5Fz1PoQeHsXgUiDk4N2c" //nolint:gosec // G101: made-up value shown in the docs, not a credential

// Fixed instants, so examples are stable from one generation to the next.
const (
	exampleNow    = "2026-12-11T09:30:00Z"
	exampleLater  = "2027-01-10T09:30:00Z"
	exampleBefore = "2026-12-11T09:28:41Z"
	exampleDate   = "2026-12-11"
)

// shape is an object schema with its allOf parts merged.
type shape struct {
	props      [][2]*yaml.Node // name, schema
	required   map[string]bool
	additional *yaml.Node // schema of additionalProperties, if any
	closed     bool       // additionalProperties: false
}

// objectShape merges properties, required and additionalProperties of s and
// of every allOf part, in declaration order.
func (sp *spec) objectShape(s *yaml.Node) shape {
	sh := shape{required: map[string]bool{}}
	seen := map[string]bool{}
	var add func(n *yaml.Node, depth int)
	add = func(n *yaml.Node, depth int) {
		n, _ = sp.deref(n)
		if n == nil || depth > 16 {
			return
		}
		for _, p := range pairs(get(n, "properties")) {
			if !seen[p[0].Value] {
				seen[p[0].Value] = true
				sh.props = append(sh.props, p)
			}
		}
		if r := get(n, "required"); r != nil {
			for _, c := range r.Content {
				sh.required[c.Value] = true
			}
		}
		if a := get(n, "additionalProperties"); a != nil {
			switch {
			case a.Kind == yaml.ScalarNode && a.Value == "false":
				sh.closed = true
			case a.Kind == yaml.MappingNode:
				sh.additional = a
			}
		}
		if all := get(n, "allOf"); all != nil {
			for _, c := range all.Content {
				add(c, depth+1)
			}
		}
	}
	add(s, 0)
	return sh
}

// types returns the schema's types ("type: string" or "type: [string, null]").
func types(s *yaml.Node) []string {
	t := get(s, "type")
	if t == nil {
		return nil
	}
	if t.Kind == yaml.ScalarNode {
		return []string{t.Value}
	}
	var out []string
	for _, c := range t.Content {
		out = append(out, c.Value)
	}
	return out
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// generator derives an example value from a schema.
type generator struct {
	sp      *spec
	request bool // a request body or parameter, not a response
	active  map[*yaml.Node]int
}

func (sp *spec) newGenerator(request bool) *generator {
	return &generator{sp: sp, request: request, active: map[*yaml.Node]int{}}
}

// example returns an example for schema s of a field called name (snake
// case, "" for a top-level body). owner is the component name of the object
// the field belongs to ("Node" for Node.id), used to make IDs consistent.
func (g *generator) example(s *yaml.Node, name, owner string) any {
	s, comp := g.sp.deref(s)
	if s == nil {
		return nil
	}
	if g.active[s] > 1 { // recursive schema: stop
		return nil
	}
	g.active[s]++
	defer func() { g.active[s]-- }()
	if comp != "" {
		owner = comp
	}

	if v := get(s, "example"); v != nil {
		return value(v)
	}
	if v := get(s, "examples"); v != nil && v.Kind == yaml.SequenceNode && len(v.Content) > 0 {
		return value(v.Content[0])
	}
	if v := get(s, "const"); v != nil {
		return value(v)
	}
	if v := get(s, "enum"); v != nil && len(v.Content) > 0 {
		return value(v.Content[0])
	}
	if v := get(s, "default"); v != nil {
		return value(v)
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if alts := get(s, key); alts != nil {
			for _, alt := range alts.Content {
				a, _ := g.sp.deref(alt)
				if t := types(a); len(t) == 1 && t[0] == "null" {
					continue
				}
				return g.example(alt, name, owner)
			}
		}
	}

	t := types(s)
	if has(t, "null") && (len(t) == 1 || nullByDefault(name)) {
		return nil
	}
	switch {
	case has(t, "object") || get(s, "properties") != nil || get(s, "allOf") != nil:
		return g.object(s, owner)
	case has(t, "array"):
		item := g.example(get(s, "items"), singular(name), owner)
		n := 1
		if m := intOf(get(s, "minItems")); m > 1 {
			n = int(m)
		}
		out := make([]any, n)
		for i := range out {
			out[i] = item
		}
		return out
	case has(t, "string"):
		return g.str(s, name, owner)
	case has(t, "integer"):
		return intExample(s, name)
	case has(t, "number"):
		return float64(intExample(s, name))
	case has(t, "boolean"):
		return false
	}
	return nil
}

func (g *generator) object(s *yaml.Node, owner string) any {
	sh := g.sp.objectShape(s)
	o := &object{}
	for _, p := range sh.props {
		o.set(p[0].Value, g.example(p[1], p[0].Value, owner))
	}
	if len(sh.props) == 0 && sh.additional != nil {
		o.set("example", g.example(sh.additional, "", owner))
	}
	return o
}

func (g *generator) str(s *yaml.Node, name, owner string) string {
	v := ""
	switch str(s, "format") {
	case "uuid":
		v = exampleUUID(idKey(name, owner))
	case "date-time":
		v = exampleTime(name)
	case "date":
		v = exampleDate
	case "email":
		v = "customer@example.com"
	case "uri":
		v = "https://api.routevpn.example/"
	case "byte":
		v = "cm91dGV2cG4tZXhhbXBsZQ=="
	default:
		v = stringByName(name)
		if name == "name" {
			v = nameByOwner(owner)
		}
	}
	if min := int(intOf(get(s, "minLength"))); len([]rune(v)) < min {
		v += strings.Repeat("x", min-len([]rune(v)))
	}
	if max := intOf(get(s, "maxLength")); max > 0 && int64(len([]rune(v))) > max {
		v = string([]rune(v)[:max])
	}
	return v
}

// nullByDefault reports whether a nullable field is better shown as null:
// timestamps and reasons of things that have not happened yet.
func nullByDefault(name string) bool {
	for _, p := range []string{"revoked", "deleted", "ended", "decommissioned", "suspended", "cancelled", "canceled", "failed", "disabled", "closed", "replaced", "superseded", "last_error", "error", "engine_message", "detail", "from_status"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return strings.HasSuffix(name, "_reason") || strings.HasSuffix(name, "_error")
}

func exampleTime(name string) string {
	switch {
	case strings.Contains(name, "expire"), strings.Contains(name, "until"), strings.HasPrefix(name, "ends"),
		strings.HasPrefix(name, "end_"), strings.Contains(name, "not_after"), strings.HasPrefix(name, "next_"),
		strings.HasPrefix(name, "renew"), strings.HasPrefix(name, "period_end"):
		return exampleLater
	case strings.HasPrefix(name, "last_"), strings.HasSuffix(name, "seen_at"):
		return exampleBefore
	}
	return exampleNow
}

// nameByOwner names a thing after the schema, or the operation of an
// inline request body, it belongs to.
func nameByOwner(owner string) string {
	switch {
	case strings.Contains(owner, "Card"):
		return "December retail"
	case strings.Contains(owner, "Node"):
		return "sg-1"
	case strings.Contains(owner, "Plan"):
		return "Monthly 2 devices"
	case strings.Contains(owner, "Device"):
		return "Pixel 9"
	case strings.Contains(owner, "Role"):
		return "support"
	case strings.Contains(owner, "Reseller"):
		return "Dhaka Mobile Point"
	}
	return "Example"
}

// stringByName gives plain strings a value that fits the field.
func stringByName(name string) string {
	known := map[string]string{ //nolint:gosec // G101: made-up values shown in the docs, not credentials
		"currency":           "BDT",
		"country_code":       "SG",
		"region_code":        "sg",
		"city":               "Singapore",
		"email":              "customer@example.com",
		"password":           "correct horse battery staple",
		"new_password":       "correct horse battery staple",
		"current_password":   "an older passphrase",
		"secret_access_key":  "example-secret-key-0123456789",
		"age_identity":       "AGE-SECRET-KEY-1EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEX",
		"display_name":       "Rahim Uddin",
		"locale":             "bn",
		"timezone":           "Asia/Dhaka",
		"platform":           "android",
		"app_version":        "1.4.2",
		"agent_version":      "0.9.3",
		"host":               "sg1.vpn.example.net",
		"public_host":        "sg1.vpn.example.net",
		"endpoint":           "sg1.vpn.example.net:51820",
		"public_key":         "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
		"request_id":         "286a0563953b490715ac106be32fab1b",
		"reason":             "Requested by the account holder",
		"note":               "Paid in cash at the Dhaka office",
		"description":        "Monthly plan, 2 devices",
		"message":            "resource not found",
		"user_agent":         "RouteVPN/1.4.2 (Android 15)",
		"ip":                 "203.0.113.24",
		"ip_address":         "203.0.113.24",
		"address":            "10.64.0.2/32",
		"address_v4":         "10.64.0.2/32",
		"address_v6":         "fd00:64::2/128",
		"ipv4_subnet":        "10.64.0.0/24",
		"ipv6_subnet":        "fd00:64::/64",
		"cidr":               "10.64.0.0/24",
		"token":              opaqueToken,
		"refresh_token":      opaqueToken,
		"mfa_token":          "Xk2vQ9pL7rT4wZ1yB8nM5cF3hJ6dG0sA2eU9iO4kR7t",
		"next_cursor":        "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
		"provider_ref":       "BKASH-TRX-8F3K2Q",
		"provider_event_id":  "evt_8f3k2q7m",
		"client_ip":          "203.0.113.24",
		"correlation_id":     "286a0563953b490715ac106be32fab1b",
		"server_address":     "10.64.0.1",
		"server_public_key":  "gN65BkIKy1eCE9pP1wdc8ROUtkHLF2PfAqYdyYBz6EA=",
		"allowed_ip":         "0.0.0.0/0",
		"dns":                "1.1.1.1",
		"role":               "support",
		"capability":         "engines.v1",
		"hint":               "4821",
		"number":             "482915734821",
		"serial":             "5f2c9a1e7b3d4c6f8a01",
		"issuer":             "CN=RouteVPN Node Issuing CA,O=RouteVPN",
		"access_token":       "eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIwMTkzYjRjMi4uLiJ9.c2lnbmF0dXJl",
		"code":               "123456",
		"recovery_code":      "ab2cd-ef3gh",
		"secret":             "JBSWY3DPEHPK3PXP",
		"otpauth_url":        "otpauth://totp/RouteVPN:customer@example.com?secret=JBSWY3DPEHPK3PXP&issuer=RouteVPN",
		"name":               "Example",
		"provider":           "manual",
		"reference":          "BKASH-TRX-8F3K2Q",
		"external_ref":       "BKASH-TRX-8F3K2Q",
		"fingerprint":        "3f1a9c0e6b2d4f8a7c5e1b0d9f2a6c4e8b7d1f3a5c9e0b2d4f6a8c1e3b5d7f9a",
		"engine_id":          "awg0",
		"kind":               "amneziawg",
		"tier":               "standard",
		"action":             "admin.node_decommissioned",
		"target_type":        "node",
		"config":             "[Interface]\nAddress = 10.64.0.2/32\n...",
		"label":              "Office laptop",
		"title":              "Your subscription ends in 3 days",
		"body":               "Renew to keep your connection.",
		"version":            "v0.1.1",
		"commit":             "79f3e375bb4f",
		"status":             "active",
		"state":              "active",
		"prefix":             "RV",
		"batch_name":         "December retail",
		"setup_command":      "curl -fsSL https://api.routevpn.example/api/v1/node-setup/script | sudo sh -s -- --token rvn_setup_...",
		"script":             "#!/bin/sh\n...",
		"fingerprint_sha256": "3f1a9c0e6b2d4f8a7c5e1b0d9f2a6c4e8b7d1f3a5c9e0b2d4f6a8c1e3b5d7f9a",
	}
	if v, ok := known[name]; ok {
		return v
	}
	switch {
	case strings.HasSuffix(name, "_id"):
		return exampleUUID(name)
	case strings.HasSuffix(name, "_currency"):
		return "BDT"
	case strings.HasSuffix(name, "_email"):
		return "customer@example.com"
	case name == "plan_name":
		return "Monthly 2 devices"
	case name == "reseller_name":
		return "Dhaka Mobile Point"
	case strings.HasSuffix(name, "_name"):
		return "Example"
	case strings.HasSuffix(name, "_reason"):
		return "Requested by the account holder"
	case strings.HasSuffix(name, "_code"):
		return "example"
	case name == "":
		return "example"
	}
	return "example " + strings.ReplaceAll(name, "_", " ")
}

func intExample(s *yaml.Node, name string) int64 {
	min, hasMin := intOK(get(s, "minimum"))
	max, hasMax := intOK(get(s, "maximum"))
	known := map[string]int64{
		"duration_days": 30, "days": 30, "device_limit": 2, "max_devices": 2, "limit": 20,
		"port": 51820, "listen_port": 51820, "max_peers": 250, "mtu": 1280, "keepalive": 25,
		"quantity": 10, "count": 10, "generation": 1, "family": 4, "attempts": 1, "priority": 100,
		"persistent_keepalive": 25, "vpn_port": 51820, "bandwidth_mbps": 1000, "expires_in": 900,
		"sort_order": 10, "size": 65534, "number": 1042, "serial": 100001,
	}
	v, ok := known[name]
	switch {
	case ok:
	case strings.HasSuffix(name, "_minor"):
		v = 50000
	case strings.HasSuffix(name, "_bytes") || strings.HasSuffix(name, "bytes"):
		v = 10737418240
	case strings.HasSuffix(name, "_count") || strings.HasSuffix(name, "_total") || strings.HasPrefix(name, "total"):
		v = 3
	case strings.HasSuffix(name, "_days"):
		v = 30
	case strings.HasSuffix(name, "_seconds"):
		v = 60
	case hasMin:
		v = min
	default:
		v = 1
	}
	if hasMin && v < min {
		v = min
	}
	if hasMax && v > max {
		v = max
	}
	return v
}

func intOK(n *yaml.Node) (int64, bool) {
	if n == nil || n.Kind != yaml.ScalarNode {
		return 0, false
	}
	var v int64
	if _, err := fmt.Sscan(n.Value, &v); err != nil {
		return 0, false
	}
	return v, true
}

func intOf(n *yaml.Node) int64 {
	v, _ := intOK(n)
	return v
}

// idKey picks the name an example UUID is derived from, so that the same
// thing has the same ID everywhere: Node.id, node_id and {nodeID} agree.
func idKey(name, owner string) string {
	name = snake(name)
	if name == "id" && owner != "" {
		o := strings.TrimPrefix(owner, "Admin")
		for _, suf := range []string{"Envelope", "Summary", "Detail", "View", "Item", "Row"} {
			o = strings.TrimSuffix(o, suf)
		}
		return snake(o) + "_id"
	}
	return name
}

// exampleUUID returns a stable, well-formed UUIDv7-shaped value for key.
func exampleUUID(key string) string {
	h := sha256.Sum256([]byte("routevpn-example:" + key))
	return fmt.Sprintf("0193%04x-%04x-7%03x-8%03x-%012x",
		uint16(h[0])<<8|uint16(h[1]), uint16(h[2])<<8|uint16(h[3]),
		(uint16(h[4])<<8|uint16(h[5]))&0xfff, (uint16(h[6])<<8|uint16(h[7]))&0xfff,
		uint64(h[8])<<40|uint64(h[9])<<32|uint64(h[10])<<24|uint64(h[11])<<16|uint64(h[12])<<8|uint64(h[13]))
}

// snake converts "nodeID" or "NodeEngine" to "node_id" or "node_engine".
func snake(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i, c := range r {
		if unicode.IsUpper(c) {
			prevLower := i > 0 && (unicode.IsLower(r[i-1]) || unicode.IsDigit(r[i-1]))
			nextLower := i+1 < len(r) && unicode.IsLower(r[i+1])
			if i > 0 && (prevLower || (nextLower && unicode.IsUpper(r[i-1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(c))
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

func singular(name string) string {
	switch {
	case name == "dns" || name == "status" || name == "address":
		return name
	case strings.HasSuffix(name, "ies"):
		return strings.TrimSuffix(name, "ies") + "y"
	case strings.HasSuffix(name, "ses"):
		return strings.TrimSuffix(name, "es")
	case strings.HasSuffix(name, "s") && !strings.HasSuffix(name, "ss"):
		return strings.TrimSuffix(name, "s")
	}
	return name
}

var (
	uuidRE     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	dateTimeRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	dateRE     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	emailRE    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// validate checks v against schema s and returns what does not match, each
// prefixed with the JSON path at.
func (sp *spec) validate(v any, s *yaml.Node, at string) []string {
	return sp.check(v, s, at, 0)
}

func (sp *spec) check(v any, s *yaml.Node, at string, depth int) []string {
	s, _ = sp.deref(s)
	if s == nil || depth > 32 {
		return nil
	}
	var errs []string
	fail := func(format string, args ...any) {
		errs = append(errs, at+": "+fmt.Sprintf(format, args...))
	}
	if all := get(s, "allOf"); all != nil {
		// Object parts are checked together below, so that one part's
		// additionalProperties: false does not reject the other's fields.
		for _, c := range all.Content {
			if c2, _ := sp.deref(c); get(c2, "properties") == nil && get(c2, "allOf") == nil {
				errs = append(errs, sp.check(v, c, at, depth+1)...)
			}
		}
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if alts := get(s, key); alts != nil {
			ok := false
			for _, alt := range alts.Content {
				if len(sp.check(v, alt, at, depth+1)) == 0 {
					ok = true
					break
				}
			}
			if !ok {
				fail("matches no %s alternative", key)
			}
		}
	}
	if c := get(s, "const"); c != nil && marshal(value(c)) != marshal(v) {
		fail("want const %s, got %s", marshal(value(c)), marshal(v))
	}
	if e := get(s, "enum"); e != nil {
		ok := false
		for _, c := range e.Content {
			if marshal(value(c)) == marshal(v) {
				ok = true
				break
			}
		}
		if !ok {
			fail("%s is not in the enum", marshal(v))
		}
	}

	t := types(s)
	isObject := get(s, "properties") != nil || (get(s, "allOf") != nil && len(t) == 0)
	if len(t) > 0 && !typeMatches(v, t) {
		fail("want type %v, got %s", t, marshal(v))
		return errs
	}
	switch x := v.(type) {
	case *object:
		if len(t) > 0 && !has(t, "object") {
			return errs
		}
		if !isObject && !has(t, "object") {
			return errs
		}
		sh := sp.objectShape(s)
		for r := range sh.required {
			if _, ok := x.get(r); !ok {
				fail("required field %q is missing", r)
			}
		}
		known := map[string]*yaml.Node{}
		for _, p := range sh.props {
			known[p[0].Value] = p[1]
		}
		for _, k := range x.keys {
			ps, ok := known[k]
			switch {
			case ok:
				errs = append(errs, sp.check(x.vals[k], ps, at+"."+k, depth+1)...)
			case sh.additional != nil:
				errs = append(errs, sp.check(x.vals[k], sh.additional, at+"."+k, depth+1)...)
			case sh.closed:
				fail("field %q is not allowed", k)
			}
		}
	case []any:
		if min, ok := intOK(get(s, "minItems")); ok && int64(len(x)) < min {
			fail("fewer than %d items", min)
		}
		if max, ok := intOK(get(s, "maxItems")); ok && int64(len(x)) > max {
			fail("more than %d items", max)
		}
		if items := get(s, "items"); items != nil {
			for i, e := range x {
				errs = append(errs, sp.check(e, items, fmt.Sprintf("%s[%d]", at, i), depth+1)...)
			}
		}
	case string:
		n := int64(len([]rune(x)))
		if min, ok := intOK(get(s, "minLength")); ok && n < min {
			fail("shorter than %d characters", min)
		}
		if max, ok := intOK(get(s, "maxLength")); ok && n > max {
			fail("longer than %d characters", max)
		}
		if p := str(s, "pattern"); p != "" {
			re, err := regexp.Compile(p)
			switch {
			case err != nil:
				fail("pattern %q does not compile: %v", p, err)
			case !re.MatchString(x):
				fail("%q does not match %s", x, p)
			}
		}
		formats := map[string]*regexp.Regexp{"uuid": uuidRE, "date-time": dateTimeRE, "date": dateRE, "email": emailRE}
		if re := formats[str(s, "format")]; re != nil && !re.MatchString(x) {
			fail("%q is not a valid %s", x, str(s, "format"))
		}
	case int64:
		if min, ok := intOK(get(s, "minimum")); ok && x < min {
			fail("%d is below the minimum %d", x, min)
		}
		if max, ok := intOK(get(s, "maximum")); ok && x > max {
			fail("%d is above the maximum %d", x, max)
		}
	}
	return errs
}

func typeMatches(v any, t []string) bool {
	switch x := v.(type) {
	case nil:
		return has(t, "null")
	case bool:
		return has(t, "boolean")
	case int64:
		return has(t, "integer") || has(t, "number")
	case float64:
		return has(t, "number") || (has(t, "integer") && x == float64(int64(x)))
	case string:
		return has(t, "string")
	case []any:
		return has(t, "array")
	case *object:
		return has(t, "object")
	}
	return false
}
