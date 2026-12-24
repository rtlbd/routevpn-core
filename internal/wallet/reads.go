package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// MaxListed bounds listings.
const MaxListed = 200

func limitOf(n int) int {
	if n <= 0 || n > MaxListed {
		return MaxListed
	}
	return n
}

// Topup is money a customer says they sent, or staff received.
type Topup struct {
	ID           uuid.UUID
	UserID       uuid.UUID
	Method       string
	Reference    string
	AmountMinor  int64
	Currency     string
	Status       string
	RejectReason *string
	RecordedBy   *uuid.UUID
	DecidedBy    *uuid.UUID
	DecidedAt    *time.Time
	CreatedAt    time.Time
}

const topupColumns = `t.id, t.user_id, t.method, t.reference, t.amount_minor, t.currency, t.status, t.reject_reason, t.recorded_by,
	t.decided_by, t.decided_at, t.created_at`

func (t *Topup) fields() []any {
	return []any{&t.ID, &t.UserID, &t.Method, &t.Reference, &t.AmountMinor, &t.Currency, &t.Status, &t.RejectReason, &t.RecordedBy,
		&t.DecidedBy, &t.DecidedAt, &t.CreatedAt}
}

func scanTopup(row pgx.Row) (*Topup, error) {
	var t Topup
	if err := row.Scan(t.fields()...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("wallet: read top-up: %w", err)
	}
	return &t, nil
}

// AdminTopup is a top-up as staff see it.
type AdminTopup struct {
	Topup
	// UserEmail is nil for an account opened with a scratch card, which
	// UserCardLast4 names instead.
	UserEmail     *string
	UserCardLast4 *string
	// BalanceMinor is the customer's balance now.
	BalanceMinor int64
}

const adminTopupQuery = `SELECT ` + topupColumns + `,
	CASE WHEN u.kind <> 'card' THEN u.email END,
	CASE WHEN u.kind = 'card' THEN (SELECT c.code_hint FROM cards c WHERE c.redeemed_by = u.id ORDER BY c.redeemed_at, c.id LIMIT 1) END,
	COALESCE(w.balance_minor, 0)
	FROM wallet_topups t JOIN users u ON u.id = t.user_id LEFT JOIN customer_wallets w ON w.user_id = t.user_id`

func scanAdminTopup(row pgx.Row) (*AdminTopup, error) {
	var t AdminTopup
	if err := row.Scan(append(t.fields(), &t.UserEmail, &t.UserCardLast4, &t.BalanceMinor)...); err != nil {
		return nil, fmt.Errorf("wallet: read top-up: %w", err)
	}
	return &t, nil
}

func getAdminTopup(ctx context.Context, db database.DBTX, id uuid.UUID) (*AdminTopup, error) {
	return scanAdminTopup(db.QueryRow(ctx, adminTopupQuery+` WHERE t.id = $1`, id))
}

// Transaction is one row of a wallet's ledger. Description, Reference and
// the actor are for staff only.
type Transaction struct {
	ID           int64
	Kind         string
	AmountMinor  int64
	BalanceAfter int64
	Currency     string
	// Method and Reference are the top-up's.
	Method    *string
	Reference *string
	// PlanName and InvoiceID are those of a purchase or its refund.
	PlanName    *string
	InvoiceID   *uuid.UUID
	Description string
	ActorID     *uuid.UUID
	// ActorEmail is nil for the customer themselves and for the system.
	ActorEmail *string
	CreatedAt  time.Time
}

// Automatic reports a purchase the automatic renewal made (ADR-0055): the
// only purchases without an actor.
func (t *Transaction) Automatic() bool { return t.Kind == KindPurchase && t.ActorID == nil }

const transactionQuery = `SELECT t.id, t.kind, t.amount_minor, t.balance_after, t.currency, u.method, u.reference,
	(SELECT pl.name FROM invoice_lines l JOIN plans pl ON pl.id = l.plan_id WHERE l.invoice_id = p.invoice_id ORDER BY l.id LIMIT 1),
	p.invoice_id, t.description, t.actor_id, a.email, t.created_at
	FROM customer_wallet_transactions t
	LEFT JOIN wallet_topups u ON u.id = t.topup_id
	LEFT JOIN payments p ON p.id = t.payment_id
	LEFT JOIN users a ON a.id = t.actor_id AND a.id <> t.user_id`

func scanTransaction(row pgx.Row) (*Transaction, error) {
	var t Transaction
	if err := row.Scan(&t.ID, &t.Kind, &t.AmountMinor, &t.BalanceAfter, &t.Currency, &t.Method, &t.Reference, &t.PlanName, &t.InvoiceID,
		&t.Description, &t.ActorID, &t.ActorEmail, &t.CreatedAt); err != nil {
		return nil, fmt.Errorf("wallet: read ledger row: %w", err)
	}
	return &t, nil
}

func getTransaction(ctx context.Context, db database.DBTX, id int64) (*Transaction, error) {
	return scanTransaction(db.QueryRow(ctx, transactionQuery+` WHERE t.id = $1`, id))
}

func collect[T any](rows pgx.Rows, err error, scan func(pgx.Row) (*T, error)) ([]*T, error) {
	if err != nil {
		return nil, fmt.Errorf("wallet: list: %w", err)
	}
	defer rows.Close()
	out := []*T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func transactions(ctx context.Context, db database.DBTX, userID uuid.UUID, before int64, limit int) ([]*Transaction, error) {
	rows, err := db.Query(ctx, transactionQuery+` WHERE t.user_id = $1 AND ($2 = 0 OR t.id < $2) ORDER BY t.id DESC LIMIT $3`,
		userID, before, limitOf(limit))
	return collect(rows, err, scanTransaction)
}

// Balance returns a customer's balance; 0 without a wallet. Under the
// customer's user row lock it cannot change until the transaction ends.
func (Ledger) Balance(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error) {
	var b int64
	err := db.QueryRow(ctx, `SELECT balance_minor FROM customer_wallets WHERE user_id = $1`, userID).Scan(&b)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("wallet: read balance: %w", err)
	}
	return b, nil
}

// Pending returns the sum of a customer's top-ups that wait for approval.
func (Ledger) Pending(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error) {
	var sum int64
	if err := db.QueryRow(ctx, `SELECT COALESCE(sum(amount_minor), 0)::bigint FROM wallet_topups WHERE user_id = $1 AND status = 'pending'`,
		userID).Scan(&sum); err != nil {
		return 0, fmt.Errorf("wallet: read pending top-ups: %w", err)
	}
	return sum, nil
}

// Settings are the numbers customers send money to; nil: the method is not
// on offer.
type Settings struct {
	BkashNumber *string
	NagadNumber *string
	UpdatedAt   *time.Time
	UpdatedBy   *uuid.UUID
}

// Number returns where to send money with a method.
func (s *Settings) Number(method string) *string {
	switch method {
	case MethodBkash:
		return s.BkashNumber
	case MethodNagad:
		return s.NagadNumber
	}
	return nil
}

func readSettings(ctx context.Context, db database.DBTX, lock string) (*Settings, error) {
	var s Settings
	if err := db.QueryRow(ctx, `SELECT bkash_number, nagad_number, updated_at, updated_by FROM wallet_settings`+lock).
		Scan(&s.BkashNumber, &s.NagadNumber, &s.UpdatedAt, &s.UpdatedBy); err != nil {
		return nil, fmt.Errorf("wallet: read settings: %w", err)
	}
	return &s, nil
}

// Wallet is the caller's balance and how to add to it.
type Wallet struct {
	BalanceMinor int64
	Settings     Settings
}

// Get returns the caller's wallet.
func (s *Service) Get(ctx context.Context, p *authctx.Principal) (*Wallet, error) {
	balance, err := s.Balance(ctx, s.pool, p.UserID)
	if err != nil {
		return nil, err
	}
	set, err := readSettings(ctx, s.pool, "")
	if err != nil {
		return nil, err
	}
	return &Wallet{BalanceMinor: balance, Settings: *set}, nil
}

// Transactions returns the caller's ledger, newest first, before the row
// ID before (0: the first page).
func (s *Service) Transactions(ctx context.Context, p *authctx.Principal, before int64, limit int) ([]*Transaction, error) {
	return transactions(ctx, s.pool, p.UserID, before, limit)
}

// Filter narrows top-up listings. Zero values match everything.
type Filter struct {
	UserID   uuid.UUID
	Status   string
	BeforeID uuid.UUID
	Limit    int
}

const topupFilter = ` WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR t.user_id = $1) AND ($2 = '' OR t.status = $2)
	AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR t.id < $3) ORDER BY t.id DESC LIMIT $4`

// Topups returns the caller's top-ups, newest first.
func (s *Service) Topups(ctx context.Context, p *authctx.Principal, status string, before uuid.UUID, limit int) ([]*Topup, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+topupColumns+` FROM wallet_topups t`+topupFilter, p.UserID, status, before, limitOf(limit))
	return collect(rows, err, scanTopup)
}

// AdminTopups lists top-ups, newest first (payments:read).
func (s *Service) AdminTopups(ctx context.Context, actor *authctx.Principal, f Filter) ([]*AdminTopup, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	rows, err := s.pool.Query(ctx, adminTopupQuery+topupFilter, f.UserID, f.Status, f.BeforeID, limitOf(f.Limit))
	return collect(rows, err, scanAdminTopup)
}

// Settings returns where customers send money (payments:read).
func (s *Service) Settings(ctx context.Context, actor *authctx.Principal) (*Settings, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return readSettings(ctx, s.pool, "")
}

// UserWallet returns an account's balance (payments:read).
func (s *Service) UserWallet(ctx context.Context, actor *authctx.Principal, userID uuid.UUID) (int64, error) {
	if !actor.Has(PermRead) {
		return 0, ErrForbidden
	}
	if _, err := users.GetByID(ctx, s.pool, userID); err != nil {
		return 0, err
	}
	return s.Balance(ctx, s.pool, userID)
}

// UserTransactions returns an account's ledger, newest first
// (payments:read).
func (s *Service) UserTransactions(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, before int64, limit int) ([]*Transaction, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if _, err := users.GetByID(ctx, s.pool, userID); err != nil {
		return nil, err
	}
	return transactions(ctx, s.pool, userID, before, limit)
}

// Summary is all wallets in numbers.
type Summary struct {
	PendingTopups     int64
	PendingMinor      int64
	BalanceMinor      int64
	ToppedUpToday     int64
	ToppedUpThisMonth int64
}

// Summary counts what waits, what customers hold, and what was credited
// today and this month in Bangladesh (payments:read).
func (s *Service) Summary(ctx context.Context, actor *authctx.Principal) (*Summary, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	var out Summary
	if err := s.pool.QueryRow(ctx, `SELECT p.n, p.minor, (SELECT COALESCE(sum(balance_minor), 0)::bigint FROM customer_wallets), t.today, t.month
		FROM (SELECT count(*) AS n, COALESCE(sum(amount_minor), 0)::bigint AS minor FROM wallet_topups WHERE status = 'pending') p,
		     (SELECT COALESCE(sum(amount_minor) FILTER (WHERE created_at >= date_trunc('day', now(), 'Asia/Dhaka')), 0)::bigint AS today,
		             COALESCE(sum(amount_minor), 0)::bigint AS month
		      FROM customer_wallet_transactions WHERE kind = 'topup' AND created_at >= date_trunc('month', now(), 'Asia/Dhaka')) t`).
		Scan(&out.PendingTopups, &out.PendingMinor, &out.BalanceMinor, &out.ToppedUpToday, &out.ToppedUpThisMonth); err != nil {
		return nil, fmt.Errorf("wallet: summary: %w", err)
	}
	return &out, nil
}
