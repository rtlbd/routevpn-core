package reseller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Customer is an account that belongs to a reseller.
type Customer struct {
	UserID    uuid.UUID
	Email     string
	Status    users.Status
	CreatedAt time.Time
}

// ListedCustomer is a customer with the plan they have now.
type ListedCustomer struct {
	Customer
	// Plan is the current subscription (active or suspended), nil without one.
	Plan *CustomerPlan
	// LastEndedAt is when the last subscription ended, for a customer
	// without a current one who had one before.
	LastEndedAt *time.Time
}

// CustomerPlan is what a listing shows of a customer's subscription.
type CustomerPlan struct {
	PlanID   uuid.UUID
	PlanName string
	Status   string
	EndsAt   time.Time
}

// Terms a listing of customers can be narrowed to. Each leaves out deleted
// accounts; without one ("") every linked account is listed.
const (
	// TermAny is every customer, newest first.
	TermAny = "any"
	// TermEnding is customers whose current subscription ends within
	// EndingWithin, the first to end first.
	TermEnding = "ending"
	// TermNone is customers without a current subscription, newest first.
	TermNone = "none"
)

// EndingWithin is how far ahead TermEnding looks.
const EndingWithin = 7 * 24 * time.Hour

// CustomerFilter selects customers for a listing.
type CustomerFilter struct {
	// Query is a case-insensitive part of the e-mail address ("" for any).
	Query string
	// Term is TermAny, TermEnding, TermNone or "".
	Term string
	// After is the cursor of the page to return (nil: the first).
	After *CustomerCursor
	// Limit is the page size (1-MaxListed; otherwise MaxListed).
	Limit int
}

// CustomerCursor is the position after which the next page starts (keyset
// pagination): when the last customer was added, or its subscription ends
// (TermEnding), and its ID.
type CustomerCursor struct {
	Term string    `json:"t"`
	At   time.Time `json:"a"`
	ID   uuid.UUID `json:"id"`
}

// customerFrom joins a reseller's customers to their account and current
// subscription. $1 is the reseller.
const customerFrom = ` FROM reseller_customers rc JOIN users u ON u.id = rc.user_id
	LEFT JOIN subscriptions s ON s.user_id = rc.user_id AND s.status IN ('active', 'suspended')
	WHERE rc.reseller_id = $1`

// endingSQL is TermEnding's condition; %s is the parameter with EndingWithin.
const endingSQL = `s.ends_at <= now() + %s::interval`

func customer(ctx context.Context, db database.DBTX, resellerID, userID uuid.UUID) (*Customer, error) {
	var c Customer
	var status string
	err := db.QueryRow(ctx, `SELECT u.id, u.email, u.status, rc.created_at FROM reseller_customers rc JOIN users u ON u.id = rc.user_id
		WHERE rc.reseller_id = $1 AND rc.user_id = $2`, resellerID, userID).Scan(&c.UserID, &c.Email, &status, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCustomerNotFound
	}
	c.Status = users.Status(status)
	return &c, err
}

// Customer returns one of the caller's customers.
func (s *Service) Customer(ctx context.Context, p *authctx.Principal, userID uuid.UUID) (*Customer, *subscriptions.Subscription, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, nil, err
	}
	c, err := customer(ctx, s.pool, r.ID, userID)
	if err != nil {
		return nil, nil, err
	}
	sub, err := s.subs.Current(ctx, userID)
	return c, sub, err
}

func (f *CustomerFilter) validate() error {
	var fe []users.FieldError
	f.Query = strings.TrimSpace(f.Query)
	if utf8.RuneCountInString(f.Query) > MaxQueryLength || !utf8.ValidString(f.Query) || strings.IndexFunc(f.Query, unicode.IsControl) >= 0 {
		fe = append(fe, users.FieldError{Field: "q", Reason: fmt.Sprintf("must be at most %d characters without control characters", MaxQueryLength)})
	}
	switch f.Term {
	case "", TermAny, TermEnding, TermNone:
		if c := f.After; c != nil && (c.Term != f.Term || c.ID == uuid.Nil || c.At.IsZero()) {
			fe = append(fe, users.FieldError{Field: "cursor", Reason: "is not a cursor of this listing"})
		}
	default:
		fe = append(fe, users.FieldError{Field: "term", Reason: "must be any, ending or none"})
	}
	if len(fe) > 0 {
		return &users.ValidationError{Fields: fe}
	}
	return nil
}

// customers returns one page of a reseller's customers and the cursor of
// the next page (nil on the last).
func customers(ctx context.Context, db database.DBTX, resellerID uuid.UUID, f CustomerFilter) ([]*ListedCustomer, *CustomerCursor, error) {
	if err := f.validate(); err != nil {
		return nil, nil, err
	}
	args := []any{resellerID}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	q := `SELECT u.id, u.email, u.status, rc.created_at, s.plan_id, s.plan_name, s.status, s.ends_at,
		CASE WHEN s.id IS NULL THEN (SELECT max(e.ended_at) FROM subscriptions e WHERE e.user_id = rc.user_id) END` + customerFrom
	if f.Term != "" {
		q += ` AND u.status <> 'deleted'`
	}
	switch f.Term {
	case TermEnding:
		q += ` AND ` + fmt.Sprintf(endingSQL, arg(EndingWithin))
	case TermNone:
		q += ` AND s.id IS NULL`
	}
	if f.Query != "" {
		q += ` AND u.email ILIKE ` + arg("%"+escapeLike(f.Query)+"%") + ` ESCAPE '\'`
	}
	order := `rc.created_at DESC, rc.user_id`
	if f.Term == TermEnding {
		order = `s.ends_at, rc.user_id`
	}
	if c := f.After; c != nil {
		at, id := arg(c.At), arg(c.ID)
		if f.Term == TermEnding {
			q += fmt.Sprintf(` AND (s.ends_at, rc.user_id) > (%s, %s)`, at, id)
		} else {
			q += fmt.Sprintf(` AND rc.created_at <= %[1]s AND (rc.created_at < %[1]s OR rc.user_id > %[2]s)`, at, id)
		}
	}
	limit := limitOf(f.Limit)
	rows, err := db.Query(ctx, q+` ORDER BY `+order+` LIMIT `+arg(limit+1), args...)
	if err != nil {
		return nil, nil, fmt.Errorf("reseller: customers: %w", err)
	}
	defer rows.Close()
	out := []*ListedCustomer{}
	for rows.Next() {
		var c ListedCustomer
		var status string
		var planID *uuid.UUID
		var name, subStatus *string
		var ends *time.Time
		if err := rows.Scan(&c.UserID, &c.Email, &status, &c.CreatedAt, &planID, &name, &subStatus, &ends, &c.LastEndedAt); err != nil {
			return nil, nil, fmt.Errorf("reseller: customers: %w", err)
		}
		c.Status = users.Status(status)
		if planID != nil {
			c.Plan = &CustomerPlan{PlanID: *planID, PlanName: *name, Status: *subStatus, EndsAt: *ends}
		}
		out = append(out, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("reseller: customers: %w", err)
	}
	if len(out) <= limit {
		return out, nil, nil
	}
	out = out[:limit]
	last := out[limit-1]
	next := &CustomerCursor{Term: f.Term, At: last.CreatedAt, ID: last.UserID}
	if f.Term == TermEnding {
		next.At = last.Plan.EndsAt
	}
	return out, next, nil
}

// Customers lists the caller's customers.
func (s *Service) Customers(ctx context.Context, p *authctx.Principal, f CustomerFilter) ([]*ListedCustomer, *CustomerCursor, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, nil, err
	}
	return customers(ctx, s.pool, r.ID, f)
}

// AdminCustomers lists a reseller's customers (resellers:read).
func (s *Service) AdminCustomers(ctx context.Context, actor *authctx.Principal, id uuid.UUID, f CustomerFilter) ([]*ListedCustomer, *CustomerCursor, error) {
	if !actor.Has(PermRead) {
		return nil, nil, ErrForbidden
	}
	if _, err := get(ctx, s.pool, id); err != nil {
		return nil, nil, err
	}
	return customers(ctx, s.pool, id, f)
}

// TimeZone is where a month of Business starts.
const TimeZone = "Asia/Dhaka"

// Business is a reseller's customers and money at a glance.
type Business struct {
	Currency  string
	Customers CustomerCounts
	// Month is the current calendar month in TimeZone, LastMonth the whole
	// one before it.
	Month, LastMonth MonthTotals
}

// CustomerCounts counts a reseller's customers, without deleted accounts;
// each equals the length of the listing with that term.
type CustomerCounts struct {
	Total, Ending, WithoutPlan int64
}

// MonthTotals sums the purchases of a month from the wallet ledger.
type MonthTotals struct {
	// PlansMinor and CardsMinor are what the terms sold and the cards
	// bought cost the reseller.
	PlansMinor, CardsMinor int64
	// MarginMinor is what they earn at the suggested retail prices;
	// purchases without one count as nothing.
	MarginMinor int64
}

// SpentMinor is everything the month's purchases cost.
func (m MonthTotals) SpentMinor() int64 { return m.PlansMinor + m.CardsMinor }

func business(ctx context.Context, db database.DBTX, r *Reseller) (*Business, error) {
	out := Business{Currency: r.Currency}
	if err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE `+fmt.Sprintf(endingSQL, "$2")+`), count(*) FILTER (WHERE s.id IS NULL)`+
		customerFrom+` AND u.status <> 'deleted'`, r.ID, EndingWithin).
		Scan(&out.Customers.Total, &out.Customers.Ending, &out.Customers.WithoutPlan); err != nil {
		return nil, fmt.Errorf("reseller: count customers: %w", err)
	}
	m, l := &out.Month, &out.LastMonth
	if err := db.QueryRow(ctx, `WITH b AS (
			SELECT date_trunc('month', now(), $2) AS this, date_trunc('month', date_trunc('month', now(), $2) - interval '1 day', $2) AS last
		), t AS (
			SELECT kind = 'subscription' AS plan, created_at >= b.this AS this, -amount_minor AS cost, COALESCE(margin_minor, 0) AS margin
			FROM reseller_transactions, b
			WHERE reseller_id = $1 AND created_at >= b.last AND kind IN ('subscription', 'card_batch', 'voucher_batch')
		)
		SELECT COALESCE(sum(cost) FILTER (WHERE this AND plan), 0)::bigint, COALESCE(sum(cost) FILTER (WHERE this AND NOT plan), 0)::bigint,
			COALESCE(sum(margin) FILTER (WHERE this), 0)::bigint,
			COALESCE(sum(cost) FILTER (WHERE NOT this AND plan), 0)::bigint, COALESCE(sum(cost) FILTER (WHERE NOT this AND NOT plan), 0)::bigint,
			COALESCE(sum(margin) FILTER (WHERE NOT this), 0)::bigint
		FROM t`, r.ID, TimeZone).
		Scan(&m.PlansMinor, &m.CardsMinor, &m.MarginMinor, &l.PlansMinor, &l.CardsMinor, &l.MarginMinor); err != nil {
		return nil, fmt.Errorf("reseller: month totals: %w", err)
	}
	return &out, nil
}

// Business sums up the caller's customers and purchases.
func (s *Service) Business(ctx context.Context, p *authctx.Principal) (*Business, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, err
	}
	return business(ctx, s.pool, r)
}

// AdminBusiness sums up a reseller's customers and purchases
// (resellers:read).
func (s *Service) AdminBusiness(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Business, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	r, err := get(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	return business(ctx, s.pool, r)
}
