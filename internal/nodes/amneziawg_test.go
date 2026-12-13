package nodes

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// base is a valid AmneziaWG 1.x-style set (verified with a real handshake
// against 3x-ui v3.10.0 in the ADR-0006 gate).
func base() map[string]string {
	return map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35",
		"H1": "1000", "H2": "2000", "H3": "3000", "H4": "4000"}
}

func with(kv ...string) map[string]string {
	m := base()
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == "<delete>" {
			delete(m, kv[i])
		} else {
			m[kv[i]] = kv[i+1]
		}
	}
	return m
}

func TestValidateAmneziaWGParamsAccepts(t *testing.T) {
	cases := map[string]map[string]string{
		"1.x set":            base(),
		"generated 2.x set":  with("Jmin", "84", "Jmax", "247", "S1", "19", "S2", "38", "S3", "49", "S4", "15", "I1", "<r 233>"),
		"H ranges":           with("H1", "100-200", "H2", "300-400", "H3", "500-600", "H4", "700-800"),
		"all H blank":        with("H1", "<delete>", "H2", "<delete>", "H3", "<delete>", "H4", "<delete>"),
		"H4 max":             with("H4", "4294967295"),
		"Jc 0":               with("Jc", "0"),
		"Jc 128":             with("Jc", "128"),
		"J maxima":           with("Jmin", "65535", "Jmax", "65535"),
		"Jmin equals Jmax":   with("Jmin", "50", "Jmax", "50"),
		"S maxima":           with("S1", "1552", "S2", "1607", "S3", "1636", "S4", "32"),
		"S2 maximum":         with("S2", "1608"),
		"signatures":         with("I1", "<r 64>", "I2", "<b 0xdeadbeef><r 16><t>", "I5", "<rc 8>"),
		"all signature tags": with("I1", "<b 0x01><t><r 8><rc 4><rd 4><d><ds><dz 2>"),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := validateAmneziaWGParams(in)
			if err != nil {
				t.Fatal(err)
			}
			if len(out) != len(in) {
				t.Fatalf("%d of %d params returned", len(out), len(in))
			}
			// Canonical order.
			pos := -1
			for _, p := range out {
				i := indexOf(engineParamOrder, p.Key)
				if i <= pos {
					t.Fatalf("out of order: %v", out)
				}
				pos = i
			}
		})
	}
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

func TestValidateAmneziaWGParamsCanonicalises(t *testing.T) {
	out, err := validateAmneziaWGParams(with("Jc", "04", "H1", "0100-0200"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range out {
		got[p.Key] = p.Value
	}
	if got["Jc"] != "4" || got["H1"] != "100-200" {
		t.Fatalf("%v", got)
	}
	// A single-value range is written as the value.
	out, _ = validateAmneziaWGParams(with("H1", "7-7"))
	if out[5].Key != "H1" || out[5].Value != "7" {
		t.Fatalf("%v", out)
	}
	// S3/S4 = 0 is the same as absent, as Agents report it.
	zero, err := validateAmneziaWGParams(with("S3", "0", "S4", "00"))
	if err != nil {
		t.Fatal(err)
	}
	absent, _ := validateAmneziaWGParams(with())
	if !slices.Equal(zero, absent) {
		t.Fatalf("S3/S4 = 0: %v, absent: %v", zero, absent)
	}
	kept, _ := validateAmneziaWGParams(with("S3", "1", "S4", "2"))
	if got := paramValues(kept); got["S3"] != "1" || got["S4"] != "2" {
		t.Fatalf("%v", kept)
	}
}

func paramValues(ps []EngineParam) map[string]string {
	m := map[string]string{}
	for _, p := range ps {
		m[p.Key] = p.Value
	}
	return m
}

func TestValidateAmneziaWGParamsRejects(t *testing.T) {
	cases := map[string]struct {
		in   map[string]string
		want string
	}{
		"missing Jc":           {with("Jc", "<delete>"), "Jc is required"},
		"missing S2":           {with("S2", "<delete>"), "S2 is required"},
		"3x-ui JSON key":       {with("headerProtectionKey", "x"), "unsupported parameters [headerProtectionKey]"},
		"lower-case key":       {with("jc", "4"), "unsupported"},
		"negative":             {with("S1", "-1"), "S1 must be an integer"},
		"sign":                 {with("Jc", "+4"), "Jc must be an integer"},
		"not a number":         {with("Jmin", "abc"), "Jmin must be an integer"},
		"empty":                {with("Jc", ""), "Jc must be an integer"},
		"over uint32":          {with("Jc", "4294967296"), "Jc must be an integer"},
		"Jc over 128":          {with("Jc", "129"), "Jc must be between 0 and 128"},
		"Jmin over 65535":      {with("Jmin", "65536", "Jmax", "70000"), "Jmin must be between 0 and 65535"},
		"Jmax over 65535":      {with("Jmax", "65536"), "Jmax must be between 0 and 65535"},
		"Jmin above Jmax":      {with("Jmin", "100", "Jmax", "50"), "Jmin must not exceed Jmax"},
		"S1+56 = S2":           {with("S1", "20", "S2", "76"), "S1+56 must not equal S2"},
		"S1 too large":         {with("S1", "1553"), "S1 must be between 0 and 1552"},
		"S2 too large":         {with("S2", "1609"), "S2 must be between 0 and 1608"},
		"S3 too large":         {with("S3", "1637"), "S3 must be between 0 and 1636"},
		"S4 too large":         {with("S4", "33"), "S4 must be between 0 and 32"},
		"H overlap":            {with("H1", "100-300", "H2", "250-400"), "H1 and H2 overlap"},
		"H equal":              {with("H1", "2-2", "H2", "2-2"), "H1 and H2 overlap"},
		"H vs default":         {with("H1", "2", "H2", "<delete>"), "H1 and H2 overlap"},
		"H reversed":           {with("H1", "200-100"), "H1 must be an integer or a low-high range"},
		"H over uint32":        {with("H1", "4294967296"), "H1 must be an integer or a low-high range"},
		"H empty":              {with("H3", ""), "H3 must be"},
		"H spaces":             {with("H1", "1 - 2"), "H1 must be"},
		"unknown tag":          {with("I1", "<x 1>"), "I1 uses unknown tag <x>"},
		"empty tag":            {with("I1", "<>"), "I1 uses unknown tag <>"},
		"unclosed":             {with("I1", "<r 16"), "I1 is missing an enclosing '>'"},
		"text outside tags":    {with("I1", "r 16"), "I1 must be a sequence"},
		"empty signature":      {with("I2", ""), "I2 must not be empty"},
		"newline":              {with("I1", "<b 0x01\n>"), "I1 has an invalid character"},
		"comment character":    {with("I1", "<b #1>"), "I1 has an invalid character"},
		"nested":               {with("I1", "<b <r 1>>"), "I1 has an invalid character"},
		"too long":             {with("I1", "<b 0x"+strings.Repeat("ab", 512)+">"), "I1 is longer than 1024"},
		"unicode in signature": {with("I1", "<b é>"), "I1 has an invalid character"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := validateAmneziaWGParams(c.in)
			if err == nil {
				t.Fatalf("accepted %v", out)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q, want %q", err, c.want)
			}
		})
	}
}

// testHPK is a random header protection key: no key is checked in.
func testHPK(t *testing.T) string {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k)
}

// set31 is base() with the paddings header protection needs and the AmneziaWG
// 3.1 fields the way 3x-ui v3.12.0 generates them, plus kv.
func set31(t *testing.T, kv ...string) map[string]string {
	t.Helper()
	m := with("S1", "40", "S2", "77", "S3", "30", "S4", "16", "I1", "<r 64>",
		"HeaderProtectionKey", testHPK(t), "ContentPaddingAddition", "12-40",
		"RekeyAfterTime", "110-130", "RekeyTimeout", "4-6", "RejectAfterTime", "170-220",
		"KeepaliveTimeout", "9-14", "MaxHandshakeAttempts", "18-30",
		"RandomTrailers", "on", "DisableCookies", "on")
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == "<delete>" {
			delete(m, kv[i])
		} else {
			m[kv[i]] = kv[i+1]
		}
	}
	return m
}

func TestValidateAmneziaWG31Params(t *testing.T) {
	in := set31(t)
	out, err := validateAmneziaWGParams(in)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, p := range out {
		keys = append(keys, p.Key)
		if p.Value != in[p.Key] {
			t.Errorf("%s = %q, want %q", p.Key, p.Value, in[p.Key])
		}
	}
	// The order 3x-ui v3.12.0 writes into a client configuration.
	want := "Jc Jmin Jmax S1 S2 S3 S4 H1 H2 H3 H4 I1 HeaderProtectionKey ContentPaddingAddition " +
		"RekeyAfterTime RekeyTimeout RejectAfterTime KeepaliveTimeout MaxHandshakeAttempts RandomTrailers DisableCookies"
	if got := strings.Join(keys, " "); got != want {
		t.Fatalf("order\n got %s\nwant %s", got, want)
	}

	accepts := map[string]map[string]string{
		"single values":            set31(t, "RekeyAfterTime", "120", "RejectAfterTime", "180", "ContentPaddingAddition", "0"),
		"switches off":             set31(t, "RandomTrailers", "off", "DisableCookies", "off"),
		"no header protection":     set31(t, "HeaderProtectionKey", "<delete>", "S3", "<delete>", "S4", "<delete>"),
		"timings only":             with("RekeyTimeout", "5", "KeepaliveTimeout", "10-20"),
		"rekey below default 180":  with("RekeyAfterTime", "100-179"),
		"reject above default":     with("RejectAfterTime", "121-300"),
		"one switch":               with("DisableCookies", "on"),
		"padding with paddings 12": set31(t, "S1", "12", "S2", "12", "S3", "12", "S4", "12"),
	}
	for name, in := range accepts {
		if _, err := validateAmneziaWGParams(in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	out, _ = validateAmneziaWGParams(set31(t, "RandomTrailers", "off", "RekeyTimeout", "05-5"))
	for _, p := range out {
		if p.Key == "RandomTrailers" {
			t.Errorf("RandomTrailers off is written: %v", out)
		}
		if p.Key == "RekeyTimeout" && p.Value != "5" {
			t.Errorf("RekeyTimeout %q, want 5", p.Value)
		}
	}

	zero := base64.StdEncoding.EncodeToString(make([]byte, 32))
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	rejects := map[string]struct {
		in   map[string]string
		want string
	}{
		"key not base64":         {set31(t, "HeaderProtectionKey", "not a key!"), "HeaderProtectionKey must be a base64 32-byte key"},
		"key 16 bytes":           {set31(t, "HeaderProtectionKey", short), "HeaderProtectionKey must be a base64 32-byte key"},
		"key with newline":       {set31(t, "HeaderProtectionKey", testHPK(t)[:20]+"\n"+testHPK(t)[20:]), "HeaderProtectionKey must be"},
		"key empty":              {set31(t, "HeaderProtectionKey", ""), "HeaderProtectionKey must be"},
		"key all zeros":          {set31(t, "HeaderProtectionKey", zero), "must not be all zeros"},
		"key with S4 11":         {set31(t, "S4", "11"), "S4 is 11"},
		"key without S3":         {set31(t, "S3", "<delete>"), "S3 is 0"},
		"key with base paddings": {with("HeaderProtectionKey", testHPK(t)), "S1, S2, S3 and S4 of at least 12"},
		"padding reversed":       {set31(t, "ContentPaddingAddition", "40-12"), "ContentPaddingAddition must be"},
		"padding negative":       {set31(t, "ContentPaddingAddition", "-1"), "ContentPaddingAddition must be"},
		"padding spaces":         {set31(t, "ContentPaddingAddition", "12 - 40"), "ContentPaddingAddition must be"},
		"padding over uint32":    {set31(t, "ContentPaddingAddition", "1-4294967296"), "ContentPaddingAddition must be"},
		"rekey timeout 0":        {set31(t, "RekeyTimeout", "0-5"), "RekeyTimeout must be an integer or a low-high range within 1.."},
		"keepalive 0":            {set31(t, "KeepaliveTimeout", "0"), "KeepaliveTimeout must be"},
		"attempts empty":         {set31(t, "MaxHandshakeAttempts", ""), "MaxHandshakeAttempts must be"},
		"rekey overlaps reject":  {set31(t, "RekeyAfterTime", "110-170"), "largest RekeyAfterTime (170) must be below the smallest RejectAfterTime (170)"},
		"rekey vs default":       {with("RekeyAfterTime", "180"), "below the smallest RejectAfterTime (180)"},
		"reject vs default":      {with("RejectAfterTime", "100-200"), "largest RekeyAfterTime (120)"},
		"switch true":            {set31(t, "RandomTrailers", "true"), "RandomTrailers must be on or off"},
		"switch empty":           {set31(t, "DisableCookies", ""), "DisableCookies must be on or off"},
		"lower-case 3.1 key":     {set31(t, "randomTrailers", "on"), "unsupported parameters [randomTrailers]"},
	}
	for name, c := range rejects {
		out, err := validateAmneziaWGParams(c.in)
		if err == nil {
			t.Errorf("%s: accepted %v", name, out)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q, want %q", name, err, c.want)
		}
	}
}

func TestEngineReport31RoundTrip(t *testing.T) {
	// The full 3.1 set fits the parameter bound and survives storage.
	r := EngineReport{Kind: EngineAmneziaWG, ServerPublicKey: make([]byte, 32), ListenPort: 51820,
		IPv4Subnet: "10.8.1.0/24", Params: set31(t, "I2", "<r 8>", "I3", "<r 8>", "I4", "<r 8>", "I5", "<r 8>")}
	e, err := r.validate()
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Params) != len(engineParamOrder) {
		t.Fatalf("%d params, want every one of %d", len(e.Params), len(engineParamOrder))
	}
	raw := map[string]string{}
	for _, p := range e.Params {
		raw[p.Key] = p.Value
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeEngineParams(b)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back, e.Params) {
		t.Fatalf("round trip\n got %v\nwant %v", back, e.Params)
	}
}

func TestEngineReportValidate(t *testing.T) {
	ok := func() EngineReport {
		return EngineReport{Kind: EngineAmneziaWG, ServerPublicKey: make([]byte, 32), ListenPort: 51820,
			IPv4Subnet: "10.8.1.0/24", Params: maps.Clone(base())}
	}
	r := ok()
	e, err := r.validate()
	if err != nil || e.IPv4Subnet.String() != "10.8.1.0/24" || e.ListenPort != 51820 || len(e.Params) != 9 {
		t.Fatalf("%+v %v", e, err)
	}
	for name, mut := range map[string]func(*EngineReport){
		"kind":          func(r *EngineReport) { r.Kind = "wireguard" },
		"short key":     func(r *EngineReport) { r.ServerPublicKey = make([]byte, 31) },
		"port 0":        func(r *EngineReport) { r.ListenPort = 0 },
		"port too high": func(r *EngineReport) { r.ListenPort = 65536 },
		"no subnet":     func(r *EngineReport) { r.IPv4Subnet = "" },
		"host bits":     func(r *EngineReport) { r.IPv4Subnet = "10.8.1.1/24" },
		"ipv6 subnet":   func(r *EngineReport) { r.IPv4Subnet = "fd00::/64" },
		"bare address":  func(r *EngineReport) { r.IPv4Subnet = "10.8.1.0" },
		"bad params":    func(r *EngineReport) { r.Params["Jc"] = "x" },
		"too many params": func(r *EngineReport) {
			for i := range 40 {
				r.Params[string(rune('a'+i))] = "1"
			}
		},
	} {
		r := ok()
		mut(&r)
		if _, err := r.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
