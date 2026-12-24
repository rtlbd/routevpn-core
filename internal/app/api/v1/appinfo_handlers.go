package v1

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// The links and texts the mobile apps show (ADR-0038), the notice and
// banner on their login screen (ADR-0050) and the banner on their main
// screen (ADR-0051): served by
// GET /api/v1/app/config, changed by the admin endpoints below. The
// service checks app:read and app:write as well as the route table.

type appLinksView struct {
	Renew   *string `json:"renew"`
	Support *string `json:"support"`
	FAQ     *string `json:"faq"`
	Privacy *string `json:"privacy"`
	Terms   *string `json:"terms"`
	Website *string `json:"website"`
}

type appTaglineView struct {
	EN *string `json:"en"`
	BN *string `json:"bn"`
}

type appAboutView struct {
	Tagline appTaglineView `json:"tagline"`
	Company *string        `json:"company"`
}

type appTextView struct {
	EN *string `json:"en"`
	BN *string `json:"bn"`
}

type appNoticeView struct {
	Text   appTextView `json:"text"`
	URL    *string     `json:"url"`
	EndsAt *time.Time  `json:"ends_at"`
}

type appBannerView struct {
	Style       string      `json:"style"`
	Icon        *string     `json:"icon"`
	CountryCode *string     `json:"country_code"`
	Title       appTextView `json:"title"`
	Text        appTextView `json:"text"`
	URL         *string     `json:"url"`
	EndsAt      *time.Time  `json:"ends_at"`
}

// appLoginView is what the login screen shows besides the form (ADR-0050);
// null for no notice or no banner.
type appLoginView struct {
	Notice *appNoticeView `json:"notice"`
	Banner *appBannerView `json:"banner"`
}

// appHomeView is what the main (VPN) screen shows besides the connection
// (ADR-0051); null for no banner.
type appHomeView struct {
	Banner *appBannerView `json:"banner"`
}

type appInfoView struct {
	Links      appLinksView `json:"links"`
	About      appAboutView `json:"about"`
	Login      appLoginView `json:"login"`
	Home       appHomeView  `json:"home"`
	Generation int64        `json:"generation"`
	UpdatedAt  *time.Time   `json:"updated_at"`
	UpdatedBy  *uuid.UUID   `json:"updated_by"`
}

// appContentViews renders c; nil renders every value as null.
func appContentViews(c *appinfo.Content) (appLinksView, appAboutView) {
	if c == nil {
		return appLinksView{}, appAboutView{}
	}
	l, a := c.Links, c.About
	return appLinksView{Renew: l.Renew, Support: l.Support, FAQ: l.FAQ, Privacy: l.Privacy, Terms: l.Terms, Website: l.Website},
		appAboutView{Tagline: appTaglineView{EN: a.Tagline.EN, BN: a.Tagline.BN}, Company: a.Company}
}

func newAppLoginView(l appinfo.Login) appLoginView {
	var v appLoginView
	if n := l.Notice; n != nil {
		v.Notice = &appNoticeView{Text: appTextView(n.Text), URL: n.URL, EndsAt: utc(n.EndsAt)}
	}
	v.Banner = newAppBannerView(l.Banner)
	return v
}

func newAppHomeView(h appinfo.Home) appHomeView {
	return appHomeView{Banner: newAppBannerView(h.Banner)}
}

func newAppBannerView(b *appinfo.Banner) *appBannerView {
	if b == nil {
		return nil
	}
	return &appBannerView{Style: b.Style, Icon: b.Icon, CountryCode: b.Country,
		Title: appTextView(b.Title), Text: appTextView(b.Text), URL: b.URL, EndsAt: utc(b.EndsAt)}
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func newAppInfoView(r *appinfo.Record) appInfoView {
	v := appInfoView{Generation: r.Generation, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy}
	v.Links, v.About = appContentViews(&r.Content)
	v.Login, v.Home = newAppLoginView(r.Login), newAppHomeView(r.Home)
	return v
}

// appInfoInput is the PUT body. Every member must be present (null when
// not set): json.RawMessage tells a missing member (nil) from null. Login
// and Home may be missing: the stored notice and banners then stay (they
// were added after v1 was in use, ADR-0050 and ADR-0051).
type appInfoInput struct {
	BaseGeneration *int64 `json:"base_generation"`
	Links          *struct {
		Renew   json.RawMessage `json:"renew"`
		Support json.RawMessage `json:"support"`
		FAQ     json.RawMessage `json:"faq"`
		Privacy json.RawMessage `json:"privacy"`
		Terms   json.RawMessage `json:"terms"`
		Website json.RawMessage `json:"website"`
	} `json:"links"`
	About *struct {
		Tagline *struct {
			EN json.RawMessage `json:"en"`
			BN json.RawMessage `json:"bn"`
		} `json:"tagline"`
		Company json.RawMessage `json:"company"`
	} `json:"about"`
	Login json.RawMessage `json:"login"`
	Home  json.RawMessage `json:"home"`
}

type appTextInput struct {
	EN *string `json:"en"`
	BN *string `json:"bn"`
}

type appNoticeInput struct {
	Text   appTextInput `json:"text"`
	URL    *string      `json:"url"`
	EndsAt *time.Time   `json:"ends_at"`
}

type appBannerInput struct {
	Style       string       `json:"style"`
	Icon        *string      `json:"icon"`
	CountryCode *string      `json:"country_code"`
	Title       appTextInput `json:"title"`
	Text        appTextInput `json:"text"`
	URL         *string      `json:"url"`
	EndsAt      *time.Time   `json:"ends_at"`
}

// login returns the notice and banner the body holds; keep is true when it
// has no login member. Inside a notice or a banner a missing member means
// the same as null; an unknown one is refused, as everywhere.
func (in *appInfoInput) login() (l appinfo.Login, keep bool, errs fieldCheck) {
	if in.Login == nil {
		return l, true, nil
	}
	var parts struct {
		Notice json.RawMessage `json:"notice"`
		Banner json.RawMessage `json:"banner"`
	}
	if string(in.Login) == "null" || strictJSON(in.Login, &parts) != nil {
		return l, false, fieldCheck{{Field: "login", Reason: "must be an object with notice and banner; leave it out to keep the current ones"}}
	}
	var n appNoticeInput
	if optionalPart(&errs, "login.notice", parts.Notice, &n) {
		l.Notice = &appinfo.Notice{Text: appinfo.Text(n.Text), URL: n.URL, EndsAt: n.EndsAt}
	}
	l.Banner = bannerPart(&errs, "login.banner", parts.Banner)
	return l, false, errs
}

// home returns the main screen's banner the body holds, with the same
// rules as login; keep is true when it has no home member.
func (in *appInfoInput) home() (h appinfo.Home, keep bool, errs fieldCheck) {
	if in.Home == nil {
		return h, true, nil
	}
	var parts struct {
		Banner json.RawMessage `json:"banner"`
	}
	if string(in.Home) == "null" || strictJSON(in.Home, &parts) != nil {
		return h, false, fieldCheck{{Field: "home", Reason: "must be an object with banner; leave it out to keep the current one"}}
	}
	h.Banner = bannerPart(&errs, "home.banner", parts.Banner)
	return h, false, errs
}

// optionalPart decodes raw, the member field of login or home, into dst.
// It returns false for null (none) and, with an entry in errs, for a
// member that is missing or malformed.
func optionalPart(errs *fieldCheck, field string, raw json.RawMessage, dst any) bool {
	switch {
	case raw == nil:
		*errs = append(*errs, httpx.FieldError{Field: field, Reason: "is required: an object, or null for none"})
	case string(raw) == "null":
	case strictJSON(raw, dst) != nil:
		*errs = append(*errs, httpx.FieldError{Field: field, Reason: "must be an object with the documented members and types, or null for none"})
	default:
		return true
	}
	return false
}

func bannerPart(errs *fieldCheck, field string, raw json.RawMessage) *appinfo.Banner {
	var b appBannerInput
	if !optionalPart(errs, field, raw, &b) {
		return nil
	}
	return &appinfo.Banner{Style: b.Style, Icon: b.Icon, Country: b.CountryCode,
		Title: appinfo.Text(b.Title), Text: appinfo.Text(b.Text), URL: b.URL, EndsAt: b.EndsAt}
}

// strictJSON decodes raw, one JSON value taken from a decoded body, and
// refuses unknown members.
func strictJSON(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// content returns the content the body holds and what is missing or of
// the wrong type in it.
func (in *appInfoInput) content() (appinfo.Content, fieldCheck) {
	var c appinfo.Content
	var errs fieldCheck
	member := func(field string, raw json.RawMessage, dst **string) {
		switch {
		case raw == nil:
			errs = append(errs, httpx.FieldError{Field: field, Reason: "is required: a string, or null when not set"})
		case string(raw) == "null":
		default:
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				errs = append(errs, httpx.FieldError{Field: field, Reason: "must be a string or null"})
				return
			}
			*dst = &s
		}
	}
	if l := in.Links; l == nil {
		errs = append(errs, httpx.FieldError{Field: "links", Reason: "is required"})
	} else {
		member("links.renew", l.Renew, &c.Links.Renew)
		member("links.support", l.Support, &c.Links.Support)
		member("links.faq", l.FAQ, &c.Links.FAQ)
		member("links.privacy", l.Privacy, &c.Links.Privacy)
		member("links.terms", l.Terms, &c.Links.Terms)
		member("links.website", l.Website, &c.Links.Website)
	}
	if a := in.About; a == nil {
		errs = append(errs, httpx.FieldError{Field: "about", Reason: "is required"})
	} else {
		if a.Tagline == nil {
			errs = append(errs, httpx.FieldError{Field: "about.tagline", Reason: "is required"})
		} else {
			member("about.tagline.en", a.Tagline.EN, &c.About.Tagline.EN)
			member("about.tagline.bn", a.Tagline.BN, &c.About.Tagline.BN)
		}
		member("about.company", a.Company, &c.About.Company)
	}
	return c, errs
}

func (h *handlers) adminGetAppInfo(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	rec, err := h.AppInfo.Get(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAppInfoView(rec))
}

func (h *handlers) adminSaveAppInfo(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req appInfoInput
	if err := decode(r, &req); err != nil {
		return err
	}
	content, errs := req.content()
	login, keepLogin, loginErrs := req.login()
	home, keepHome, homeErrs := req.home()
	content.Login, content.Home = login, home
	errs = append(append(errs, loginErrs...), homeErrs...)
	switch {
	case req.BaseGeneration == nil:
		errs = append(errs, httpx.FieldError{Field: "base_generation", Reason: "is required: the generation you edited"})
	case *req.BaseGeneration < 1:
		errs = append(errs, httpx.FieldError{Field: "base_generation", Reason: "must be at least 1"})
	}
	// Every invalid value at once, with the rules the service applies.
	if _, err := appinfo.Normalize(content); err != nil {
		var ve *users.ValidationError
		if !errors.As(err, &ve) {
			return err
		}
		for _, f := range ve.Fields {
			errs = append(errs, httpx.FieldError{Field: f.Field, Reason: f.Reason})
		}
	}
	if err := errs.err(); err != nil {
		return err
	}
	rec, err := h.AppInfo.Save(r.Context(), p, appinfo.SaveRequest{BaseGeneration: *req.BaseGeneration, Content: content,
		KeepLogin: keepLogin, KeepHome: keepHome})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAppInfoView(rec))
}
