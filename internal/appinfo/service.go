package appinfo

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Service reads and changes the record (API process).
type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// NewService returns the service.
func NewService(pool *pgxpool.Pool, log *slog.Logger) *Service {
	return &Service{pool: pool, log: log}
}

// SaveRequest is a complete new content.
type SaveRequest struct {
	// BaseGeneration is the generation the caller edited.
	BaseGeneration int64
	Content        Content
	// KeepLogin keeps the stored notice and banner; Content.Login is then
	// ignored (a client from before ADR-0050 does not send them).
	KeepLogin bool
	// KeepHome does the same for the main screen's banner and Content.Home
	// (ADR-0051).
	KeepHome bool
}

// Public returns the content the apps are shown now, without a notice or
// banner that has ended (no permission: the endpoint is public), or nil
// when the record does not exist.
func (s *Service) Public(ctx context.Context) (*Content, error) {
	r, err := Load(ctx, s.pool)
	if err != nil || r == nil {
		return nil, err
	}
	now := time.Now()
	r.Login, r.Home = r.Login.At(now), r.Home.At(now)
	return &r.Content, nil
}

// Get returns the record (app:read).
func (s *Service) Get(ctx context.Context, actor *authctx.Principal) (*Record, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	r, err := Load(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, ErrMissing
	}
	return r, nil
}

// Save replaces the content (app:write) if req.BaseGeneration is the
// current generation (ErrStale otherwise), and audits the change in the
// same transaction. Saving the current values again changes nothing: no
// new generation, no audit entry.
func (s *Service) Save(ctx context.Context, actor *authctx.Principal, req SaveRequest) (*Record, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if req.KeepLogin {
		req.Content.Login = Login{}
	}
	if req.KeepHome {
		req.Content.Home = Home{}
	}
	canon, err := Normalize(req.Content)
	if err != nil {
		return nil, err
	}
	var out *Record
	var fields []string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lock(ctx, tx); err != nil {
			return err
		}
		cur, err := Load(ctx, tx)
		switch {
		case err != nil:
			return err
		case cur == nil:
			return ErrMissing
		case req.BaseGeneration != cur.Generation:
			return ErrStale
		}
		if req.KeepLogin {
			canon.Login = cur.Login
		}
		if req.KeepHome {
			canon.Home = cur.Home
		}
		if fields = changedFields(cur.Content, canon); len(fields) == 0 {
			out = cur
			return nil
		}
		if out, err = store(ctx, tx, canon, cur.Generation, cur.Generation+1, actor.UserID); err != nil {
			return err
		}
		// Only the names: the values are public, but up to six links of
		// 2048 bytes, old and new, would not fit the audit log's 16 KiB
		// metadata limit.
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.app_info_changed").Target("app_info", DefaultName).
			With("generation", out.Generation).With("fields", fields))
	})
	if err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		s.log.InfoContext(ctx, "app info saved", slog.Int64("generation", out.Generation), slog.Any("fields", fields))
	}
	return out, nil
}
