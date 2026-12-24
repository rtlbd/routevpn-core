package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// keys returns the sorted keys of the JSON object v (a test failure if v
// is not one).
func keys(t *testing.T, v any, what string) []string {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object: %v", what, v)
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	appLinkKeys    = []string{"faq", "privacy", "renew", "support", "terms", "website"}
	appAboutKeys   = []string{"company", "tagline"}
	appTaglineKeys = []string{"bn", "en"}
)

// checkAppContent checks that links and about have exactly the contract's
// keys and returns them.
func checkAppContent(t *testing.T, d map[string]any) (links, about, tagline map[string]any) {
	t.Helper()
	if got := keys(t, d["links"], "links"); !slices.Equal(got, appLinkKeys) {
		t.Fatalf("links keys: %v", got)
	}
	if got := keys(t, d["about"], "about"); !slices.Equal(got, appAboutKeys) {
		t.Fatalf("about keys: %v", got)
	}
	about = d["about"].(map[string]any)
	if got := keys(t, about["tagline"], "about.tagline"); !slices.Equal(got, appTaglineKeys) {
		t.Fatalf("tagline keys: %v", got)
	}
	return d["links"].(map[string]any), about, about["tagline"].(map[string]any)
}

func appInfoBody(base any, links map[string]any, tagline map[string]any, company any) map[string]any {
	return map[string]any{"base_generation": base, "links": links, "about": map[string]any{"tagline": tagline, "company": company}}
}

func allLinks(v any) map[string]any {
	return map[string]any{"renew": v, "support": v, "faq": v, "privacy": v, "terms": v, "website": v}
}

// detailFields returns the field names of a 422 answer's details.
func detailFields(t *testing.T, r response) []string {
	t.Helper()
	e, _ := r.body["error"].(map[string]any)
	ds, _ := e["details"].([]any)
	var out []string
	for _, d := range ds {
		out = append(out, d.(map[string]any)["field"].(string))
	}
	sort.Strings(out)
	return out
}

// TestAppInfoHTTPFlow changes the links and texts the mobile apps show
// over the admin API (ADR-0038): permissions, validation, the stale
// check, the audit entry, that saving the same values again changes
// nothing, and what GET /api/v1/app/config then serves.
func TestAppInfoHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	adm, admID := s.staffWithMFA("adm", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	s.expect(s.do("POST", "/api/v1/admin/roles", boss, map[string]any{"name": "app_reader", "permissions": []string{"app:read"}}), 201, "")
	reader, _ := s.staffWithMFA("reader", "app_reader")

	const path = "/api/v1/admin/app-info"

	// Reading: app:read.
	s.expect(s.do("GET", path, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", path, cust, nil), 403, "")
	s.expect(s.do("GET", path, support, nil), 403, "forbidden")
	for _, tok := range []string{boss, adm, reader} {
		s.expect(s.do("GET", path, tok, nil), 200, "")
	}
	r := s.do("GET", path, reader, nil)
	d := r.data()
	if got := keys(t, d, "data"); !slices.Equal(got, []string{"about", "generation", "home", "links", "login", "updated_at", "updated_by"}) {
		t.Fatalf("admin view keys: %v", got)
	}
	links, about, tagline := checkAppContent(t, d)
	for k, v := range links {
		if v != nil {
			t.Fatalf("seeded link %s: %v", k, v)
		}
	}
	if d["generation"] != float64(1) || d["updated_at"] != nil || d["updated_by"] != nil || about["company"] != "Route Technologies" ||
		tagline["en"] != nil || tagline["bn"] != nil {
		t.Fatalf("seeded record: %s", r.raw)
	}

	bn := "যেখানেই থাকুন, দ্রুত ও নিরাপদ র\u200d্যাব"
	valid := appInfoBody(1, map[string]any{
		"renew": " https://routevpn.example/renew ", "support": "https://routevpn.example/support", "faq": "",
		"privacy": "https://routevpn.example/privacy", "terms": nil, "website": "https://routevpn.example/",
	}, map[string]any{"en": "Fast and private internet", "bn": bn}, "Route Technologies")

	// Saving: app:write.
	s.expect(s.do("PUT", path, "", valid), 401, "unauthenticated")
	s.expect(s.do("PUT", path, cust, valid), 403, "")
	s.expect(s.do("PUT", path, support, valid), 403, "forbidden")
	s.expect(s.do("PUT", path, reader, valid), 403, "forbidden")

	// Validation: every field at once, by its API name.
	bad := appInfoBody(1, map[string]any{
		"renew": "http://routevpn.example/renew", "support": "https://admin:pw@routevpn.example/", "faq": "https://routevpn.example/a b",
		"privacy": "https://routevpn.example/" + strings.Repeat("a", 2048), "terms": "https://bücher.example/", "website": "https://",
	}, map[string]any{"en": "one\ntwo", "bn": strings.Repeat("ক", 161)}, "Route\u202eTechnologies")
	r = s.do("PUT", path, boss, bad)
	s.expect(r, 422, "validation_failed")
	if got, want := detailFields(t, r), []string{"about.company", "about.tagline.bn", "about.tagline.en", "links.faq", "links.privacy",
		"links.renew", "links.support", "links.terms", "links.website"}; !slices.Equal(got, want) {
		t.Fatalf("422 fields: %v, want %v", got, want)
	}
	// 160 code points (480 bytes) are fine; 161 are not.
	ok160 := appInfoBody(1, allLinks(nil), map[string]any{"en": nil, "bn": strings.Repeat("ক", 160)}, nil)
	s.expect(s.do("PUT", path, boss, appInfoBody(1, allLinks(nil), map[string]any{"en": nil, "bn": strings.Repeat("ক", 161)}, nil)), 422, "validation_failed")
	// Members are required (null when not set), with the right types.
	missing := appInfoBody(1, map[string]any{"renew": nil}, map[string]any{"en": nil}, nil)
	delete(missing["about"].(map[string]any), "company")
	r = s.do("PUT", path, boss, missing)
	s.expect(r, 422, "validation_failed")
	if got, want := detailFields(t, r), []string{"about.company", "about.tagline.bn", "links.faq", "links.privacy", "links.support",
		"links.terms", "links.website"}; !slices.Equal(got, want) {
		t.Fatalf("missing members: %v, want %v", got, want)
	}
	r = s.do("PUT", path, boss, appInfoBody(1, map[string]any{"renew": 5, "support": true, "faq": nil, "privacy": nil, "terms": nil,
		"website": []string{"x"}}, map[string]any{"en": nil, "bn": nil}, 7))
	s.expect(r, 422, "validation_failed")
	if got := detailFields(t, r); !slices.Equal(got, []string{"about.company", "links.renew", "links.support", "links.website"}) {
		t.Fatalf("wrong types: %v", got)
	}
	r = s.do("PUT", path, boss, map[string]any{"links": allLinks(nil), "about": map[string]any{"tagline": map[string]any{"en": nil, "bn": nil}, "company": nil}})
	s.expect(r, 422, "validation_failed")
	if got := detailFields(t, r); !slices.Equal(got, []string{"base_generation"}) {
		t.Fatalf("no base generation: %v", got)
	}
	s.expect(s.do("PUT", path, boss, appInfoBody(0, allLinks(nil), map[string]any{"en": nil, "bn": nil}, nil)), 422, "validation_failed")
	s.expect(s.do("PUT", path, boss, map[string]any{"base_generation": 1}), 422, "validation_failed")
	withExtra := appInfoBody(1, allLinks(nil), map[string]any{"en": nil, "bn": nil}, nil)
	withExtra["links"].(map[string]any)["blog"] = "https://routevpn.example/blog"
	s.expect(s.do("PUT", path, boss, withExtra), 422, "validation_failed")
	// A base generation that is not the current one.
	stale := appInfoBody(2, allLinks(nil), map[string]any{"en": nil, "bn": nil}, nil)
	s.expect(s.do("PUT", path, boss, stale), 409, "conflict")
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.app_info_changed'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused save was audited: %d %v", n, err)
	}
	if r = s.do("GET", path, reader, nil); r.data()["generation"] != float64(1) {
		t.Fatalf("a refused save changed the record: %s", r.raw)
	}

	// A valid save: values trimmed, empty ones null, generation 2.
	r = s.do("PUT", path, adm, valid)
	s.expect(r, 200, "")
	d = r.data()
	links, about, tagline = checkAppContent(t, d)
	if links["renew"] != "https://routevpn.example/renew" || links["faq"] != nil || links["terms"] != nil ||
		links["website"] != "https://routevpn.example/" || tagline["bn"] != bn || about["company"] != "Route Technologies" ||
		d["generation"] != float64(2) || d["updated_at"] == nil || d["updated_by"] != admID {
		t.Fatalf("saved: %s", r.raw)
	}
	var meta map[string]any
	var target string
	if err := s.pool.QueryRow(ctx, `SELECT metadata, target_type || '/' || target_id FROM audit_logs WHERE action = 'admin.app_info_changed'`).
		Scan(&meta, &target); err != nil {
		t.Fatal(err)
	}
	if fields, _ := meta["fields"].([]any); target != "app_info/default" || meta["generation"] != float64(2) ||
		!slices.Equal(fields, []any{"links.renew", "links.support", "links.privacy", "links.website", "about.tagline.en", "about.tagline.bn"}) {
		t.Fatalf("audit: %s %v", target, meta)
	}

	// The same values again: nothing changes, nothing is audited.
	same := appInfoBody(2, map[string]any{
		"renew": "https://routevpn.example/renew", "support": "https://routevpn.example/support", "faq": nil,
		"privacy": "https://routevpn.example/privacy", "terms": "  ", "website": "https://routevpn.example/",
	}, map[string]any{"en": "Fast and private internet ", "bn": bn}, "Route Technologies")
	r = s.do("PUT", path, boss, same)
	s.expect(r, 200, "")
	if r.data()["generation"] != float64(2) {
		t.Fatalf("no-op save: %s", r.raw)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.app_info_changed'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit entries after a no-op save: %d %v", n, err)
	}
	// An edit of generation 1 is refused now.
	s.expect(s.do("PUT", path, boss, valid), 409, "conflict")

	// The apps see the new values, without signing in.
	r = s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	s.expect(r, 200, "")
	d = r.data()
	if got := keys(t, d, "data"); !slices.Equal(got, []string{"about", "features", "home", "latest_version_code", "links", "login", "min_version_code", "pages", "platform", "update_url"}) {
		t.Fatalf("app config keys: %v", got)
	}
	links, about, tagline = checkAppContent(t, d)
	if links["renew"] != "https://routevpn.example/renew" || links["support"] != "https://routevpn.example/support" ||
		links["faq"] != nil || links["privacy"] != "https://routevpn.example/privacy" || links["terms"] != nil ||
		links["website"] != "https://routevpn.example/" || tagline["en"] != "Fast and private internet" || tagline["bn"] != bn ||
		about["company"] != "Route Technologies" {
		t.Fatalf("app config: %s", r.raw)
	}

	// 160 code points of Bengali are accepted and served unchanged.
	ok160["base_generation"] = 2
	s.expect(s.do("PUT", path, boss, ok160), 200, "")
	r = s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	if _, about, tagline = checkAppContent(t, r.data()); tagline["bn"] != strings.Repeat("ক", 160) || about["company"] != nil {
		t.Fatalf("app config after clearing: %s", r.raw)
	}
}

// syncBuffer is a log sink that is safe for concurrent writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestAppConfigWhenAppInfoCannotBeRead: if reading the record fails, the
// apps still get the version fields, with links, about, login, home and
// pages null (so they keep their stored copy), and the error is logged as a warning
// without any stored value. A read that
// stalls (a locked table here; an exhausted pool alike) gives up after
// about two seconds, long before the app stops waiting. A client that went
// away is not logged; a missing record gives the same null blocks.
func TestAppConfigWhenAppInfoCannotBeRead(t *testing.T) {
	pool, appURL := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, appURL)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE app_info SET renew_url = 'https://routevpn.example/renew-secret-path', generation = 2, updated_at = now()`); err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	router := chi.NewRouter()
	v1.Mount(router, v1.Deps{Log: log, AppInfo: appinfo.NewService(pool, log),
		AppRelease: v1.AppRelease{AndroidMinVersionCode: 17, AndroidLatestVersionCode: 18}})
	serve := func(reqCtx context.Context) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(reqCtx, http.MethodGet, "/api/v1/app/config?platform=android", nil))
		return rec
	}
	data := func(rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var body struct {
			Data map[string]any `json:"data"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("app config: %d %s", rec.Code, rec.Body.String())
		}
		return body.Data
	}
	get := func() map[string]any {
		t.Helper()
		return data(serve(ctx))
	}
	// Not available: the keys present, all null (not objects of nulls,
	// which would mean "not set" and make the apps drop their copy).
	allNull := func(d map[string]any) bool {
		links, hasLinks := d["links"]
		about, hasAbout := d["about"]
		login, hasLogin := d["login"]
		home, hasHome := d["home"]
		pages, hasPages := d["pages"]
		return hasLinks && hasAbout && hasLogin && hasHome && hasPages && links == nil && about == nil && login == nil && home == nil && pages == nil
	}

	if d := get(); d["links"].(map[string]any)["renew"] != "https://routevpn.example/renew-secret-path" {
		t.Fatalf("readable record: %v", d)
	}
	if logs.String() != "" {
		t.Fatalf("logged on success: %s", logs.String())
	}

	// A database error.
	if _, err := owner.Exec(ctx, `REVOKE SELECT ON app_info FROM routevpn_app`); err != nil {
		t.Fatal(err)
	}
	d := get()
	if d["platform"] != "android" || d["min_version_code"] != float64(17) || d["latest_version_code"] != float64(18) || !allNull(d) {
		t.Fatalf("unreadable record: %v", d)
	}
	out := logs.String()
	if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, "app info could not be read") ||
		strings.Contains(out, "renew-secret-path") || strings.Contains(out, "Route Technologies") {
		t.Fatalf("log: %s", out)
	}
	if _, err := owner.Exec(ctx, `GRANT SELECT ON app_info TO routevpn_app`); err != nil {
		t.Fatal(err)
	}

	// A client that went away: still answered, not logged.
	before := logs.String()
	gone, cancelGone := context.WithCancel(ctx)
	cancelGone()
	if d := data(serve(gone)); d["min_version_code"] != float64(17) || !allNull(d) {
		t.Fatalf("client gone: %v", d)
	}
	if logs.String() != before {
		t.Fatalf("a client that went away was logged: %s", strings.TrimPrefix(logs.String(), before))
	}

	// A stalled read: a lock held on the table blocks it. The request has
	// no deadline of its own here, so without the bound it would wait as
	// long as the lock is held.
	lockTx, err := owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockTx.Rollback(ctx) }() // a no-op once rolled back below
	if _, err := lockTx.Exec(ctx, `LOCK TABLE app_info IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	before = logs.String()
	started := time.Now()
	stalled := make(chan *httptest.ResponseRecorder, 1)
	go func() { stalled <- serve(ctx) }()
	select {
	case rec := <-stalled:
		if took := time.Since(started); took > 10*time.Second {
			t.Fatalf("a stalled read took %v", took)
		}
		if d := data(rec); d["min_version_code"] != float64(17) || !allNull(d) {
			t.Fatalf("stalled read: %v", d)
		}
	case <-time.After(15 * time.Second):
		_ = lockTx.Rollback(ctx) // unblock the request before failing
		<-stalled
		t.Fatal("a stalled read was not bounded")
	}
	if out := strings.TrimPrefix(logs.String(), before); !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, "app info could not be read") {
		t.Fatalf("stalled read log: %s", out)
	}
	if err := lockTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if d := get(); d["links"].(map[string]any)["renew"] != "https://routevpn.example/renew-secret-path" {
		t.Fatalf("after the lock: %v", d)
	}

	// No record.
	if _, err := owner.Exec(ctx, `DELETE FROM app_info`); err != nil {
		t.Fatal(err)
	}
	before = logs.String()
	if d := get(); d["min_version_code"] != float64(17) || !allNull(d) {
		t.Fatalf("no record: %v", d)
	}
	if logs.String() != before {
		t.Fatalf("a missing record was logged as an error: %s", strings.TrimPrefix(logs.String(), before))
	}
}

// TestAppLoginNoticesHTTPFlow sets the notice and the banner of the login
// screen (ADR-0050): validation by field, what the apps are served, that
// a body without them keeps them, and that null removes them.
func TestAppLoginNoticesHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	const path = "/api/v1/admin/app-info"
	body := func(base int, login any) map[string]any {
		b := appInfoBody(base, allLinks(nil), map[string]any{"en": nil, "bn": nil}, nil)
		if login != nil {
			b["login"] = login
		}
		return b
	}
	served := func() map[string]any {
		t.Helper()
		r := s.do("GET", "/api/v1/app/config?platform=android", "", nil)
		s.expect(r, 200, "")
		login, ok := r.data()["login"].(map[string]any)
		if !ok || !slices.Equal(keys(t, login, "login"), []string{"banner", "notice"}) {
			t.Fatalf("login: %s", r.raw)
		}
		return login
	}
	if l := served(); l["notice"] != nil || l["banner"] != nil {
		t.Fatalf("seeded: %v", l)
	}

	// Refused, each by its field.
	for what, c := range map[string]struct {
		login any
		want  []string
	}{
		"not an object":   {5, []string{"login"}},
		"unknown member":  {map[string]any{"notice": nil, "banner": nil, "popup": nil}, []string{"login"}},
		"missing members": {map[string]any{}, []string{"login.banner", "login.notice"}},
		"unknown in notice": {map[string]any{"notice": map[string]any{"text": map[string]any{"en": "x"}, "colour": "red"}, "banner": nil},
			[]string{"login.notice"}},
		"end not a time": {map[string]any{"notice": map[string]any{"text": map[string]any{"en": "x"}, "ends_at": "tonight"}, "banner": nil},
			[]string{"login.notice"}},
		"bad values": {map[string]any{
			"notice": map[string]any{"text": map[string]any{"en": strings.Repeat("a", 61)}, "url": "http://a.example"},
			"banner": map[string]any{"style": "red", "icon": "flag", "title": map[string]any{}},
		}, []string{"login.banner.country_code", "login.banner.style", "login.banner.title", "login.notice.text.en", "login.notice.url"}},
	} {
		r := s.do("PUT", path, boss, body(1, c.login))
		s.expect(r, 422, "validation_failed")
		if got := detailFields(t, r); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
	}

	end := time.Now().Add(time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	login := map[string]any{
		"notice": map[string]any{"text": map[string]any{"en": " Maintenance tonight ", "bn": nil}, "url": nil, "ends_at": end},
		"banner": map[string]any{"style": "news", "icon": "flag", "country_code": "jp", "title": map[string]any{"en": "Japan is live", "bn": "জাপান চালু"},
			"text": map[string]any{"en": "New server location"}, "url": "https://routevpn.example/japan"},
	}
	r := s.do("PUT", path, boss, body(1, login))
	s.expect(r, 200, "")
	check := func(l map[string]any) {
		t.Helper()
		n, b := l["notice"].(map[string]any), l["banner"].(map[string]any)
		if !slices.Equal(keys(t, n, "notice"), []string{"ends_at", "text", "url"}) ||
			!slices.Equal(keys(t, b, "banner"), []string{"country_code", "ends_at", "icon", "style", "text", "title", "url"}) {
			t.Fatalf("keys: %v %v", n, b)
		}
		if n["text"].(map[string]any)["en"] != "Maintenance tonight" || n["ends_at"] != end || b["country_code"] != "JP" ||
			b["title"].(map[string]any)["bn"] != "জাপান চালু" || b["text"].(map[string]any)["bn"] != nil || b["ends_at"] != nil {
			t.Fatalf("values: %v %v", n, b)
		}
	}
	check(r.data()["login"].(map[string]any))
	check(served())

	// A client from before ADR-0050 sends no login: the values stay.
	s.expect(s.do("PUT", path, boss, body(2, nil)), 200, "")
	check(served())

	// null removes them.
	s.expect(s.do("PUT", path, boss, body(2, map[string]any{"notice": nil, "banner": nil})), 200, "")
	if l := served(); l["notice"] != nil || l["banner"] != nil {
		t.Fatalf("removed: %v", l)
	}
}

// TestAppHomeBannerHTTPFlow sets the banner of the main screen (ADR-0051):
// permissions, validation by field, what the apps are served, that a body
// without it keeps it (and one without login keeps that), that an ended
// one is not served, and that null removes it.
func TestAppHomeBannerHTTPFlow(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	s.expect(s.do("POST", "/api/v1/admin/roles", boss, map[string]any{"name": "app_reader", "permissions": []string{"app:read"}}), 201, "")
	reader, _ := s.staffWithMFA("reader", "app_reader")
	const path = "/api/v1/admin/app-info"
	// body has the members of extra (login, home) besides the required ones.
	body := func(base int, extra map[string]any) map[string]any {
		b := appInfoBody(base, allLinks(nil), map[string]any{"en": nil, "bn": nil}, nil)
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	home := func(v any) map[string]any { return map[string]any{"home": v} }
	// banners returns home.banner and login.banner of a block of the answer.
	banners := func(d map[string]any) (homeBanner, loginBanner any) {
		t.Helper()
		if got := keys(t, d["home"], "home"); !slices.Equal(got, []string{"banner"}) {
			t.Fatalf("home keys: %v", got)
		}
		return d["home"].(map[string]any)["banner"], d["login"].(map[string]any)["banner"]
	}
	served := func() (homeBanner, loginBanner any) {
		t.Helper()
		r := s.do("GET", "/api/v1/app/config?platform=android", "", nil)
		s.expect(r, 200, "")
		return banners(r.data())
	}
	if h, l := served(); h != nil || l != nil {
		t.Fatalf("seeded: %v %v", h, l)
	}

	end := time.Now().Add(time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	japan := map[string]any{"style": "news", "icon": "flag", "country_code": "jp", "title": map[string]any{"en": " Japan is live ", "bn": "জাপান চালু"},
		"text": map[string]any{"en": "New server location"}, "url": "https://routevpn.example/japan", "ends_at": end}
	valid := body(1, home(map[string]any{"banner": japan}))

	// Saving: app:write.
	s.expect(s.do("PUT", path, "", valid), 401, "unauthenticated")
	s.expect(s.do("PUT", path, cust, valid), 403, "")
	s.expect(s.do("PUT", path, support, valid), 403, "forbidden")
	s.expect(s.do("PUT", path, reader, valid), 403, "forbidden")

	// Refused, each by its field.
	for what, c := range map[string]struct {
		home any
		want []string
	}{
		"null":           {nil, []string{"home"}},
		"not an object":  {5, []string{"home"}},
		"unknown member": {map[string]any{"banner": nil, "notice": nil}, []string{"home"}},
		"no banner":      {map[string]any{}, []string{"home.banner"}},
		"banner no object": {map[string]any{"banner": "Japan is live"},
			[]string{"home.banner"}},
		"unknown in banner": {map[string]any{"banner": map[string]any{"style": "news", "title": map[string]any{"en": "x"}, "image": "x"}},
			[]string{"home.banner"}},
		"end not a time": {map[string]any{"banner": map[string]any{"style": "news", "title": map[string]any{"en": "x"}, "ends_at": "tonight"}},
			[]string{"home.banner"}},
		"empty banner": {map[string]any{"banner": map[string]any{}}, []string{"home.banner.style", "home.banner.title"}},
		"bad values": {map[string]any{"banner": map[string]any{"style": "red", "icon": "flag", "url": "http://a.example",
			"title": map[string]any{"en": "x", "bn": strings.Repeat("ক", 31)}, "text": map[string]any{"en": strings.Repeat("a", 61)}}},
			[]string{"home.banner.country_code", "home.banner.style", "home.banner.text.en", "home.banner.title.bn", "home.banner.url"}},
	} {
		r := s.do("PUT", path, boss, body(1, home(c.home)))
		s.expect(r, 422, "validation_failed")
		if got := detailFields(t, r); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
	}
	if r := s.do("GET", path, reader, nil); r.data()["generation"] != float64(1) {
		t.Fatalf("a refused save changed the record: %s", r.raw)
	}

	checkJapan := func(v any) {
		t.Helper()
		b, ok := v.(map[string]any)
		if !ok || !slices.Equal(keys(t, b, "banner"), []string{"country_code", "ends_at", "icon", "style", "text", "title", "url"}) {
			t.Fatalf("home.banner: %v", v)
		}
		title, text := b["title"].(map[string]any), b["text"].(map[string]any)
		if b["style"] != "news" || b["icon"] != "flag" || b["country_code"] != "JP" || title["en"] != "Japan is live" || title["bn"] != "জাপান চালু" ||
			text["en"] != "New server location" || text["bn"] != nil || b["url"] != "https://routevpn.example/japan" || b["ends_at"] != end {
			t.Fatalf("home.banner: %v", b)
		}
	}
	r := s.do("PUT", path, boss, valid)
	s.expect(r, 200, "")
	h, l := banners(r.data())
	checkJapan(h)
	if l != nil {
		t.Fatalf("login.banner: %v", l)
	}
	h, _ = served()
	checkJapan(h)

	// Only login sent: the main screen's banner stays.
	eid := map[string]any{"style": "offer", "title": map[string]any{"en": "Eid offer"}}
	s.expect(s.do("PUT", path, boss, body(2, map[string]any{"login": map[string]any{"notice": nil, "banner": eid}})), 200, "")
	isEid := func(v any) bool {
		b, ok := v.(map[string]any)
		return ok && b["style"] == "offer" && b["title"].(map[string]any)["en"] == "Eid offer"
	}
	h, l = served()
	checkJapan(h)
	if !isEid(l) {
		t.Fatalf("login.banner: %v", l)
	}
	// Neither sent (a client from before both): both stay.
	withCompany := body(3, nil)
	withCompany["about"].(map[string]any)["company"] = "RouteVPN"
	s.expect(s.do("PUT", path, boss, withCompany), 200, "")
	if h, l = served(); !isEid(l) {
		t.Fatalf("login.banner: %v", l)
	}
	checkJapan(h)

	// Ended: not served, still there for staff. Only home sent: login stays.
	ended := map[string]any{"style": "offer", "title": map[string]any{"en": "Last chance"}, "ends_at": "2026-01-01T00:00:00Z"}
	s.expect(s.do("PUT", path, boss, body(4, home(map[string]any{"banner": ended}))), 200, "")
	if h, l = served(); h != nil || !isEid(l) {
		t.Fatalf("after the end: %v %v", h, l)
	}
	r = s.do("GET", path, reader, nil)
	s.expect(r, 200, "")
	if h, _ = banners(r.data()); h == nil || h.(map[string]any)["ends_at"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("staff view: %s", r.raw)
	}

	// null removes it.
	s.expect(s.do("PUT", path, boss, body(5, home(map[string]any{"banner": nil}))), 200, "")
	r = s.do("GET", path, reader, nil)
	if h, l = banners(r.data()); h != nil || !isEid(l) {
		t.Fatalf("removed: %v %v", h, l)
	}
	var fields []string
	if err := s.pool.QueryRow(context.Background(), `SELECT ARRAY(SELECT jsonb_array_elements_text(metadata::jsonb -> 'fields'))
		FROM audit_logs WHERE action = 'admin.app_info_changed' AND metadata::jsonb ->> 'generation' = '6'`).Scan(&fields); err != nil ||
		!slices.Equal(fields, []string{"home.banner"}) {
		t.Fatalf("audit: %v %v", fields, err)
	}
}
