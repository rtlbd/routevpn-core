package nodes

import (
	"maps"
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
}

func TestValidateAmneziaWGParamsRejects(t *testing.T) {
	cases := map[string]struct {
		in   map[string]string
		want string
	}{
		"missing Jc":           {with("Jc", "<delete>"), "Jc is required"},
		"missing S2":           {with("S2", "<delete>"), "S2 is required"},
		"3.1 field":            {with("headerProtectionKey", "x"), "unsupported parameters [headerProtectionKey]"},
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
