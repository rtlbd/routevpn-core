package appinfo

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/users"
)

type fixture struct {
	t      *testing.T
	pool   *pgxpool.Pool
	dsn    string
	svc    *Service
	editor *authctx.Principal
}

func newFixture(t *testing.T) *fixture {
	pool, dsn := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, pool: pool, dsn: dsn, svc: NewService(pool, logger.Discard())}
	f.editor = f.staff("editor", PermRead, PermWrite)
	return f
}

// staff returns a principal of a new account holding perms.
func (f *fixture) staff(name string, perms ...authctx.Permission) *authctx.Principal {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`,
		name+"-"+uuid.NewString()[:8]+"@example.com").Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return &authctx.Principal{UserID: id, MFAEnabled: true, Permissions: perms}
}

func (f *fixture) auditEntries() int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action = 'admin.app_info_changed'`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestSeededRecord(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r, err := Load(ctx, f.pool)
	if err != nil || r == nil {
		t.Fatalf("load: %v %v", r, err)
	}
	l, a := r.Links, r.About
	if r.Generation != 1 || r.UpdatedAt != nil || r.UpdatedBy != nil || a.Company == nil || *a.Company != "Route Technologies" ||
		l.Renew != nil || l.Support != nil || l.FAQ != nil || l.Privacy != nil || l.Terms != nil || l.Website != nil ||
		a.Tagline.EN != nil || a.Tagline.BN != nil {
		t.Fatalf("seeded record: %+v", r)
	}
	c, err := f.svc.Public(ctx)
	if err != nil || c == nil || *c.About.Company != "Route Technologies" {
		t.Fatalf("public: %+v %v", c, err)
	}
}

func TestServicePermissions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	reader := f.staff("reader", PermRead)
	nobody := f.staff("nobody")
	if _, err := f.svc.Get(ctx, nobody); !errors.Is(err, ErrForbidden) {
		t.Fatalf("get without app:read: %v", err)
	}
	if _, err := f.svc.Get(ctx, reader); err != nil {
		t.Fatalf("get with app:read: %v", err)
	}
	req := SaveRequest{BaseGeneration: 1, Content: Content{Links: Links{Renew: ptr("https://routevpn.example/renew")}}}
	for _, p := range []*authctx.Principal{nobody, reader} {
		if _, err := f.svc.Save(ctx, p, req); !errors.Is(err, ErrForbidden) {
			t.Fatalf("save without app:write: %v", err)
		}
	}
	if r, _ := Load(ctx, f.pool); r.Generation != 1 || f.auditEntries() != 0 {
		t.Fatalf("a refused save wrote: generation %d, audit %d", r.Generation, f.auditEntries())
	}
}

func TestSave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	full := Content{
		Links: Links{
			Renew: ptr(" https://routevpn.example/renew "), Support: ptr("https://routevpn.example/support"),
			FAQ: ptr(""), Privacy: ptr("https://routevpn.example/privacy"), Terms: nil, Website: ptr("https://routevpn.example/"),
		},
		About: About{
			Tagline: Tagline{EN: ptr("Fast and private"), BN: ptr("দ্রুত ও নিরাপদ র\u200d্যাব")},
			Company: ptr("Route Technologies"),
		},
	}

	// Invalid values: nothing is written.
	bad := full
	bad.Links.Privacy = ptr("http://routevpn.example/privacy")
	var ve *users.ValidationError
	if _, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1, Content: bad}); !errors.As(err, &ve) ||
		len(ve.Fields) != 1 || ve.Fields[0].Field != "links.privacy" {
		t.Fatalf("invalid save: %v", err)
	}
	// A base generation that is not the current one.
	for _, base := range []int64{0, 2, -1} {
		if _, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: base, Content: full}); !errors.Is(err, ErrStale) {
			t.Fatalf("base %d: %v", base, err)
		}
	}
	if r, _ := Load(ctx, f.pool); r.Generation != 1 || f.auditEntries() != 0 {
		t.Fatalf("a refused save wrote: generation %d, audit %d", r.Generation, f.auditEntries())
	}

	r, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1, Content: full})
	if err != nil {
		t.Fatal(err)
	}
	if r.Generation != 2 || r.UpdatedAt == nil || r.UpdatedBy == nil || *r.UpdatedBy != f.editor.UserID ||
		*r.Links.Renew != "https://routevpn.example/renew" || r.Links.FAQ != nil || r.Links.Terms != nil ||
		*r.About.Tagline.BN != "দ্রুত ও নিরাপদ র\u200d্যাব" {
		t.Fatalf("saved: %+v", r)
	}
	// Stored as returned (trimmed, empty as NULL).
	if got, _ := Load(ctx, f.pool); *got.Links.Renew != "https://routevpn.example/renew" || got.Links.FAQ != nil || got.Generation != 2 {
		t.Fatalf("stored: %+v", got)
	}
	// Audited with the generation and the changed fields' names, no values.
	var meta map[string]any
	var target string
	if err := f.pool.QueryRow(ctx, `SELECT metadata, target_type || '/' || target_id FROM audit_logs WHERE action = 'admin.app_info_changed'`).
		Scan(&meta, &target); err != nil {
		t.Fatal(err)
	}
	fields, _ := meta["fields"].([]any)
	want := []any{"links.renew", "links.support", "links.privacy", "links.website", "about.tagline.en", "about.tagline.bn"}
	if target != "app_info/default" || meta["generation"] != float64(2) || !slices.Equal(fields, want) || len(meta) != 2 {
		t.Fatalf("audit: %s %v", target, meta)
	}

	// The same values again (written differently): nothing changes.
	again := full
	again.Links.Renew = ptr("https://routevpn.example/renew")
	again.Links.FAQ = nil
	again.Links.Terms = ptr("  ")
	r, err = f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 2, Content: again})
	if err != nil || r.Generation != 2 || f.auditEntries() != 1 {
		t.Fatalf("no-op save: %+v %v, audit %d", r, err, f.auditEntries())
	}
	// An edit of generation 1 is refused now.
	if _, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1, Content: Content{}}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale edit: %v", err)
	}
	// Clearing everything is a change.
	r, err = f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 2, Content: Content{}})
	if err != nil || r.Generation != 3 || r.About.Company != nil || f.auditEntries() != 2 {
		t.Fatalf("clear: %+v %v", r, err)
	}

	// The editor's account is deleted: the record keeps working.
	owner := dbtest.OwnerPool(t, f.dsn)
	if _, err := owner.Exec(ctx, `DELETE FROM users WHERE id = $1`, f.editor.UserID); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(ctx, f.pool); got.UpdatedBy != nil || got.UpdatedAt == nil || got.Generation != 3 {
		t.Fatalf("after the editor was deleted: %+v", got)
	}
}

// TestConcurrentSaves: of several saves from the same generation exactly
// one wins; the others are told the record changed.
func TestConcurrentSaves(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := Content{About: About{Tagline: Tagline{EN: ptr("tagline " + string(rune('a'+i)))}}}
			_, errs[i] = f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1, Content: c})
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrStale):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if r, _ := Load(ctx, f.pool); won != 1 || r.Generation != 2 || f.auditEntries() != 1 {
		t.Fatalf("%d saves won; generation %d, audit %d", won, r.Generation, f.auditEntries())
	}
}

// TestMissingRecord: the application can neither insert nor delete the
// record; if an operator deletes it by hand, the public read finds
// nothing and administrators get ErrMissing.
func TestMissingRecord(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, q := range []string{`DELETE FROM app_info`, `INSERT INTO app_info (name) VALUES ('other')`} {
		_, err := f.pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%q as the application: want insufficient_privilege, got %v", q, err)
		}
	}
	owner := dbtest.OwnerPool(t, f.dsn)
	if _, err := owner.Exec(ctx, `DELETE FROM app_info`); err != nil {
		t.Fatal(err)
	}
	if r, err := Load(ctx, f.pool); r != nil || err != nil {
		t.Fatalf("load: %+v %v", r, err)
	}
	if c, err := f.svc.Public(ctx); c != nil || err != nil {
		t.Fatalf("public: %+v %v", c, err)
	}
	if _, err := f.svc.Get(ctx, f.editor); !errors.Is(err, ErrMissing) {
		t.Fatalf("get: %v", err)
	}
	if _, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1}); !errors.Is(err, ErrMissing) {
		t.Fatalf("save: %v", err)
	}
}

// TestSaveLogin: the notice and the banner are stored and read back,
// audited by name, kept by a save that does not carry them, and not
// served once they have ended.
func TestSaveLogin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	end := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	login := fullLogin()
	login.Notice.EndsAt, login.Banner.EndsAt = &end, nil
	login.Banner.Icon, login.Banner.Country = ptr(IconFlag), ptr("jp")
	company := About{Company: ptr("Route Technologies")}

	r, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 1, Content: Content{About: company, Login: login}})
	if err != nil {
		t.Fatal(err)
	}
	login.Banner.Country = ptr("JP")
	stored, err := Load(ctx, f.pool)
	if err != nil {
		t.Fatal(err)
	}
	if d := append(r.Login.changed(login), stored.Login.changed(login)...); r.Generation != 2 || len(d) != 0 {
		t.Fatalf("generation %d, differs in %v: %+v %+v", r.Generation, d, stored.Login.Notice, stored.Login.Banner)
	}
	var fields []string
	if err := f.pool.QueryRow(ctx, `SELECT ARRAY(SELECT jsonb_array_elements_text(metadata::jsonb -> 'fields'))
		FROM audit_logs WHERE action = 'admin.app_info_changed'`).Scan(&fields); err != nil || !slices.Equal(fields, []string{"login.notice", "login.banner"}) {
		t.Fatalf("audit: %v %v", fields, err)
	}

	// Without them in the request (an older client): kept.
	r, err = f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 2, KeepLogin: true})
	if err != nil || r.Generation != 3 || r.About.Company != nil || len(r.Login.changed(login)) != 0 {
		t.Fatalf("kept: %+v %v", r, err)
	}
	// Served now; not once ended.
	if c, err := f.svc.Public(ctx); err != nil || c.Login.Notice == nil || c.Login.Banner == nil {
		t.Fatalf("public: %+v %v", c, err)
	}
	past := time.Now().Add(-time.Minute)
	login.Notice.EndsAt = &past
	if _, err := f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 3, Content: Content{Login: login}}); err != nil {
		t.Fatal(err)
	}
	if c, err := f.svc.Public(ctx); err != nil || c.Login.Notice != nil || c.Login.Banner == nil {
		t.Fatalf("public after the end: %+v %v", c, err)
	}
	if r, err := f.svc.Get(ctx, f.editor); err != nil || r.Login.Notice == nil {
		t.Fatalf("staff still see what ended: %+v %v", r, err)
	}
	// Removed.
	r, err = f.svc.Save(ctx, f.editor, SaveRequest{BaseGeneration: 4})
	if err != nil || r.Generation != 5 || r.Login.Notice != nil || r.Login.Banner != nil {
		t.Fatalf("removed: %+v %v", r, err)
	}
}
