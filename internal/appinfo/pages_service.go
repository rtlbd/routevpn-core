package appinfo

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// PageVersions returns the generation of every written page; a page that
// is not written has no entry (no permission: the endpoint is public).
func (s *Service) PageVersions(ctx context.Context) (map[string]int64, error) {
	return loadPageVersions(ctx, s.pool)
}

// PublicPage returns a written page (no permission: the endpoint is
// public), or ErrPageNotFound.
func (s *Service) PublicPage(ctx context.Context, name string) (*Page, error) {
	p, err := loadPage(ctx, s.pool, name)
	if err != nil {
		return nil, err
	}
	if len(p.Sections) == 0 {
		return nil, ErrPageNotFound
	}
	return p, nil
}

// Pages returns every page, written or not, in the order of PageNames
// (app:read).
func (s *Service) Pages(ctx context.Context, actor *authctx.Principal) ([]*Page, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return loadPages(ctx, s.pool)
}

// SavePage replaces the sections of a page (app:write) if base is its
// generation (ErrStale otherwise), and audits the change in the same
// transaction. No sections: the page is not served any more. Saving the
// current sections again changes nothing: no new generation, no audit
// entry.
func (s *Service) SavePage(ctx context.Context, actor *authctx.Principal, name string, base int64, sections []Section) (*Page, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	canon, err := NormalizePage(sections)
	if err != nil {
		return nil, err
	}
	var out *Page
	changed := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := loadPage(ctx, tx, name)
		if err != nil {
			return err
		}
		if base != cur.Generation {
			return ErrStale
		}
		if samePage(cur.Sections, canon) {
			out = cur
			return nil
		}
		// The WHERE on the generation decides between two savers.
		if out, err = storePage(ctx, tx, name, canon, base, actor.UserID); err != nil {
			return err
		}
		changed = true
		// Without the texts, which would not fit the metadata limit (16 KiB).
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.app_page_changed").Target("app_page", name).
			With("generation", out.Generation).With("sections", len(out.Sections)))
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.log.InfoContext(ctx, "app page saved", slog.String("page", name), slog.Int64("generation", out.Generation), slog.Int("sections", len(out.Sections)))
	}
	return out, nil
}
