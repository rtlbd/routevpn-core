package appinfo

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ptr(s string) *string { return &s }

// fieldErrors returns the field names Normalize rejects, in order.
func fieldErrors(t *testing.T, c Content) []string {
	t.Helper()
	_, err := Normalize(c)
	if err == nil {
		return nil
	}
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("Normalize: want *users.ValidationError, got %T %v", err, err)
	}
	out := make([]string, 0, len(ve.Fields))
	for _, f := range ve.Fields {
		if f.Reason == "" {
			t.Errorf("%s: empty reason", f.Field)
		}
		out = append(out, f.Field)
	}
	return out
}

func TestCheckLink(t *testing.T) {
	long := "https://routevpn.example/" + strings.Repeat("a", MaxLinkBytes-len("https://routevpn.example/"))
	label63 := strings.Repeat("a", 63)
	host253 := label63 + "." + label63 + "." + label63 + "." + strings.Repeat("b", 61) // the longest host
	host254 := host253 + "b"                                                           // every label still short enough
	ok := []string{
		"https://routevpn.example",
		"https://routevpn.example/",
		"https://routevpn.example/renew?plan=monthly&ref=app#top",
		"https://sub.routevpn.example:8443/a/b",
		"https://routevpn.example:1/",
		"https://routevpn.example:65535/",
		"https://routevpn.example:/", // an empty port: the default
		"https://[2001:db8::1]/faq",
		"https://[2001:db8::1]:8443/faq",
		"https://[::ffff:192.0.2.1]/",
		"https://192.0.2.1/",
		"https://123.routevpn.example/", // a number, but not the last label
		"https://localhost/",
		"https://my_host.routevpn.example/",
		"https://xn--bcher-kva.example/",                       // an IDN in its ASCII form
		"https://routevpn.example/%E0%A6%B8%E0%A6%BE%E0%A6%B9", // percent-encoded Bengali
		"https://" + label63 + ".example/",                     // the longest label
		"https://" + host253 + "/",
		long, // exactly 2048 bytes
	}
	for _, v := range ok {
		if r := checkLink(v); r != "" {
			t.Errorf("%q rejected: %s", v, r)
		}
	}
	bad := map[string]string{
		"http":               "http://routevpn.example/",
		"upper-case scheme":  "HTTPS://routevpn.example/",
		"no scheme":          "routevpn.example/renew",
		"scheme-relative":    "//routevpn.example/",
		"other scheme":       "javascript:alert(1)",
		"opaque":             "https:routevpn.example",
		"no host":            "https:///renew",
		"port only":          "https://:443/",
		"user":               "https://admin@routevpn.example/",
		"user and password":  "https://admin:secret@routevpn.example/",
		"empty user":         "https://@routevpn.example/",
		"space":              "https://routevpn.example/a b",
		"tab":                "https://routevpn.example/\tx",
		"newline":            "https://routevpn.example/\nx",
		"non-ASCII host":     "https://bücher.example/",
		"non-ASCII path":     "https://routevpn.example/সাহায্য",
		"DEL":                "https://routevpn.example/\x7f",
		"bad port":           "https://routevpn.example:port/",
		"port 0":             "https://routevpn.example:0/",
		"port 65536":         "https://routevpn.example:65536/",
		"port 99999":         "https://routevpn.example:99999/",
		"huge port":          "https://routevpn.example:99999999999999999999/",
		"IPv6 port 0":        "https://[2001:db8::1]:0/",
		"second colon":       "https://routevpn.example:443:/",
		"backslash in path":  "https://routevpn.example/a\\b",
		"backslash in query": "https://routevpn.example/?a=\\",
		"backslash in host":  "https://routevpn.example\\.evil.example/",
		"empty label":        "https://a..routevpn.example/",
		"leading dot":        "https://.routevpn.example/",
		"trailing dot":       "https://routevpn.example./",
		"label too long":     "https://" + label63 + "a.example/",
		"host too long":      "https://" + host254 + "/",
		"punctuation host":   "https://a!b.example/",
		"quote in host":      "https://a\"b.example/",
		"encoded host":       "https://b%C3%BCcher.example/",
		"encoded % in host":  "https://a%25b.example/",
		"not IPv6":           "https://[v1.x]/",
		"bad IPv6":           "https://[zzz]/",
		"IPv4 in brackets":   "https://[192.0.2.1]/",
		"IPv6 zone":          "https://[fe80::1%25en0]/",
		"five numbers":       "https://192.0.2.1.5/",
		"bad IPv4":           "https://999.0.2.1/",
		"IPv4 leading zero":  "https://192.0.2.01/",
		"numeric last label": "https://routevpn.123/",
		"hex last label":     "https://routevpn.0x1f/",
		"too long":           long + "a",
	}
	for name, v := range bad {
		if checkLink(v) == "" {
			t.Errorf("%s: %q accepted", name, v)
		}
	}
}

// The Android app applies the same rules (docs/modules/app-info.md#validation).
// Its LinkRuleTest (routevpn-android, ui/src/test/java/org/amnezia/awg/appinfo/)
// copies the vectors of TestCheckLink; the tests below hold the other link
// and text cases of LinkRuleTest and AppInfoParserTest, with the app's
// expected results. A case added on either side belongs on both.

// checkLinks fails for every link of ok that checkLink refuses and every
// link of bad that it accepts.
func checkLinks(t *testing.T, ok, bad []string) {
	t.Helper()
	for _, v := range ok {
		if r := checkLink(v); r != "" {
			t.Errorf("%q rejected: %s", v, r)
		}
	}
	for _, v := range bad {
		if checkLink(v) == "" {
			t.Errorf("%q accepted", v)
		}
	}
}

// LinkRuleTest.percentEscapesAreCheckedInThePathAndFragmentOnly: url.Parse
// checks the escapes of the path and the fragment, not of the query.
func TestCheckLinkPercentEscapes(t *testing.T) {
	checkLinks(t,
		[]string{"https://example.com/%2F%41", "https://example.com/?q=%zz", "https://example.com/?q=%", "https://example.com/#a%20b"},
		[]string{"https://example.com/%zz", "https://example.com/a%", "https://example.com/a%4", "https://example.com/#%zz"},
	)
}

// LinkRuleTest.theFirstHashAndQuestionMarkSplitTheLink.
func TestCheckLinkQueryAndFragment(t *testing.T) {
	checkLinks(t,
		[]string{
			"https://example.com?q=1", "https://example.com#top", "https://example.com/?", "https://example.com/#",
			"https://example.com?q=a/b@c", "https://example.com#a/b@c?d", "https://example.com/u/@name", "https://example.com/a:b",
		},
		[]string{"https://?q=1", "https://#top", "https://a@example.com?q=1"},
	)
}

// LinkRuleTest.ipv6FollowsNetipParseAddr.
func TestCheckLinkIPv6(t *testing.T) {
	wrap := func(hosts []string) []string {
		out := make([]string, 0, len(hosts))
		for _, h := range hosts {
			out = append(out, "https://"+h+"/")
		}
		return out
	}
	checkLinks(t,
		wrap([]string{
			"[::]", "[::1]", "[1::]", "[1:2:3:4:5:6:7:8]", "[1:2:3:4:5:6:7::]", "[::2:3:4:5:6:7:8]", "[FFFF::abcd]",
			"[0000:0:00:000::1]", "[1:2:3:4:5:6:1.2.3.4]", "[::1.2.3.4]", "[1::1.2.3.4]", "[::1]:", "[::1]:443",
		}),
		wrap([]string{
			"[]", "[:]", "[:::]", "[1:2:3:4:5:6:7:8:9]", "[1:2:3:4:5:6:7]", "[1::2::3]", "[12345::]", "[1:2:3:4:5:6:7:8::]",
			"[::1:2:3:4:5:6:7:8]", "[1:2:3:4:5:1.2.3.4]", "[::1.2.3]", "[::01.2.3.4]", "[::1.2.3.256]", "[1:]", "[:1]",
			"[::1]x", "[::1]:x", "[::1]]", "[[::1]", "[::1", "[::g]", "[::1%en0]", "[::1]:65536",
		}),
	)
}

// LinkRuleTest.hostsFollowTheCoresLabelRule: a last label that only
// starts like a number is a name ("-4", "x1"); "0x" always counts as one.
func TestCheckLinkHostLabels(t *testing.T) {
	var ok, bad []string
	for _, h := range []string{"a", "A-B_c.example", "0x.example", "1.2.3.4", "255.255.255.255", "0.0.0.0", "x1", "a.b.c.d", "1.2.3.-4"} {
		ok = append(ok, "https://"+h+"/")
	}
	for _, h := range []string{"1", "0x", "0X1", "1.2.3", "1.2.3.4.", "256.1.1.1", "a.1", "a~b", "a+b", "a[b", "a]b"} {
		bad = append(bad, "https://"+h+"/")
	}
	checkLinks(t, ok, bad)
}

// The link cases of AppInfoParserTest (trimming is in TestNormalizeTrimming).
// Its lone UTF-16 surrogate (U+D800) has no Go string literal; its UTF-8
// form, which is invalid UTF-8, stands in for it.
func TestCheckLinkAppParserCases(t *testing.T) {
	base := "https://example.com/"
	exact := base + strings.Repeat("a", MaxLinkBytes-len(base))
	// A Bengali path is sent percent-encoded ("ব" is %E0%A6%AC).
	encoded := base + strings.Repeat("%E0%A6%AC", 225) + "aaa"
	if len(exact) != MaxLinkBytes || len(encoded) != MaxLinkBytes {
		t.Fatalf("lengths %d and %d, want %d", len(exact), len(encoded), MaxLinkBytes)
	}
	checkLinks(t,
		[]string{
			"https://example.com/renew", "https://example.com/a?b=c#d", "https://192.0.2.1:8443/x",
			"https://example.com/u/@name", // an @ in the path is not user info
			exact, encoded, "https://example.com/%E0%A6%AC",
		},
		[]string{
			// only https
			"http://example.com/renew", "ftp://example.com/file", "javascript:alert(1)",
			"intent://example.com#Intent;scheme=https;end", "example.com/renew", "//example.com/renew",
			// a host and the plain form
			"https://", "https:///path", "https:example.com", `https:\\example.com`, `https://example.com\@evil.example`,
			"https://exa mple.com/", "https://example.com/a b", "https://example.com/\x00", "https://example.com/\xed\xa0\x80",
			// user info
			"https://user@example.com/", "https://user:secret@example.com/", "https://:secret@example.com/", "https://@example.com/",
			// 2049 bytes
			exact + "a", encoded + "a",
			// linksAreJudgedAsTheCoreJudgesThem
			"https://example.com/বাংলা", "HTTPS://example.com/", "https://example.com/%zz", `https://example.com/a\b`,
			"https://example.com:65536/", "https://a..example.com/",
		},
	)
}

func TestCheckText(t *testing.T) {
	bengali := "যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"
	// "র\u200d্যাব": RA, ZWJ, VIRAMA, YA (the ya-phala form needs the joiner);
	// "ক্\u200cষ": KA, VIRAMA, ZWNJ, SSA (keeps the conjunct apart).
	withZWJ := "র\u200d্যাব"
	withZWNJ := "ক্\u200cষ"
	ok := []string{
		"Fast and private internet, wherever you are",
		bengali, withZWJ, withZWNJ,
		"Route Technologies",
		"🔒 Private — “quoted” – ±1",
		strings.Repeat("ক", MaxTaglineChars), // 160 code points, 480 bytes
	}
	for _, v := range ok {
		if r := checkText(v, MaxTaglineChars); r != "" {
			t.Errorf("%q rejected: %s", v, r)
		}
	}
	bad := map[string]string{
		"161 code points":   strings.Repeat("ক", MaxTaglineChars+1),
		"newline":           "two\nlines",
		"carriage return":   "two\rlines",
		"next line":         "two\u0085lines",
		"line separator":    "two\u2028lines",
		"paragraph sep":     "two\u2029lines",
		"tab":               "a\tb",
		"NUL":               "a\x00b",
		"escape":            "a\x1b[31mred",
		"DEL":               "a\x7fb",
		"C1 control":        "a\u009bb",
		"zero-width space":  "a\u200bb",
		"right-to-left ovr": "a\u202eb",
		"left-to-right mrk": "a\u200eb",
		"byte order mark":   "a\ufeffb",
		"soft hyphen":       "a\u00adb",
		"invalid UTF-8":     "a\xffb",
	}
	for name, v := range bad {
		if checkText(v, MaxTaglineChars) == "" {
			t.Errorf("%s: %q accepted", name, v)
		}
	}
	// The company name has its own limit.
	if checkText(strings.Repeat("x", MaxCompanyChars), MaxCompanyChars) != "" ||
		checkText(strings.Repeat("x", MaxCompanyChars+1), MaxCompanyChars) == "" {
		t.Error("company limit is not 100 code points")
	}
}

// The text cases of AppInfoParserTest. Its lone UTF-16 surrogates (U+D800,
// U+DC00) have no Go string literal; their UTF-8 forms, which are invalid
// UTF-8, stand in for them.
func TestCheckTextAppParserCases(t *testing.T) {
	withZWJ := "র\u200d্যাব" // 6 code points
	withZWNJ := "ক্\u200cষ"
	taglineOK := []string{
		withZWJ, withZWNJ,
		strings.Repeat("ক", MaxTaglineChars-6) + withZWJ, // 160 code points, ending in a joined cluster
		strings.Repeat("😀", MaxTaglineChars),             // 160 code points, 320 UTF-16 units
		strings.Repeat("ট", MaxCompanyChars+1),           // too long for the company, fine as a tagline
	}
	for _, v := range taglineOK {
		if r := checkText(v, MaxTaglineChars); r != "" {
			t.Errorf("tagline %q rejected: %s", v, r)
		}
	}
	for _, v := range []string{withZWNJ + " টেকনোলজিস", strings.Repeat("ট", MaxCompanyChars)} {
		if r := checkText(v, MaxCompanyChars); r != "" {
			t.Errorf("company %q rejected: %s", v, r)
		}
	}
	if checkText(strings.Repeat("ক", MaxTaglineChars-6)+withZWJ+"ক", MaxTaglineChars) == "" ||
		checkText(strings.Repeat("😀", MaxTaglineChars+1), MaxTaglineChars) == "" {
		t.Error("a tagline of 161 code points accepted")
	}
	if checkText(strings.Repeat("ট", MaxCompanyChars+1), MaxCompanyChars) == "" {
		t.Error("a company of 101 code points accepted")
	}
	// lineBreaksAndControlCharactersAreRefused, for both limits.
	bad := []string{
		"line\nbreak", "line\rbreak", "line\u2028break", "line\u2029break", "next\u0085line",
		"tab\there", "nul\x00", "bell\a", "del\x7f",
		"bidi \u202eoverride", "isolate \u2066x\u2069", "bom\ufeff", "soft\u00adhyphen", "zero\u200bwidth",
		"lone \xed\xa0\x80 surrogate", "lone \xed\xb0\x80 low",
	}
	for _, v := range bad {
		if checkText(v, MaxTaglineChars) == "" || checkText(v, MaxCompanyChars) == "" {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestNormalize(t *testing.T) {
	in := Content{
		Links: Links{
			Renew:   ptr("  https://routevpn.example/renew \n"),
			Support: ptr(""),
			FAQ:     ptr("   "),
			Privacy: nil,
			Terms:   ptr("https://routevpn.example/terms"),
		},
		About: About{
			Tagline: Tagline{EN: ptr(" Fast "), BN: ptr("\tদ্রুত ও নিরাপদ\u00a0")},
			Company: ptr("Route Technologies"),
		},
	}
	out, err := Normalize(in)
	if err != nil {
		t.Fatal(err)
	}
	if *out.Links.Renew != "https://routevpn.example/renew" || out.Links.Support != nil || out.Links.FAQ != nil ||
		out.Links.Privacy != nil || *out.Links.Terms != "https://routevpn.example/terms" || out.Links.Website != nil {
		t.Fatalf("links: %+v", out.Links)
	}
	if *out.About.Tagline.EN != "Fast" || *out.About.Tagline.BN != "দ্রুত ও নিরাপদ" || *out.About.Company != "Route Technologies" {
		t.Fatalf("about: %q %q %q", *out.About.Tagline.EN, *out.About.Tagline.BN, *out.About.Company)
	}
	// The input is not changed.
	if *in.Links.Renew != "  https://routevpn.example/renew \n" || in.Links.Support == nil {
		t.Fatal("Normalize changed its input")
	}
	// Surrounding spaces do not count towards the limit.
	if got := fieldErrors(t, Content{About: About{Tagline: Tagline{EN: ptr("  " + strings.Repeat("a", MaxTaglineChars) + "  ")}}}); got != nil {
		t.Fatalf("trimmed 160 characters: %v", got)
	}

	// Every invalid field is reported, by its API name, in API order.
	got := fieldErrors(t, Content{
		Links: Links{
			Renew: ptr("http://routevpn.example/"), Support: ptr("https://u:p@routevpn.example/"), FAQ: ptr("ftp://x"),
			Privacy: ptr("https://routevpn.example/" + strings.Repeat("a", MaxLinkBytes)), Terms: ptr("not a url"), Website: ptr("https://"),
		},
		About: About{
			Tagline: Tagline{EN: ptr("one\ntwo"), BN: ptr(strings.Repeat("ক", MaxTaglineChars+1))},
			Company: ptr(strings.Repeat("x", MaxCompanyChars+1)),
		},
	})
	want := []string{"links.renew", "links.support", "links.faq", "links.privacy", "links.terms", "links.website",
		"about.tagline.en", "about.tagline.bn", "about.company"}
	if !slices.Equal(got, want) {
		t.Fatalf("fields: %v, want %v", got, want)
	}
}

// AppInfoParserTest's trimming cases (trimmingIsGosStringsTrimSpace,
// textsAreTrimmedAndEmptyMeansUnset, emptyLinksAreUnset and the trimmed
// links): strings.TrimSpace strips Unicode white space (U+0085, U+00A0,
// U+3000) but not U+001C to U+001F, which then fail as control characters.
func TestNormalizeTrimming(t *testing.T) {
	exact := "https://example.com/" + strings.Repeat("a", MaxLinkBytes-len("https://example.com/"))
	out, err := Normalize(Content{
		Links: Links{
			Renew:   ptr("  https://example.com/a?b=c#d \t"),
			Support: ptr("\u0085https://example.com/\u00a0"),
			FAQ:     ptr(""),
			Privacy: ptr("   "),
			Terms:   nil,
			Website: ptr("  " + exact + "  "), // trimmed before counting
		},
		About: About{
			Tagline: Tagline{EN: ptr("\u3000Fast\u0085"), BN: ptr(" \t ")},
			Company: ptr("  Route Technologies \n"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if *out.Links.Renew != "https://example.com/a?b=c#d" || *out.Links.Support != "https://example.com/" ||
		out.Links.FAQ != nil || out.Links.Privacy != nil || out.Links.Terms != nil || *out.Links.Website != exact {
		t.Fatalf("links: %+v", out.Links)
	}
	if *out.About.Tagline.EN != "Fast" || out.About.Tagline.BN != nil || *out.About.Company != "Route Technologies" {
		t.Fatalf("about: %+v", out.About)
	}

	got := fieldErrors(t, Content{
		Links: Links{Renew: ptr("https://example.com/\u001f")},
		About: About{Tagline: Tagline{EN: ptr("Fast\u001f")}, Company: ptr("\u001cRoute")},
	})
	if !slices.Equal(got, []string{"links.renew", "about.tagline.en", "about.company"}) {
		t.Fatalf("U+001C to U+001F: %v", got)
	}
}

func TestChangedFields(t *testing.T) {
	a := Content{Links: Links{Renew: ptr("https://a.example/")}, About: About{Company: ptr("Route Technologies")}}
	if got := changedFields(a, a); got != nil {
		t.Fatalf("same content: %v", got)
	}
	b := a
	b.Links.Renew = ptr("https://a.example/") // equal value, other pointer
	if got := changedFields(a, b); got != nil {
		t.Fatalf("equal values: %v", got)
	}
	b.Links.Renew = nil
	b.Links.Privacy = ptr("https://a.example/privacy")
	b.About.Tagline.BN = ptr("দ্রুত")
	if got := changedFields(a, b); !slices.Equal(got, []string{"links.renew", "links.privacy", "about.tagline.bn"}) {
		t.Fatalf("changed: %v", got)
	}
}

// TestPermissionsAreCatalogued: the module's permissions are the
// catalogue's (seeded by migration 00037).
func TestPermissionsAreCatalogued(t *testing.T) {
	if PermRead != admin.PermAppRead || PermWrite != admin.PermAppWrite || !admin.Known(PermRead) || !admin.Known(PermWrite) {
		t.Fatal("app:read and app:write must be in the admin catalogue")
	}
}
