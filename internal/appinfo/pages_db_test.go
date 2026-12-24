package appinfo

import (
	"context"
	"errors"
	"maps"
	"sync"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestSavePage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	reader, nobody := f.staff("reader", PermRead), f.staff("nobody")

	pages, err := f.svc.Pages(ctx, reader)
	if err != nil || len(pages) != len(PageNames) {
		t.Fatalf("pages: %v %v", pages, err)
	}
	for i, p := range pages {
		if p.Name != PageNames[i] || p.Generation != 1 || len(p.Sections) != 0 || p.UpdatedAt != nil || p.UpdatedBy != nil {
			t.Fatalf("seeded page %d: %+v", i, p)
		}
	}
	if _, err := f.svc.Pages(ctx, nobody); !errors.Is(err, ErrForbidden) {
		t.Fatalf("pages without app:read: %v", err)
	}
	text := []Section{section("Devices", "- one\n- two"), section("Servers", "Auto")}
	for _, p := range []*authctx.Principal{nobody, reader} {
		if _, err := f.svc.SavePage(ctx, p, PageFAQ, 1, text); !errors.Is(err, ErrForbidden) {
			t.Fatalf("save without app:write: %v", err)
		}
	}
	versions := func(want map[string]int64) {
		t.Helper()
		if got, err := f.svc.PageVersions(ctx); err != nil || !maps.Equal(got, want) {
			t.Fatalf("versions: %v %v, want %v", got, err, want)
		}
	}
	audits := func(want int) {
		t.Helper()
		var n int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'admin.app_page_changed'`).Scan(&n); err != nil || n != want {
			t.Fatalf("audit entries: %d %v, want %d", n, err, want)
		}
	}
	versions(map[string]int64{})
	if _, err := f.svc.PublicPage(ctx, PageFAQ); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("a page not written: %v", err)
	}
	if _, err := f.svc.SavePage(ctx, f.editor, "about", 1, text); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("an unknown page: %v", err)
	}
	var ve *users.ValidationError
	if _, err := f.svc.SavePage(ctx, f.editor, PageFAQ, 1, []Section{{}}); !errors.As(err, &ve) {
		t.Fatalf("an invalid page: %v", err)
	}
	audits(0)

	p, err := f.svc.SavePage(ctx, f.editor, PageFAQ, 1, text)
	if err != nil || p.Generation != 2 || !samePage(p.Sections, text) || p.UpdatedAt == nil || p.UpdatedBy == nil || *p.UpdatedBy != f.editor.UserID {
		t.Fatalf("saved: %+v %v", p, err)
	}
	if p, err = f.svc.PublicPage(ctx, PageFAQ); err != nil || p.Generation != 2 || !samePage(p.Sections, text) {
		t.Fatalf("public: %+v %v", p, err)
	}
	versions(map[string]int64{PageFAQ: 2})
	audits(1)
	// The same again changes nothing; an edit of an older one is refused.
	if p, err = f.svc.SavePage(ctx, f.editor, PageFAQ, 2, text); err != nil || p.Generation != 2 {
		t.Fatalf("no-op save: %+v %v", p, err)
	}
	if _, err = f.svc.SavePage(ctx, f.editor, PageFAQ, 1, text[:1]); !errors.Is(err, ErrStale) {
		t.Fatalf("stale save: %v", err)
	}
	audits(1)
	// Without sections the page is off, and its number still grows: an app
	// must not take the next text for the one it stored.
	if p, err = f.svc.SavePage(ctx, f.editor, PageFAQ, 2, nil); err != nil || p.Generation != 3 {
		t.Fatalf("taken off: %+v %v", p, err)
	}
	versions(map[string]int64{})
	audits(2)
}

func TestConcurrentPageSaves(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const savers = 6
	errs := make([]error, savers)
	var wg sync.WaitGroup
	for i := range savers {
		wg.Go(func() {
			_, errs[i] = f.svc.SavePage(ctx, f.editor, PageTerms, 1, []Section{section("Terms", string(rune('a'+i)))})
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrStale):
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("%d savers won", won)
	}
}
