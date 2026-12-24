package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

func appSection(titleEN, titleBN, textEN, textBN any) map[string]any {
	return map[string]any{"title": map[string]any{"en": titleEN, "bn": titleBN}, "text": map[string]any{"en": textEN, "bn": textBN}}
}

func appPageBody(base any, sections ...map[string]any) map[string]any {
	if sections == nil {
		sections = []map[string]any{}
	}
	return map[string]any{"base_generation": base, "sections": sections}
}

// TestAppPagesHTTPFlow writes the FAQ over the admin API (ADR-0053):
// permissions, validation, the stale check, and what the apps and the
// website then read without signing in.
func TestAppPagesHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, bossID := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	s.expect(s.do("POST", "/api/v1/admin/roles", boss, map[string]any{"name": "app_reader", "permissions": []string{"app:read"}}), 201, "")
	reader, _ := s.staffWithMFA("reader", "app_reader")

	const list, faq, public = "/api/v1/admin/app-pages", "/api/v1/admin/app-pages/faq", "/api/v1/app/pages/faq"
	s.expect(s.do("GET", list, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", list, cust, nil), 403, "")
	s.expect(s.do("GET", list, support, nil), 403, "forbidden")
	r := s.do("GET", list, reader, nil)
	s.expect(r, 200, "")
	pages, _ := r.body["data"].([]any)
	if len(pages) != 3 {
		t.Fatalf("pages: %s", r.raw)
	}
	for i, want := range []string{"faq", "privacy", "terms"} {
		p := pages[i].(map[string]any)
		if got := keys(t, p, "page"); !slices.Equal(got, []string{"generation", "page", "sections", "updated_at", "updated_by"}) {
			t.Fatalf("page keys: %v", got)
		}
		if ss, ok := p["sections"].([]any); p["page"] != want || !ok || len(ss) != 0 || p["generation"] != float64(1) || p["updated_at"] != nil {
			t.Fatalf("seeded page: %v", p)
		}
	}

	valid := appPageBody(1, appSection(" Devices ", nil, "- phone\r\n- laptop", "- ফোন"), appSection("Servers", "সার্ভার", "Auto", ""))
	s.expect(s.do("PUT", faq, "", valid), 401, "unauthenticated")
	for _, tok := range []string{cust, support, reader} {
		s.expect(s.do("PUT", faq, tok, valid), 403, "")
	}
	s.expect(s.do("PUT", "/api/v1/admin/app-pages/about", boss, valid), 404, "not_found")
	r = s.do("PUT", faq, boss, appPageBody(0, appSection("a", nil, "x", nil), appSection(nil, " ", strings.Repeat("ক", 4001), nil)))
	s.expect(r, 422, "validation_failed")
	if got, want := detailFields(t, r), []string{"base_generation", "sections.1.text.en", "sections.1.title"}; !slices.Equal(got, want) {
		t.Fatalf("422 fields: %v, want %v", got, want)
	}
	r = s.do("PUT", faq, boss, map[string]any{})
	s.expect(r, 422, "validation_failed")
	if got := detailFields(t, r); !slices.Equal(got, []string{"base_generation", "sections"}) {
		t.Fatalf("missing members: %v", got)
	}
	s.expect(s.do("PUT", faq, boss, appPageBody(1, map[string]any{"title": map[string]any{"en": "a", "bn": nil}})), 422, "validation_failed")
	s.expect(s.do("PUT", faq, boss, appPageBody(2, appSection("a", nil, "x", nil))), 409, "conflict")

	// Not written yet: not served, and app/config says so.
	s.expect(s.do("GET", public, "", nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/app/pages/about", "", nil), 404, "not_found")
	config := func() map[string]any {
		t.Helper()
		r := s.do("GET", "/api/v1/app/config?platform=android", "", nil)
		s.expect(r, 200, "")
		return r.data()
	}
	versions := config()["pages"].(map[string]any)
	if got := keys(t, versions, "pages"); !slices.Equal(got, []string{"faq", "privacy", "terms"}) || versions["faq"] != nil {
		t.Fatalf("pages before: %v", versions)
	}

	r = s.do("PUT", faq, boss, valid)
	s.expect(r, 200, "")
	if d := r.data(); d["generation"] != float64(2) || d["updated_by"] != bossID || d["updated_at"] == nil {
		t.Fatalf("saved: %s", r.raw)
	}
	s.expect(s.do("PUT", faq, boss, valid), 409, "conflict")
	r = s.do("GET", public, "", nil)
	s.expect(r, 200, "")
	d := r.data()
	if got := keys(t, d, "data"); !slices.Equal(got, []string{"page", "sections", "updated_at", "version"}) {
		t.Fatalf("public page keys: %v", got)
	}
	got, _ := json.Marshal(d["sections"])
	want, _ := json.Marshal([]any{appSection("Devices", nil, "- phone\n- laptop", "- ফোন"), appSection("Servers", "সার্ভার", "Auto", nil)})
	if string(got) != string(want) || d["version"] != float64(2) || d["page"] != "faq" {
		t.Fatalf("public page: %s", r.raw)
	}
	if v := config()["pages"].(map[string]any); v["faq"] != float64(2) || v["privacy"] != nil || v["terms"] != nil {
		t.Fatalf("pages after: %v", v)
	}
	// The audit entry carries no text.
	var target, meta string
	if err := s.pool.QueryRow(ctx, `SELECT target_type || '/' || target_id, metadata::text FROM audit_logs WHERE action = 'admin.app_page_changed'`).
		Scan(&target, &meta); err != nil || target != "app_page/faq" || strings.Contains(meta, "Devices") {
		t.Fatalf("audit: %s %s %v", target, meta, err)
	}
	// Taken off again.
	s.expect(s.do("PUT", faq, boss, appPageBody(2)), 200, "")
	s.expect(s.do("GET", public, "", nil), 404, "not_found")
}

// TestAppConfigPageLinks: apps that do not know the pages open the links,
// so a written page's link is its address on the website; without an https
// address (those apps accept nothing else) the stored link stays. When the
// versions cannot be read, everything is "not available now".
func TestAppConfigPageLinks(t *testing.T) {
	pool, appURL := dbtest.NewMigratedPool(t)
	owner := dbtest.OwnerPool(t, appURL)
	ctx := context.Background()
	for _, q := range []string{
		`UPDATE app_info SET privacy_url = 'https://old.example/privacy', terms_url = 'https://old.example/terms', generation = 2, updated_at = now()`,
		`UPDATE app_pages SET sections = '[{"title":{"en":"a","bn":null},"text":{"en":"b","bn":null}}]', generation = 5, updated_at = now() WHERE page IN ('faq', 'privacy')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	get := func(site string) map[string]any {
		t.Helper()
		router := chi.NewRouter()
		log := slog.New(slog.DiscardHandler)
		v1.Mount(router, v1.Deps{Log: log, AppInfo: appinfo.NewService(pool, log), SiteURL: site})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/app/config?platform=android", nil))
		var body struct {
			Data map[string]any `json:"data"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("app config: %d %s", rec.Code, rec.Body.String())
		}
		return body.Data
	}
	for site, want := range map[string][3]any{
		"https://app.example.com": {"https://app.example.com/faq", "https://app.example.com/privacy", "https://old.example/terms"},
		"http://localhost:5173":   {nil, "https://old.example/privacy", "https://old.example/terms"},
		"":                        {nil, "https://old.example/privacy", "https://old.example/terms"},
	} {
		links := get(site)["links"].(map[string]any)
		if got := [3]any{links["faq"], links["privacy"], links["terms"]}; got != want {
			t.Errorf("site %q: %v, want %v", site, got, want)
		}
	}
	if _, err := owner.Exec(ctx, `REVOKE SELECT ON app_pages FROM routevpn_app`); err != nil {
		t.Fatal(err)
	}
	if d := get("https://app.example.com"); d["pages"] != nil || d["links"] != nil || d["platform"] != "android" {
		t.Fatalf("unreadable pages: %v", d)
	}
}
