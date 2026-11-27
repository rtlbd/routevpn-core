// Package vouchers issues single-use prepaid codes for plan terms and
// redeems them.
//
// A code carries 128 random bits; only its SHA-256 is stored, and the
// plaintext is returned once, when the batch is created. Redemption is
// single-use under concurrency (a conditional update on an available
// voucher locked in the same transaction), rate limited per account and
// per address, and answers the same error for every code that cannot be
// redeemed, so guessing learns nothing.
//
// Design: docs/modules/vouchers.md.
package vouchers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "vouchers:read"
	PermWrite authctx.Permission = "vouchers:write"
)

// Limits.
const (
	MaxBatch     = 1000
	MinValidity  = time.Hour
	MaxValidity  = 5 * 365 * 24 * time.Hour
	maxNoteChars = 500
)

// Errors.
var (
	// ErrInvalidCode is returned for every code that cannot be redeemed
	// (malformed, unknown, redeemed, revoked or expired).
	ErrInvalidCode  = errors.New("vouchers: the code is not valid")
	ErrNotFound     = errors.New("vouchers: batch not found")
	ErrForbidden    = errors.New("vouchers: forbidden")
	ErrPlanArchived = errors.New("vouchers: the plan is archived")
)

var (
	ruleRedeemUser = ratelimit.Rule{Name: "vouchers.redeem.user", Limit: 10, Window: time.Hour}
	ruleRedeemIP   = ratelimit.Rule{Name: "vouchers.redeem.ip", Limit: 30, Window: time.Hour}
)

// Batch is a set of vouchers for one plan.
type Batch struct {
	ID         uuid.UUID
	PlanID     uuid.UUID
	ResellerID *uuid.UUID
	Count      int
	ExpiresAt  time.Time
	Note       *string
	CreatedBy  *uuid.UUID
	CreatedAt  time.Time
	RevokedAt  *time.Time
	// Counts by voucher status (filled by reads).
	Available, Redeemed, Revoked int
}

// Voucher is one code's state (never the code).
type Voucher struct {
	ID             uuid.UUID
	Hint           string
	Status         string
	RedeemedAt     *time.Time
	RedeemedBy     *uuid.UUID
	SubscriptionID *uuid.UUID
	RevokedAt      *time.Time
}

// Service implements voucher use cases.
type Service struct {
	pool     *pgxpool.Pool
	subs     *subscriptions.Service
	limiter  ratelimit.Hitter
	log      *slog.Logger
	redeemed prometheus.Counter
	rejected prometheus.Counter
}

// NewService returns the service; reg may be nil.
func NewService(pool *pgxpool.Pool, subs *subscriptions.Service, limiter ratelimit.Hitter, log *slog.Logger, reg prometheus.Registerer) (*Service, error) {
	s := &Service{pool: pool, subs: subs, limiter: limiter, log: log,
		redeemed: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vouchers", Name: "redeemed_total",
			Help: "Vouchers redeemed."}),
		rejected: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vouchers", Name: "rejected_total",
			Help: "Redemption attempts with a code that cannot be redeemed (guessing shows here)."}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{s.redeemed, s.rejected} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// NewBatch describes a batch to create.
type NewBatch struct {
	PlanID     uuid.UUID
	Count      int
	ExpiresAt  time.Time
	Note       string
	ResellerID *uuid.UUID
}

// BatchFieldErrors validates a batch request.
func (n *NewBatch) validate(now time.Time) error {
	var fe []users.FieldError
	if n.Count < 1 || n.Count > MaxBatch {
		fe = append(fe, users.FieldError{Field: "count", Reason: fmt.Sprintf("must be 1-%d", MaxBatch)})
	}
	if n.ExpiresAt.Before(now.Add(MinValidity)) || n.ExpiresAt.After(now.Add(MaxValidity)) {
		fe = append(fe, users.FieldError{Field: "expires_at", Reason: "must be between 1 hour and 5 years from now"})
	}
	n.Note = strings.TrimSpace(n.Note)
	if len(n.Note) > maxNoteChars || strings.IndexFunc(n.Note, unicode.IsControl) >= 0 {
		fe = append(fe, users.FieldError{Field: "note", Reason: "must be at most 500 characters without control characters"})
	}
	if len(fe) > 0 {
		return &users.ValidationError{Fields: fe}
	}
	return nil
}

// CreateBatchTx creates a batch and its codes in tx and returns the
// plaintext codes (display form). The plan must be active. The caller
// authorises and audits (administrators, or the reseller module, which
// debits the wallet in the same transaction).
func CreateBatchTx(ctx context.Context, tx pgx.Tx, n NewBatch, createdBy uuid.UUID) (*Batch, []string, error) {
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return nil, nil, err
	}
	if err := n.validate(now); err != nil {
		return nil, nil, err
	}
	p, err := plans.GetForShare(ctx, tx, n.PlanID)
	if err != nil {
		return nil, nil, err
	}
	if p.Status != plans.StatusActive {
		return nil, nil, ErrPlanArchived
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, nil, err
	}
	var note *string
	if n.Note != "" {
		note = &n.Note
	}
	b, err := scanBatch(tx.QueryRow(ctx, `INSERT INTO voucher_batches (id, plan_id, reseller_id, count, expires_at, note, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+batchColumns, id, n.PlanID, n.ResellerID, n.Count, n.ExpiresAt, note, createdBy))
	if err != nil {
		return nil, nil, err
	}
	codes := make([]string, 0, n.Count)
	hashes := make([][]byte, 0, n.Count)
	hints := make([]string, 0, n.Count)
	for range n.Count {
		c, err := newCode()
		if err != nil {
			return nil, nil, err
		}
		codes = append(codes, Display(c))
		hashes = append(hashes, hash(c))
		hints = append(hints, hint(c))
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vouchers (batch_id, code_hash, code_hint)
		SELECT $1, h, x FROM unnest($2::bytea[], $3::text[]) AS t(h, x)`, b.ID, hashes, hints); err != nil {
		return nil, nil, err
	}
	b.Available = n.Count
	return b, codes, nil
}

// CreateBatch creates an administrator's batch (vouchers:write). The codes
// are returned once and never stored.
func (s *Service) CreateBatch(ctx context.Context, actor *authctx.Principal, n NewBatch) (*Batch, []string, error) {
	if !actor.Has(PermWrite) {
		return nil, nil, ErrForbidden
	}
	n.ResellerID = nil
	var b *Batch
	var codes []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if b, codes, err = CreateBatchTx(ctx, tx, n, actor.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.voucher_batch_created").Target("voucher_batch", b.ID.String()).
			With("plan_id", n.PlanID.String()).With("count", n.Count).With("expires_at", b.ExpiresAt.UTC().Format(time.RFC3339)))
	})
	if err != nil {
		return nil, nil, err
	}
	return b, codes, nil
}

// Redemption is a redeemed voucher's result.
type Redemption struct {
	VoucherID    uuid.UUID
	Subscription *subscriptions.Subscription
	Created      bool
}

// Redeem applies a voucher code to the caller's account: a new
// subscription, or one more term of the current subscription to the same
// plan.
func (s *Service) Redeem(ctx context.Context, p *authctx.Principal, input string) (*Redemption, error) {
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRedeemUser, p.UserID.String()); err != nil {
		return nil, err
	}
	ip, _ := reqctx.ClientIP(ctx)
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRedeemIP, ratelimit.IPKey(ip)); err != nil {
		return nil, err
	}
	code, err := normalise(input)
	if err != nil {
		s.rejected.Inc()
		return nil, ErrInvalidCode
	}
	var out *Redemption
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The account is checked before the code, so this answer cannot
		// tell whether a code is valid.
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1`, p.UserID).Scan(&status); err != nil {
			return err
		}
		if status != string(users.StatusActive) {
			return subscriptions.ErrAccountNotEligible
		}
		var id, planID uuid.UUID
		var usable bool
		// An administrator's batch cannot be redeemed by the administrator
		// who created it: that would bypass the rule against granting
		// yourself a subscription. The answer is the uniform one.
		err := tx.QueryRow(ctx, `SELECT v.id, b.plan_id, v.status = 'available' AND b.revoked_at IS NULL AND b.expires_at > now()
			    AND NOT (b.reseller_id IS NULL AND b.created_by IS NOT DISTINCT FROM $2)
			FROM vouchers v JOIN voucher_batches b ON b.id = v.batch_id WHERE v.code_hash = $1 FOR UPDATE OF v`, hash(code), p.UserID).
			Scan(&id, &planID, &usable)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !usable) {
			return ErrInvalidCode
		}
		if err != nil {
			return err
		}
		f, err := s.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: p.UserID, PlanID: planID, Source: subscriptions.SourceVoucher,
			Actor: p, AllowArchived: true, Reason: "voucher " + id.String()})
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE vouchers SET status = 'redeemed', redeemed_at = now(), redeemed_by = $2, subscription_id = $3
			WHERE id = $1 AND status = 'available'`, id, p.UserID, f.Subscription.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrInvalidCode // cannot happen under the row lock; never redeem twice
		}
		if _, err := notifications.Notify(ctx, tx, p.UserID, notifications.VoucherRedeemed, id.String(), map[string]string{
			"plan_name": f.Subscription.PlanName, "ends_at": f.Subscription.EndsAt.UTC().Format(time.RFC3339),
		}); err != nil {
			return err
		}
		out = &Redemption{VoucherID: id, Subscription: f.Subscription, Created: f.Created}
		return audit.Record(ctx, tx, audit.User(p.UserID, "vouchers.redeemed").Target("voucher", id.String()).
			With("subscription_id", f.Subscription.ID.String()).With("created", f.Created))
	})
	if errors.Is(err, ErrInvalidCode) {
		s.rejected.Inc()
	}
	if err != nil {
		return nil, err
	}
	s.redeemed.Inc()
	return out, nil
}

// RevokeBatch revokes the batch's unredeemed vouchers (vouchers:write).
// Redeemed vouchers keep their effect. Reseller batches are not refunded.
func (s *Service) RevokeBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Batch, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Batch
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE voucher_batches SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, err := getBatch(ctx, tx, id); err != nil {
				return err
			}
		}
		n, err := tx.Exec(ctx, `UPDATE vouchers SET status = 'revoked', revoked_at = now() WHERE batch_id = $1 AND status = 'available'`, id)
		if err != nil {
			return err
		}
		if out, err = getBatch(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.voucher_batch_revoked").Target("voucher_batch", id.String()).
			With("revoked", n.RowsAffected()).With("reason", reason))
	})
	return out, err
}

const batchColumns = `id, plan_id, reseller_id, count, expires_at, note, created_by, created_at, revoked_at`

func scanBatch(row pgx.Row) (*Batch, error) {
	var b Batch
	if err := row.Scan(&b.ID, &b.PlanID, &b.ResellerID, &b.Count, &b.ExpiresAt, &b.Note, &b.CreatedBy, &b.CreatedAt, &b.RevokedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &b, nil
}

func counts(ctx context.Context, db database.DBTX, bs []*Batch) error {
	for _, b := range bs {
		if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'available'), count(*) FILTER (WHERE status = 'redeemed'),
			count(*) FILTER (WHERE status = 'revoked') FROM vouchers WHERE batch_id = $1`, b.ID).Scan(&b.Available, &b.Redeemed, &b.Revoked); err != nil {
			return err
		}
	}
	return nil
}

func getBatch(ctx context.Context, db database.DBTX, id uuid.UUID) (*Batch, error) {
	b, err := scanBatch(db.QueryRow(ctx, `SELECT `+batchColumns+` FROM voucher_batches WHERE id = $1`, id))
	if err != nil {
		return nil, err
	}
	return b, counts(ctx, db, []*Batch{b})
}

// MaxListed bounds batch listings.
const MaxListed = 200

// ListBatches returns batches newest first; resellerID narrows to one
// reseller's batches (uuid.Nil: all).
func ListBatches(ctx context.Context, db database.DBTX, resellerID, before uuid.UUID, limit int) ([]*Batch, error) {
	if limit <= 0 || limit > MaxListed {
		limit = MaxListed
	}
	rows, err := db.Query(ctx, `SELECT `+batchColumns+` FROM voucher_batches
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR reseller_id = $1)
		  AND ($2 = '00000000-0000-0000-0000-000000000000'::uuid OR id < $2)
		ORDER BY id DESC LIMIT $3`, resellerID, before, limit)
	if err != nil {
		return nil, err
	}
	var out []*Batch
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []*Batch{}
	}
	return out, counts(ctx, db, out)
}

// Vouchers returns a batch's vouchers (status only, never codes).
func Vouchers(ctx context.Context, db database.DBTX, batchID uuid.UUID) ([]*Voucher, error) {
	rows, err := db.Query(ctx, `SELECT id, code_hint, status, redeemed_at, redeemed_by, subscription_id, revoked_at
		FROM vouchers WHERE batch_id = $1 ORDER BY id`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Voucher{}
	for rows.Next() {
		var v Voucher
		if err := rows.Scan(&v.ID, &v.Hint, &v.Status, &v.RedeemedAt, &v.RedeemedBy, &v.SubscriptionID, &v.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, &v)
	}
	return out, rows.Err()
}

// AdminListBatches lists batches (vouchers:read).
func (s *Service) AdminListBatches(ctx context.Context, actor *authctx.Principal, resellerID, before uuid.UUID, limit int) ([]*Batch, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return ListBatches(ctx, s.pool, resellerID, before, limit)
}

// AdminGetBatch returns a batch with its vouchers (vouchers:read).
func (s *Service) AdminGetBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Batch, []*Voucher, error) {
	if !actor.Has(PermRead) {
		return nil, nil, ErrForbidden
	}
	b, err := getBatch(ctx, s.pool, id)
	if err != nil {
		return nil, nil, err
	}
	vs, err := Vouchers(ctx, s.pool, id)
	return b, vs, err
}
