package appinfo

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rtlbd/routevpn-core/internal/users"
)

// The Android app checks what it is served with its own implementation of
// the same rules (docs/modules/app-info.md#validation); validate_test.go
// holds the cases of the app's tests. Everything Normalize accepts must
// pass the app's checks, or the app hides a value the Core reports as
// saved: the Core's rules may be stricter than the app's, never more
// lenient. Change both together.

type kind int

const (
	kindLink kind = iota
	kindTagline
	kindCompany
)

// field is one value of Content and its API name.
type field struct {
	name  string
	kind  kind
	value **string
}

// fields lists every link and text of c, in API order. The notice and the
// banners have their own rules (NormalizeLogin, NormalizeHome).
func (c *Content) fields() []field {
	return []field{
		{"links.renew", kindLink, &c.Links.Renew},
		{"links.support", kindLink, &c.Links.Support},
		{"links.faq", kindLink, &c.Links.FAQ},
		{"links.privacy", kindLink, &c.Links.Privacy},
		{"links.terms", kindLink, &c.Links.Terms},
		{"links.website", kindLink, &c.Links.Website},
		{"about.tagline.en", kindTagline, &c.About.Tagline.EN},
		{"about.tagline.bn", kindTagline, &c.About.Tagline.BN},
		{"about.company", kindCompany, &c.About.Company},
	}
}

// Normalize returns c in canonical form, or a *users.ValidationError with
// one entry per invalid field ("links.privacy", "about.tagline.bn").
// Every value is trimmed; an empty one becomes nil (not set). Then:
//   - a link is an absolute https:// URL without a user name or password,
//     in printable ASCII without a backslash (RFC 3986: other characters
//     are percent-encoded), at most MaxLinkBytes bytes; its host is a
//     domain name (an internationalised one in its xn-- form) or an IP
//     address, and its port, if any, is from 1 to 65535;
//   - a text is valid UTF-8 on one line, without control or format
//     characters (Unicode categories Cc, Cf, Zl, Zp) except the zero-width
//     non-joiner and joiner (U+200C, U+200D) that Bengali needs, at most
//     MaxTaglineChars or MaxCompanyChars code points;
//   - the notice and the banners follow NormalizeLogin and NormalizeHome.
//
// The handler calls it to report every field at once; the service calls
// it again before saving.
func Normalize(c Content) (Content, error) {
	out := c
	var errs []users.FieldError
	for _, f := range out.fields() {
		if *f.value == nil {
			continue
		}
		v := strings.TrimSpace(**f.value)
		if v == "" {
			*f.value = nil
			continue
		}
		var reason string
		switch f.kind {
		case kindLink:
			reason = checkLink(v)
		case kindTagline:
			reason = checkText(v, MaxTaglineChars)
		case kindCompany:
			reason = checkText(v, MaxCompanyChars)
		}
		if reason != "" {
			errs = append(errs, users.FieldError{Field: f.name, Reason: reason})
			continue
		}
		*f.value = &v
	}
	var loginErr, homeErr error
	out.Login, loginErr = NormalizeLogin(c.Login)
	out.Home, homeErr = NormalizeHome(c.Home)
	for _, err := range []error{loginErr, homeErr} {
		if err == nil {
			continue
		}
		var ve *users.ValidationError
		if !errors.As(err, &ve) {
			return Content{}, err
		}
		errs = append(errs, ve.Fields...)
	}
	if len(errs) > 0 {
		return Content{}, &users.ValidationError{Fields: errs}
	}
	return out, nil
}

// Host name limits (RFC 1035): a longer name or label cannot be resolved,
// and the app refuses it too.
const (
	maxHostBytes  = 253
	maxLabelBytes = 63
)

// checkLink returns why v is not an acceptable link, or "".
func checkLink(v string) string {
	if len(v) > MaxLinkBytes {
		return fmt.Sprintf("must be at most %d bytes", MaxLinkBytes)
	}
	for i := 0; i < len(v); i++ {
		switch {
		case v[i] < 0x21 || v[i] > 0x7e:
			return "must be printable ASCII without spaces: percent-encode other characters"
		case v[i] == '\\':
			// Browsers read it as "/", other URL parsers and the app refuse it.
			return "must not contain a backslash"
		}
	}
	if !strings.HasPrefix(v, "https://") {
		return "must be an https:// URL"
	}
	u, err := url.Parse(v)
	switch {
	case err != nil || u.Scheme != "https" || u.Opaque != "" || u.Hostname() == "":
		return "must be an absolute https:// URL with a host"
	case u.User != nil:
		return "must not contain a user name or password"
	case !validHost(u):
		return "the host must be a domain name (labels of letters, digits, - and _; an internationalised name in its xn-- form) or an IP address"
	case !validPort(u.Port()):
		return "the port must be a number from 1 to 65535"
	}
	return ""
}

// validHost reports whether the host of u is an IPv6 address in brackets
// (without a zone), an IPv4 address (a.b.c.d), or a name of dot-separated
// labels of 1 to maxLabelBytes ASCII letters, digits, '-' and '_', at most
// maxHostBytes bytes in all, whose last label is not a number. url.Parse
// alone accepts more: "[v1.x]", "a..b", "a!b", a percent-encoded host
// ("b%C3%BCcher", which would also let a look-alike host through), a
// second colon ("host:443:"), or "1.2.3.4.5", which browsers refuse (a
// host whose last label is a number must be an IPv4 address).
func validHost(u *url.URL) bool {
	h := u.Hostname()
	if strings.HasPrefix(u.Host, "[") {
		a, err := netip.ParseAddr(h)
		return err == nil && a.Is6() && a.Zone() == ""
	}
	if len(h) > maxHostBytes {
		return false
	}
	last := ""
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > maxLabelBytes {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
		last = label
	}
	if isNumber(last) {
		a, err := netip.ParseAddr(h)
		return err == nil && a.Is4()
	}
	return true
}

// isNumber reports whether a host label reads as a number to a browser
// (WHATWG URL: decimal digits, or 0x and hexadecimal digits); a label
// that only starts with 0x counts too, to keep the rule simple.
func isNumber(label string) bool {
	if strings.HasPrefix(label, "0x") || strings.HasPrefix(label, "0X") {
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return label != ""
}

// validPort reports whether p, the port of a URL, is empty (none, or
// "host:" for the default) or a number from 1 to 65535 (url.Parse accepts
// any digits: "0", "99999").
func validPort(p string) bool {
	if p == "" {
		return true
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

const (
	zwnj = '\u200c' // zero-width non-joiner
	zwj  = '\u200d' // zero-width joiner
)

// checkText returns why v is not an acceptable one-line text of at most
// maxChars code points, or "".
func checkText(v string, maxChars int) string {
	if !utf8.ValidString(v) {
		return "must be valid UTF-8"
	}
	n := 0
	for _, r := range v {
		n++
		switch {
		case r == zwnj || r == zwj:
		case r == '\n' || r == '\r' || r == '\u0085' || unicode.In(r, unicode.Zl, unicode.Zp):
			return "must be one line"
		case unicode.In(r, unicode.Cc, unicode.Cf):
			return "must not contain control or format characters"
		}
	}
	if n > maxChars {
		return fmt.Sprintf("must be at most %d characters", maxChars)
	}
	return ""
}

// changedFields lists the API names of the values that differ between a
// and b, in API order; the notice and the banners count as one each.
func changedFields(a, b Content) []string {
	fa, fb := a.fields(), b.fields()
	var out []string
	for i := range fa {
		if !equal(*fa[i].value, *fb[i].value) {
			out = append(out, fa[i].name)
		}
	}
	out = append(out, a.Login.changed(b.Login)...)
	return append(out, a.Home.changed(b.Home)...)
}

func equal(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
