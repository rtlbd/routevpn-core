package appinfo

import (
	"slices"
	"strings"
	"time"

	"github.com/rtlbd/routevpn-core/internal/users"
)

// Limits of the texts of a notice and a banner, in Unicode code points
// (mirrored by CHECK constraints in migrations 00071 and 00072). They keep
// them to the space the app has for them.
const (
	MaxNoticeChars      = 60
	MaxBannerTitleChars = 30
	MaxBannerTextChars  = 60
)

// Styles and icons of a banner. The app draws them itself: no picture is
// ever downloaded. It shows a style it does not know as StyleNews and an
// icon it does not know as none, so more can be added.
const (
	StyleOffer = "offer" // green
	StyleNews  = "news"  // blue

	IconTag  = "tag"
	IconMoon = "moon"
	IconFlag = "flag" // of Banner.Country
)

var (
	bannerStyles = []string{StyleOffer, StyleNews}
	bannerIcons  = []string{IconTag, IconMoon, IconFlag}
)

// Text is a one-line text per language the apps ship. The app shows the
// other language when its own is not set.
type Text struct {
	EN *string `json:"en"`
	BN *string `json:"bn"`
}

func (t Text) empty() bool { return t.EN == nil && t.BN == nil }

func (t Text) equal(o Text) bool { return equal(t.EN, o.EN) && equal(t.BN, o.BN) }

// Notice is one line at the top of the login screen (maintenance, an
// outage).
type Notice struct {
	Text Text
	// URL is what a tap opens; nil for nothing.
	URL *string
	// EndsAt is from when the notice is no longer shown; nil for no end.
	EndsAt *time.Time
}

// Banner is a card on the login screen or the main screen (an offer, news).
type Banner struct {
	Style string
	// Icon is nil for none. Country (ISO 3166-1 alpha-2) is set exactly
	// when Icon is IconFlag.
	Icon    *string
	Country *string
	Title   Text
	Text    Text
	URL     *string
	EndsAt  *time.Time
}

// Login is what the login screen shows besides the form; nil for nothing.
type Login struct {
	Notice *Notice
	Banner *Banner
}

// At returns l without what has ended at now.
func (l Login) At(now time.Time) Login {
	if l.Notice != nil && ended(l.Notice.EndsAt, now) {
		l.Notice = nil
	}
	l.Banner = l.Banner.at(now)
	return l
}

// at returns b, or nil if it has ended at now.
func (b *Banner) at(now time.Time) *Banner {
	if b != nil && ended(b.EndsAt, now) {
		return nil
	}
	return b
}

func ended(at *time.Time, now time.Time) bool { return at != nil && !now.Before(*at) }

// changed lists the API names of the parts that differ between l and o.
func (l Login) changed(o Login) []string {
	var out []string
	if !l.Notice.equal(o.Notice) {
		out = append(out, "login.notice")
	}
	if !l.Banner.equal(o.Banner) {
		out = append(out, "login.banner")
	}
	return out
}

func (n *Notice) equal(o *Notice) bool {
	if n == nil || o == nil {
		return n == o
	}
	return n.Text.equal(o.Text) && equal(n.URL, o.URL) && equalTime(n.EndsAt, o.EndsAt)
}

func (b *Banner) equal(o *Banner) bool {
	if b == nil || o == nil {
		return b == o
	}
	return b.Style == o.Style && equal(b.Icon, o.Icon) && equal(b.Country, o.Country) &&
		b.Title.equal(o.Title) && b.Text.equal(o.Text) && equal(b.URL, o.URL) && equalTime(b.EndsAt, o.EndsAt)
}

func equalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// NormalizeLogin returns l in canonical form, or a *users.ValidationError
// with one entry per invalid field ("login.banner.title.bn"). Links and
// texts follow the rules of Normalize; besides:
//   - a notice has its text, and a banner its title, in at least one
//     language ("login.notice.text", "login.banner.title");
//   - a banner's style and icon are ones the app draws, and its country is
//     two letters (upper-cased), given exactly when the icon is a flag;
//   - an end is kept to the second. One in the past is accepted: what has
//     ended stays editable, and is not served.
func NormalizeLogin(l Login) (Login, error) {
	var c checker
	out := Login{}
	if n := l.Notice; n != nil {
		out.Notice = &Notice{
			Text:   c.text("login.notice.text", n.Text, MaxNoticeChars, true),
			URL:    c.value("login.notice.url", n.URL, checkLink),
			EndsAt: toSecond(n.EndsAt),
		}
	}
	out.Banner = c.banner("login.banner", l.Banner)
	if len(c.errs) > 0 {
		return Login{}, &users.ValidationError{Fields: c.errs}
	}
	return out, nil
}

// checker collects the errors of NormalizeLogin and NormalizeHome.
type checker struct{ errs []users.FieldError }

func (c *checker) fail(field, reason string) {
	c.errs = append(c.errs, users.FieldError{Field: field, Reason: reason})
}

func (c *checker) failed(field string) bool {
	return slices.ContainsFunc(c.errs, func(e users.FieldError) bool { return e.Field == field })
}

// value returns v trimmed (nil when empty) and records why check refuses it.
func (c *checker) value(field string, v *string, check func(string) string) *string {
	if v == nil {
		return nil
	}
	s := strings.TrimSpace(*v)
	if s == "" {
		return nil
	}
	if reason := check(s); reason != "" {
		c.fail(field, reason)
	}
	return &s
}

func (c *checker) text(field string, t Text, maxChars int, required bool) Text {
	check := func(v string) string { return checkText(v, maxChars) }
	out := Text{EN: c.value(field+".en", t.EN, check), BN: c.value(field+".bn", t.BN, check)}
	if required && out.empty() {
		c.fail(field, "is required in at least one language")
	}
	return out
}

// banner returns b in canonical form (nil for none); field is its API name.
func (c *checker) banner(field string, b *Banner) *Banner {
	if b == nil {
		return nil
	}
	out := &Banner{
		Style:   b.Style,
		Icon:    c.value(field+".icon", b.Icon, oneOf(bannerIcons)),
		Country: c.value(field+".country_code", b.Country, checkCountry),
		Title:   c.text(field+".title", b.Title, MaxBannerTitleChars, true),
		Text:    c.text(field+".text", b.Text, MaxBannerTextChars, false),
		URL:     c.value(field+".url", b.URL, checkLink),
		EndsAt:  toSecond(b.EndsAt),
	}
	if reason := oneOf(bannerStyles)(b.Style); reason != "" {
		c.fail(field+".style", reason)
	}
	if out.Country != nil {
		upper := strings.ToUpper(*out.Country)
		out.Country = &upper
	}
	if !c.failed(field+".icon") && !c.failed(field+".country_code") {
		switch flag := out.Icon != nil && *out.Icon == IconFlag; {
		case flag && out.Country == nil:
			c.fail(field+".country_code", "is required when the icon is a flag")
		case !flag && out.Country != nil:
			c.fail(field+".country_code", "is only for the flag icon")
		}
	}
	return out
}

func oneOf(allowed []string) func(string) string {
	return func(v string) string {
		if slices.Contains(allowed, v) {
			return ""
		}
		return "must be one of: " + strings.Join(allowed, ", ")
	}
}

func checkCountry(v string) string {
	if len(v) == 2 && isLetter(v[0]) && isLetter(v[1]) {
		return ""
	}
	return "must be a two-letter country code such as 'BD'"
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

func toSecond(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	s := t.UTC().Truncate(time.Second)
	return &s
}
