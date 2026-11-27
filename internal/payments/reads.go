package payments

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Filter narrows payment listings. Zero values match everything.
type Filter struct {
	UserID   uuid.UUID
	Status   string
	Provider string
	BeforeID uuid.UUID
	Limit    int
}

// MaxListed bounds listings.
const MaxListed = 200

func (s *Service) list(ctx context.Context, f Filter) ([]*Payment, error) {
	limit := f.Limit
	if limit <= 0 || limit > MaxListed {
		limit = MaxListed
	}
	rows, err := s.pool.Query(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR user_id = $1)
		  AND ($2 = '' OR status = $2) AND ($3 = '' OR provider = $3)
		  AND ($4 = '00000000-0000-0000-0000-000000000000'::uuid OR id < $4)
		ORDER BY id DESC LIMIT $5`, f.UserID, f.Status, f.Provider, f.BeforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Payment{}
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetOwn returns one of the caller's payments.
func (s *Service) GetOwn(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*Payment, error) {
	pay, err := getPayment(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	if pay.UserID != p.UserID {
		return nil, ErrNotFound
	}
	return pay, nil
}

// ListOwn returns the caller's payments, newest first.
func (s *Service) ListOwn(ctx context.Context, p *authctx.Principal, before uuid.UUID, limit int) ([]*Payment, error) {
	return s.list(ctx, Filter{UserID: p.UserID, BeforeID: before, Limit: limit})
}

// InvoiceOwn returns one of the caller's invoices.
func (s *Service) InvoiceOwn(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*billing.Invoice, error) {
	inv, err := billing.Get(ctx, s.pool, id)
	if errors.Is(err, billing.ErrNotFound) || (err == nil && inv.UserID != p.UserID) {
		return nil, billing.ErrNotFound
	}
	return inv, err
}

// InvoicesOwn returns the caller's invoices, newest first.
func (s *Service) InvoicesOwn(ctx context.Context, p *authctx.Principal, before uuid.UUID, limit int) ([]*billing.Invoice, error) {
	return billing.ListInvoices(ctx, s.pool, billing.Filter{UserID: p.UserID, BeforeID: before, Limit: limit})
}

// TransactionsOwn returns the caller's ledger rows, newest first.
func (s *Service) TransactionsOwn(ctx context.Context, p *authctx.Principal, before int64, limit int) ([]*billing.Transaction, error) {
	return billing.ListTransactions(ctx, s.pool, billing.Filter{UserID: p.UserID, Before: before, Limit: limit})
}

// AdminList lists payments (payments:read).
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, f Filter) ([]*Payment, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return s.list(ctx, f)
}

// Event is a processed or pending webhook event of a payment.
type Event struct {
	ID              int64
	ProviderEventID string
	Type            string
	ReceivedAt      time.Time
	ProcessedAt     *time.Time
	Outcome         *string
}

// AdminGet returns a payment with its webhook events (payments:read).
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Payment, []Event, error) {
	if !actor.Has(PermRead) {
		return nil, nil, ErrForbidden
	}
	pay, err := getPayment(ctx, s.pool, id)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, provider_event_id, type, received_at, processed_at, outcome FROM payment_events
		WHERE payment_id = $1 OR (provider = $2 AND provider_ref = $3) ORDER BY id`, id, pay.Provider, pay.ProviderRef)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.ProviderEventID, &e.Type, &e.ReceivedAt, &e.ProcessedAt, &e.Outcome); err != nil {
			return nil, nil, err
		}
		events = append(events, e)
	}
	return pay, events, rows.Err()
}

// AdminInvoices lists invoices (payments:read).
func (s *Service) AdminInvoices(ctx context.Context, actor *authctx.Principal, f billing.Filter) ([]*billing.Invoice, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return billing.ListInvoices(ctx, s.pool, f)
}

// AdminInvoice returns one invoice (payments:read).
func (s *Service) AdminInvoice(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*billing.Invoice, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return billing.Get(ctx, s.pool, id)
}

// AdminTransactions lists ledger rows (payments:read).
func (s *Service) AdminTransactions(ctx context.Context, actor *authctx.Principal, f billing.Filter) ([]*billing.Transaction, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return billing.ListTransactions(ctx, s.pool, f)
}
