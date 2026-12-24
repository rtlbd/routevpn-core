// Package billing keeps the financial record: invoices with their line
// items, and the append-only transaction ledger (money received and
// returned). Amounts are integer minor units. Invoices and ledger rows are
// written by the payments module inside its transactions; this package
// owns their shape, invariants and reads.
//
// Design: docs/modules/billing.md.
package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Invoice statuses.
const (
	InvoiceOpen     = "open"
	InvoicePaid     = "paid"
	InvoiceVoid     = "void"
	InvoiceRefunded = "refunded"
)

// Errors.
var (
	ErrNotFound      = errors.New("billing: invoice not found")
	ErrNoPrice       = errors.New("billing: the plan has no price in this currency")
	ErrInvalidAmount = errors.New("billing: invalid amount")
)

// Line is one invoice item.
type Line struct {
	Kind         string
	PlanID       *uuid.UUID
	Description  string
	Quantity     int
	UnitMinor    int64
	AmountMinor  int64
	DurationDays *int
}

// Invoice is what a customer owes for one purchase.
type Invoice struct {
	ID         uuid.UUID
	Number     int64
	UserID     uuid.UUID
	Status     string
	Currency   string
	TotalMinor int64
	CreatedAt  time.Time
	UpdatedAt  time.Time
	PaidAt     *time.Time
	VoidedAt   *time.Time
	RefundedAt *time.Time
	Lines      []Line
}

// PlanLine returns the plan line (every invoice today has exactly one).
func (i *Invoice) PlanLine() *Line {
	for k := range i.Lines {
		if i.Lines[k].Kind == "plan" {
			return &i.Lines[k]
		}
	}
	return nil
}

// Price returns the plan's price in currency.
func Price(p *plans.Plan, currency string) (int64, error) {
	for _, pr := range p.Prices {
		if pr.Currency == currency {
			return pr.AmountMinor, nil
		}
	}
	return 0, ErrNoPrice
}

const invoiceColumns = `id, number, user_id, status, currency, total_minor, created_at, updated_at, paid_at, voided_at, refunded_at`

func scanInvoice(row pgx.Row) (*Invoice, error) {
	var i Invoice
	if err := row.Scan(&i.ID, &i.Number, &i.UserID, &i.Status, &i.Currency, &i.TotalMinor, &i.CreatedAt, &i.UpdatedAt,
		&i.PaidAt, &i.VoidedAt, &i.RefundedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &i, nil
}

func loadLines(ctx context.Context, db database.DBTX, inv *Invoice) error {
	rows, err := db.Query(ctx, `SELECT kind, plan_id, description, quantity, unit_minor, amount_minor, duration_days
		FROM invoice_lines WHERE invoice_id = $1 ORDER BY id`, inv.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	inv.Lines = []Line{}
	for rows.Next() {
		var l Line
		if err := rows.Scan(&l.Kind, &l.PlanID, &l.Description, &l.Quantity, &l.UnitMinor, &l.AmountMinor, &l.DurationDays); err != nil {
			return err
		}
		inv.Lines = append(inv.Lines, l)
	}
	return rows.Err()
}

// CreatePlanInvoice creates an open invoice for one term of the plan at the
// customer's price in currency (their own price, else the plan's; PriceFor),
// in tx.
func CreatePlanInvoice(ctx context.Context, tx pgx.Tx, userID uuid.UUID, p *plans.Plan, currency string) (*Invoice, error) {
	price, _, err := PriceFor(ctx, tx, userID, p, currency)
	if err != nil {
		return nil, err
	}
	return createPlanInvoice(ctx, tx, userID, p, currency, price, p.DurationDays, fmt.Sprintf("%s, %d days", p.Name, p.DurationDays))
}

// maxLineDays is the longest term an invoice line can name.
const maxLineDays = 3660

// CreateChangeInvoice creates an open invoice for the change to p from the
// plan named from (ADR-0056): amountMinor for the days left.
func CreateChangeInvoice(ctx context.Context, tx pgx.Tx, userID uuid.UUID, p *plans.Plan, currency, from string, amountMinor int64, days int) (*Invoice, error) {
	days = min(days, maxLineDays)
	return createPlanInvoice(ctx, tx, userID, p, currency, amountMinor, days, fmt.Sprintf("%s instead of %s, %d days", p.Name, from, days))
}

func createPlanInvoice(ctx context.Context, tx pgx.Tx, userID uuid.UUID, p *plans.Plan, currency string, price int64, days int, desc string) (*Invoice, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	inv, err := scanInvoice(tx.QueryRow(ctx, `INSERT INTO invoices (id, user_id, currency, total_minor) VALUES ($1, $2, $3, $4)
		RETURNING `+invoiceColumns, id, userID, currency, price))
	if err != nil {
		return nil, err
	}
	// invoice_lines.description is at most 200 characters (PostgreSQL
	// length() counts characters): cut on a character boundary, never inside
	// a multi-byte one, or a long Bangla plan name would be invalid UTF-8.
	if r := []rune(desc); len(r) > 200 {
		desc = string(r[:200])
	}
	if _, err := tx.Exec(ctx, `INSERT INTO invoice_lines (invoice_id, kind, plan_id, description, quantity, unit_minor, amount_minor, duration_days)
		VALUES ($1, 'plan', $2, $3, 1, $4, $4, $5)`, inv.ID, p.ID, desc, price, days); err != nil {
		return nil, err
	}
	return inv, loadLines(ctx, tx, inv)
}

// Get loads an invoice with its lines.
func Get(ctx context.Context, db database.DBTX, id uuid.UUID) (*Invoice, error) {
	inv, err := scanInvoice(db.QueryRow(ctx, `SELECT `+invoiceColumns+` FROM invoices WHERE id = $1`, id))
	if err != nil {
		return nil, err
	}
	return inv, loadLines(ctx, db, inv)
}

// Lock loads an invoice with its lines and locks it until tx ends.
func Lock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Invoice, error) {
	inv, err := scanInvoice(tx.QueryRow(ctx, `SELECT `+invoiceColumns+` FROM invoices WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	return inv, loadLines(ctx, tx, inv)
}

// SetStatus moves a locked invoice to paid (from open or void), void (from
// open) or refunded (from paid).
func SetStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) error {
	var q string
	switch status {
	case InvoicePaid:
		// A void invoice (its checkout expired) is paid by a late payment.
		q = `UPDATE invoices SET status = 'paid', paid_at = now(), voided_at = NULL WHERE id = $1 AND status IN ('open', 'void')`
	case InvoiceVoid:
		q = `UPDATE invoices SET status = 'void', voided_at = now() WHERE id = $1 AND status = 'open'`
	case InvoiceRefunded:
		q = `UPDATE invoices SET status = 'refunded', refunded_at = now() WHERE id = $1 AND status = 'paid'`
	default:
		return fmt.Errorf("billing: invalid invoice status %q", status)
	}
	tag, err := tx.Exec(ctx, q, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("billing: invoice %s cannot become %s", id, status)
	}
	return nil
}

// Transaction kinds.
const (
	KindPayment = "payment"
	KindRefund  = "refund"
)

// Transaction is one ledger row.
type Transaction struct {
	ID          int64
	UserID      uuid.UUID
	InvoiceID   uuid.UUID
	PaymentID   uuid.UUID
	Kind        string
	AmountMinor int64
	Currency    string
	Description string
	ActorID     *uuid.UUID
	CreatedAt   time.Time
}

// Record appends a ledger row in tx (payments: >= 0, refunds: < 0).
func Record(ctx context.Context, tx pgx.Tx, t Transaction) (*Transaction, error) {
	switch {
	case t.Kind == KindPayment && t.AmountMinor >= 0, t.Kind == KindRefund && t.AmountMinor < 0:
	default:
		return nil, ErrInvalidAmount
	}
	err := tx.QueryRow(ctx, `INSERT INTO transactions (user_id, invoice_id, payment_id, kind, amount_minor, currency, description, actor_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id, created_at`,
		t.UserID, t.InvoiceID, t.PaymentID, t.Kind, t.AmountMinor, t.Currency, t.Description, t.ActorID).Scan(&t.ID, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Filter narrows listings. Zero values match everything.
type Filter struct {
	UserID uuid.UUID
	Status string
	// Before is a keyset cursor (an ID from the previous page).
	BeforeID uuid.UUID
	Before   int64 // transactions
	Limit    int
}

// MaxListed bounds listings.
const MaxListed = 200

func limitOf(n int) int {
	if n <= 0 || n > MaxListed {
		return MaxListed
	}
	return n
}

// ListInvoices returns invoices newest first, with their lines.
func ListInvoices(ctx context.Context, db database.DBTX, f Filter) ([]*Invoice, error) {
	rows, err := db.Query(ctx, `SELECT `+invoiceColumns+` FROM invoices
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR user_id = $1)
		  AND ($2 = '' OR status = $2)
		  AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR id < $3)
		ORDER BY id DESC LIMIT $4`, f.UserID, f.Status, f.BeforeID, limitOf(f.Limit))
	if err != nil {
		return nil, err
	}
	var out []*Invoice
	for rows.Next() {
		inv, err := scanInvoice(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, inv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, inv := range out {
		if err := loadLines(ctx, db, inv); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []*Invoice{}
	}
	return out, nil
}

// ListTransactions returns ledger rows newest first.
func ListTransactions(ctx context.Context, db database.DBTX, f Filter) ([]*Transaction, error) {
	rows, err := db.Query(ctx, `SELECT id, user_id, invoice_id, payment_id, kind, amount_minor, currency, description, actor_id, created_at
		FROM transactions
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR user_id = $1)
		  AND ($2 = 0 OR id < $2)
		ORDER BY id DESC LIMIT $3`, f.UserID, f.Before, limitOf(f.Limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Transaction{}
	for rows.Next() {
		var t Transaction
		if err := rows.Scan(&t.ID, &t.UserID, &t.InvoiceID, &t.PaymentID, &t.Kind, &t.AmountMinor, &t.Currency, &t.Description,
			&t.ActorID, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// Discrepancy is an invoice or a payment whose ledger rows do not match
// its state. PaymentID is set for payment-level discrepancies.
type Discrepancy struct {
	InvoiceID uuid.UUID
	PaymentID *uuid.UUID
	Status    string
	Net       int64
	Reason    string
}

// Reconcile checks the money ledger against invoices and payments. It
// returns every discrepancy; an empty list means the books balance.
//
// Per invoice:
//   - every row is in the invoice's currency;
//   - open and void invoices have no payment rows;
//   - paid and refunded invoices have exactly one;
//   - a refunded invoice nets to zero, and no invoice nets below zero.
//
// Per payment:
//   - a succeeded or refunded payment has one payment row equal to
//     received_minor, and refund rows summing to -refunded_minor;
//   - any other payment (pending, failed, review, or returned: never
//     applied) has no rows.
func Reconcile(ctx context.Context, db database.DBTX) ([]Discrepancy, error) {
	rows, err := db.Query(ctx, `
		SELECT i.id, i.status, COALESCE(sum(t.amount_minor), 0),
		       count(t.id) FILTER (WHERE t.kind = 'payment'),
		       count(t.id) FILTER (WHERE t.currency <> i.currency)
		FROM invoices i LEFT JOIN transactions t ON t.invoice_id = i.id
		GROUP BY i.id, i.status`)
	if err != nil {
		return nil, err
	}
	out := []Discrepancy{}
	for rows.Next() {
		var d Discrepancy
		var payments, foreign int64
		if err := rows.Scan(&d.InvoiceID, &d.Status, &d.Net, &payments, &foreign); err != nil {
			rows.Close()
			return nil, err
		}
		switch {
		case foreign > 0:
			d.Reason = "ledger rows in another currency"
		case (d.Status == InvoiceOpen || d.Status == InvoiceVoid) && payments != 0:
			d.Reason = "payment recorded on an unpaid invoice"
		case (d.Status == InvoicePaid || d.Status == InvoiceRefunded) && payments != 1:
			d.Reason = "a settled invoice needs exactly one payment"
		case d.Status == InvoiceRefunded && d.Net != 0:
			d.Reason = "a refunded invoice must net to zero"
		case d.Net < 0:
			d.Reason = "more refunded than received"
		default:
			continue
		}
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = db.Query(ctx, `
		SELECT p.id, p.invoice_id, p.status, COALESCE(p.received_minor, 0), p.refunded_minor,
		       count(t.id) FILTER (WHERE t.kind = 'payment'),
		       COALESCE(sum(t.amount_minor) FILTER (WHERE t.kind = 'payment'), 0),
		       COALESCE(-sum(t.amount_minor) FILTER (WHERE t.kind = 'refund'), 0),
		       count(t.id)
		FROM payments p LEFT JOIN transactions t ON t.payment_id = p.id
		GROUP BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Discrepancy
		var id uuid.UUID
		var received, refunded, paidRows, paid, refundedRows, all int64
		if err := rows.Scan(&id, &d.InvoiceID, &d.Status, &received, &refunded, &paidRows, &paid, &refundedRows, &all); err != nil {
			return nil, err
		}
		d.PaymentID, d.Net = &id, paid-refundedRows
		applied := d.Status == "succeeded" || d.Status == "refunded"
		switch {
		case applied && (paidRows != 1 || paid != received):
			d.Reason = "the payment row does not match the amount received"
		case applied && refundedRows != refunded:
			d.Reason = "refund rows do not match the amount refunded"
		case !applied && all != 0:
			d.Reason = "ledger rows for a payment that was never applied"
		default:
			continue
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
