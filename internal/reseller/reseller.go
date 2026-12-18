// Package reseller lets partners sell RouteVPN to their own customers from a
// prepaid wallet.
//
// An administrator creates a reseller from an existing account, assigns
// the plans it may sell at a wholesale price (in the wallet's currency) and
// credits the wallet. The reseller creates or invites customers (new
// accounts only, never existing ones), sells them plan terms and buys
// scratch card batches; every purchase debits the wallet at the wholesale
// price in the same transaction as what it buys, under a row lock on the reseller, and the
// wallet never goes negative (CHECK). Each balance change is a ledger row
// with the balance after it. A reseller sees and acts on its own customers
// only.
//
// Design: docs/modules/reseller.md.
package reseller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "resellers:read"
	PermWrite authctx.Permission = "resellers:write"
)

// Statuses.
const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
)

// MaxBalance bounds a wallet (minor units).
const MaxBalance = 1_000_000_000_000_000

// Errors.
var (
	ErrNotFound            = errors.New("reseller: not found")
	ErrForbidden           = errors.New("reseller: forbidden")
	ErrNotReseller         = errors.New("reseller: the account is not a reseller")
	ErrSuspended           = errors.New("reseller: the reseller is suspended")
	ErrExists              = errors.New("reseller: the account is already a reseller")
	ErrInsufficientBalance = errors.New("reseller: the wallet balance is too low")
	ErrPlanNotOffered      = errors.New("reseller: the plan is not offered to this reseller")
	ErrInvalidAmount       = errors.New("reseller: invalid amount")
	ErrCustomerNotFound    = errors.New("reseller: customer not found")
	ErrAccountInactive     = errors.New("reseller: the account must be active")
	ErrInvalidState        = errors.New("reseller: not allowed in the reseller's current state")
)

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

var ruleInvite = ratelimit.Rule{Name: "reseller.invite.reseller", Limit: 50, Window: time.Hour}

// Reseller is a partner with a wallet.
type Reseller struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Name          string
	Status        string
	Currency      string
	BalanceMinor  int64
	SuspendedAt   *time.Time
	SuspendReason *string
	CreatedBy     *uuid.UUID
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Plan is a plan a reseller may sell.
type Plan struct {
	PlanID       uuid.UUID
	PlanCode     string
	PlanName     string
	DurationDays int
	PlanStatus   string
	// WholesaleMinor and RetailMinor are the effective prices: the
	// reseller's own (Custom) if it has them, else the plan's default for
	// resellers in its currency (migration 00027).
	WholesaleMinor int64
	RetailMinor    *int64
	Custom         bool
	// DefaultWholesaleMinor and DefaultRetailMinor are the plan's default
	// (nil: the plan has no reseller price in this currency).
	DefaultWholesaleMinor *int64
	DefaultRetailMinor    *int64
}

// offersQuery selects the plans a reseller may sell with their effective
// prices: every plan with its own price for the reseller (reseller_plans),
// and every active plan with a default reseller price in the reseller's
// currency. $1 is the reseller, $2 its currency.
const offersQuery = `SELECT p.id, p.code, p.name, p.duration_days, p.status,
	COALESCE(rp.wholesale_minor, d.wholesale_minor),
	CASE WHEN rp.plan_id IS NOT NULL THEN rp.retail_minor ELSE d.retail_minor END,
	rp.plan_id IS NOT NULL, d.wholesale_minor, d.retail_minor
	FROM plans p
	LEFT JOIN reseller_plans rp ON rp.plan_id = p.id AND rp.reseller_id = $1
	LEFT JOIN plan_reseller_prices d ON d.plan_id = p.id AND d.currency = $2
	WHERE (rp.plan_id IS NOT NULL OR (d.plan_id IS NOT NULL AND p.status = 'active'))`

func scanOffer(row pgx.Row) (*Plan, error) {
	var pl Plan
	err := row.Scan(&pl.PlanID, &pl.PlanCode, &pl.PlanName, &pl.DurationDays, &pl.PlanStatus, &pl.WholesaleMinor, &pl.RetailMinor,
		&pl.Custom, &pl.DefaultWholesaleMinor, &pl.DefaultRetailMinor)
	return &pl, err
}

// Transaction is one wallet ledger row.
type Transaction struct {
	ID                 int64
	ResellerID         uuid.UUID
	Kind               string
	AmountMinor        int64
	BalanceAfter       int64
	Currency           string
	PlanID             *uuid.UUID
	Quantity           *int
	UnitWholesaleMinor *int64
	RetailMinor        *int64
	MarginMinor        *int64
	SubscriptionID     *uuid.UUID
	CustomerID         *uuid.UUID
	CardBatchID        *uuid.UUID
	Description        string
	ActorID            *uuid.UUID
	CreatedAt          time.Time
}

// Customer is an account that belongs to a reseller.
type Customer struct {
	UserID    uuid.UUID
	Email     string
	Status    users.Status
	CreatedAt time.Time
}

// Manager authorises administrative actions on a user (*users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Inviter creates customer accounts (*auth.Service): invited ones, or with
// a password (ADR-0045).
type Inviter interface {
	// InviteNamed creates an account without a password, sets its display
	// name (if any) and queues the invitation, in tx.
	InviteNamed(ctx context.Context, tx pgx.Tx, email, name string, invitedBy uuid.UUID) (*users.User, error)
	// HashNewPassword validates a password for the address and hashes it
	// (slow: before the transaction).
	HashNewPassword(ctx context.Context, email, password string) (string, error)
	// CreateAccount creates an active account with that hash, in tx; no
	// e-mail is sent.
	CreateAccount(ctx context.Context, tx pgx.Tx, a users.NewAccount, createdBy uuid.UUID) (*users.User, error)
}

// RoleGranter assigns roles (admin.Repository).
type RoleGranter interface {
	GrantRole(ctx context.Context, db database.DBTX, userID uuid.UUID, role string, grantedBy *uuid.UUID) error
}

// Service implements reseller use cases.
type Service struct {
	pool    *pgxpool.Pool
	subs    *subscriptions.Service
	cards   *cards.Service
	manager Manager
	inviter Inviter
	roles   RoleGranter
	limiter ratelimit.Hitter
	log     *slog.Logger
}

// NewService returns the service.
func NewService(pool *pgxpool.Pool, subs *subscriptions.Service, cardSvc *cards.Service, manager Manager, inviter Inviter, roles RoleGranter,
	limiter ratelimit.Hitter, log *slog.Logger) *Service {
	return &Service{pool: pool, subs: subs, cards: cardSvc, manager: manager, inviter: inviter, roles: roles, limiter: limiter, log: log}
}

const resellerColumns = `id, user_id, name, status, currency, balance_minor, suspended_at, suspend_reason, created_by, created_at, updated_at`

func scanReseller(row pgx.Row) (*Reseller, error) {
	var r Reseller
	if err := row.Scan(&r.ID, &r.UserID, &r.Name, &r.Status, &r.Currency, &r.BalanceMinor, &r.SuspendedAt, &r.SuspendReason,
		&r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &r, nil
}

func get(ctx context.Context, db database.DBTX, id uuid.UUID) (*Reseller, error) {
	return scanReseller(db.QueryRow(ctx, `SELECT `+resellerColumns+` FROM resellers WHERE id = $1`, id))
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", &users.ValidationError{Fields: []users.FieldError{{Field: "name", Reason: "must be 1-100 characters without control characters"}}}
	}
	return name, nil
}

// --- the reseller's own account ----------------------------------------------

// me returns the caller's reseller record, locked FOR UPDATE when lock.
//
// Lock order, as in administrative actions (manage, via CheckManage) and
// the account hooks: the reseller's user row, then the reseller row. A
// purchase inserts rows referencing that user (granted_by, created_by),
// whose foreign-key checks take KEY SHARE on it; taking that lock first
// keeps purchases and administrative actions from deadlocking.
func me(ctx context.Context, db database.DBTX, p *authctx.Principal, lock bool) (*Reseller, error) {
	q := `SELECT ` + resellerColumns + ` FROM resellers WHERE user_id = $1`
	if lock {
		if _, err := db.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR KEY SHARE`, p.UserID); err != nil {
			return nil, err
		}
		q += ` FOR UPDATE`
	}
	r, err := scanReseller(db.QueryRow(ctx, q, p.UserID))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotReseller
	}
	return r, err
}

// active returns the caller's reseller record locked for a purchase.
func active(ctx context.Context, tx pgx.Tx, p *authctx.Principal) (*Reseller, error) {
	r, err := me(ctx, tx, p, true)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusActive {
		return nil, ErrSuspended
	}
	return r, nil
}

// Me returns the caller's reseller record.
func (s *Service) Me(ctx context.Context, p *authctx.Principal) (*Reseller, error) {
	return me(ctx, s.pool, p, false)
}

// offered loads one plan the reseller may sell, at its effective price,
// locking the prices it used until tx ends: the reseller's own row (if any)
// and the plan (whose row a change of its default prices locks for update).
func offered(ctx context.Context, tx pgx.Tx, r *Reseller, planID uuid.UUID) (*Plan, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM reseller_plans WHERE reseller_id = $1 AND plan_id = $2 FOR SHARE`, r.ID, planID); err != nil {
		return nil, err
	}
	pl, err := scanOffer(tx.QueryRow(ctx, offersQuery+` AND p.id = $3 FOR SHARE OF p`, r.ID, r.Currency, planID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPlanNotOffered
	}
	return pl, err
}

// debit records a purchase on a locked wallet.
func debit(ctx context.Context, tx pgx.Tx, r *Reseller, t Transaction) (*Transaction, error) {
	if t.AmountMinor > 0 || -t.AmountMinor > r.BalanceMinor {
		if t.AmountMinor > 0 {
			return nil, ErrInvalidAmount
		}
		return nil, ErrInsufficientBalance
	}
	return apply(ctx, tx, r, t)
}

// apply changes a locked wallet's balance and appends the ledger row.
func apply(ctx context.Context, tx pgx.Tx, r *Reseller, t Transaction) (*Transaction, error) {
	after := r.BalanceMinor + t.AmountMinor
	if after < 0 {
		return nil, ErrInsufficientBalance
	}
	if after > MaxBalance {
		return nil, ErrInvalidAmount
	}
	if _, err := tx.Exec(ctx, `UPDATE resellers SET balance_minor = $2 WHERE id = $1`, r.ID, after); err != nil {
		return nil, err
	}
	r.BalanceMinor = after
	t.ResellerID, t.BalanceAfter, t.Currency = r.ID, after, r.Currency
	err := tx.QueryRow(ctx, `INSERT INTO reseller_transactions (reseller_id, kind, amount_minor, balance_after, currency, plan_id, quantity,
		unit_wholesale_minor, retail_minor, margin_minor, subscription_id, customer_id, card_batch_id, description, actor_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id, created_at`,
		t.ResellerID, t.Kind, t.AmountMinor, t.BalanceAfter, t.Currency, t.PlanID, t.Quantity, t.UnitWholesaleMinor, t.RetailMinor,
		t.MarginMinor, t.SubscriptionID, t.CustomerID, t.CardBatchID, t.Description, t.ActorID).Scan(&t.ID, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func purchase(pl *Plan, quantity int) (unit int64, retail, margin *int64) {
	unit = pl.WholesaleMinor
	if pl.RetailMinor != nil {
		r := *pl.RetailMinor * int64(quantity)
		m := r - unit*int64(quantity)
		retail, margin = &r, &m
	}
	return unit, retail, margin
}

// InviteCustomer creates a new account invited by the reseller and links it
// as the reseller's customer.
func (s *Service) InviteCustomer(ctx context.Context, p *authctx.Principal, email string) (*Customer, error) {
	return s.CreateCustomer(ctx, p, NewCustomer{Email: email})
}

// NewCustomer is an account a reseller creates for a customer.
type NewCustomer struct {
	Email string
	// Name is the display name; "" for none.
	Name string
	// Password makes the account active at once, with no e-mail; ""
	// e-mails an invitation instead.
	Password string
	// PlanID sells the new customer one term of an offered plan; it needs a
	// Password.
	PlanID *uuid.UUID
}

// CreateCustomer creates a new account and links it as the caller's
// customer (ADR-0045): with a password (active at once, audited as
// reseller.customer_created) or with an invitation (as InviteCustomer,
// reseller.customer_invited); with a password it optionally sells the
// customer one term of an offered plan from the wallet, like SellTerm.
// Everything happens in one transaction: if any part fails (an existing
// address, too little balance) nothing is created. Existing accounts are
// never taken over. Both ways share the invitation rate limit.
func (s *Service) CreateCustomer(ctx context.Context, p *authctx.Principal, c NewCustomer) (*Customer, error) {
	norm, err := users.NormalizeEmail(c.Email)
	if err != nil {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	name := ""
	if c.Name != "" {
		if name, err = users.ValidDisplayName(c.Name, "name"); err != nil {
			return nil, err
		}
	}
	if c.PlanID != nil && c.Password == "" {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "plan_id",
			Reason: "needs a password: an invited customer starts without a plan"}}}
	}
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleInvite, r.ID.String()); err != nil {
		return nil, err
	}
	hash := ""
	if c.Password != "" {
		if hash, err = s.inviter.HashNewPassword(ctx, norm, c.Password); err != nil {
			return nil, err
		}
	}
	var out *Customer
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := active(ctx, tx, p)
		if err != nil {
			return err
		}
		var u *users.User
		action := "reseller.customer_invited"
		if hash != "" {
			action = "reseller.customer_created"
			u, err = s.inviter.CreateAccount(ctx, tx, users.NewAccount{Email: norm, PasswordHash: hash, DisplayName: name}, p.UserID)
		} else {
			u, err = s.inviter.InviteNamed(ctx, tx, norm, name, p.UserID)
		}
		if err != nil {
			return err
		}
		var at time.Time
		if err := tx.QueryRow(ctx, `INSERT INTO reseller_customers (user_id, reseller_id) VALUES ($1, $2) RETURNING created_at`,
			u.ID, r.ID).Scan(&at); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.User(p.UserID, action).Target("user", u.ID.String()).
			With("reseller_id", r.ID.String())); err != nil {
			return err
		}
		if c.PlanID != nil {
			if _, err := s.sell(ctx, tx, r, p, u.ID, *c.PlanID); err != nil {
				return err
			}
		}
		out = &Customer{UserID: u.ID, Email: u.Email, Status: u.Status, CreatedAt: at}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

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

// MaxListed bounds listings.
const MaxListed = 200

func limitOf(n int) int {
	if n <= 0 || n > MaxListed {
		return MaxListed
	}
	return n
}

func customers(ctx context.Context, db database.DBTX, resellerID uuid.UUID, limit int) ([]*Customer, error) {
	rows, err := db.Query(ctx, `SELECT u.id, u.email, u.status, rc.created_at FROM reseller_customers rc JOIN users u ON u.id = rc.user_id
		WHERE rc.reseller_id = $1 ORDER BY rc.created_at DESC, rc.user_id LIMIT $2`, resellerID, limitOf(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Customer{}
	for rows.Next() {
		var c Customer
		var status string
		if err := rows.Scan(&c.UserID, &c.Email, &status, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.Status = users.Status(status)
		out = append(out, &c)
	}
	return out, rows.Err()
}

// Customers lists the caller's customers, newest first.
func (s *Service) Customers(ctx context.Context, p *authctx.Principal, limit int) ([]*Customer, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, err
	}
	return customers(ctx, s.pool, r.ID, limit)
}

// Sale is the result of selling a term.
type Sale struct {
	Subscription *subscriptions.Subscription
	Created      bool
	Transaction  *Transaction
}

// SellTerm gives one of the caller's customers one term of an offered plan
// and debits the wholesale price.
func (s *Service) SellTerm(ctx context.Context, p *authctx.Principal, customerID, planID uuid.UUID) (*Sale, error) {
	var out *Sale
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := active(ctx, tx, p)
		if err != nil {
			return err
		}
		if _, err := customer(ctx, tx, r.ID, customerID); err != nil {
			return err
		}
		out, err = s.sell(ctx, tx, r, p, customerID, planID)
		return err
	})
	return out, err
}

// sell gives a customer of r (active, locked by active) one term of an
// offered plan, debits the wholesale price and audits the sale, in tx.
func (s *Service) sell(ctx context.Context, tx pgx.Tx, r *Reseller, p *authctx.Principal, customerID, planID uuid.UUID) (*Sale, error) {
	pl, err := offered(ctx, tx, r, planID)
	if err != nil {
		return nil, err
	}
	if pl.WholesaleMinor > r.BalanceMinor {
		return nil, ErrInsufficientBalance
	}
	f, err := s.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: customerID, PlanID: planID, Source: subscriptions.SourceReseller,
		Actor: p, Reason: "reseller " + r.ID.String()})
	if err != nil {
		return nil, err
	}
	unit, retail, margin := purchase(pl, 1)
	one := 1
	t, err := debit(ctx, tx, r, Transaction{Kind: "subscription", AmountMinor: -unit, PlanID: &planID, Quantity: &one,
		UnitWholesaleMinor: &unit, RetailMinor: retail, MarginMinor: margin, SubscriptionID: &f.Subscription.ID, CustomerID: &customerID,
		Description: fmt.Sprintf("%s for a customer", pl.PlanName), ActorID: &p.UserID})
	if err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(p.UserID, "reseller.term_sold").Target("subscription", f.Subscription.ID.String()).
		With("reseller_id", r.ID.String()).With("customer_id", customerID.String()).With("plan_id", planID.String()).
		With("amount_minor", unit)); err != nil {
		return nil, err
	}
	return &Sale{Subscription: f.Subscription, Created: f.Created, Transaction: t}, nil
}

// CardPurchase is the result of buying a batch of scratch cards.
type CardPurchase struct {
	Batch   *cards.Batch
	Numbers []string
	// BalanceBefore is the wallet balance before the purchase;
	// Transaction.BalanceAfter the balance after it.
	BalanceBefore int64
	Transaction   *Transaction
}

// buyCards creates a batch of cards for an offered plan on a locked
// reseller and debits the wholesale price per card, in tx.
func (s *Service) buyCards(ctx context.Context, tx pgx.Tx, r *Reseller, actorID uuid.UUID, name string, planID uuid.UUID, count int) (*CardPurchase, error) {
	if r.Status != StatusActive {
		return nil, ErrSuspended
	}
	pl, err := offered(ctx, tx, r, planID)
	if err != nil {
		return nil, err
	}
	if count >= 1 && count <= cards.MaxBatch && pl.WholesaleMinor*int64(count) > r.BalanceMinor {
		return nil, ErrInsufficientBalance
	}
	before := r.BalanceMinor
	b, numbers, err := s.cards.CreateBatchTx(ctx, tx, cards.NewBatch{Name: name, PlanID: planID, Count: count, ResellerID: &r.ID}, actorID)
	if err != nil {
		return nil, err
	}
	unit, retail, margin := purchase(pl, count)
	t, err := debit(ctx, tx, r, Transaction{Kind: "card_batch", AmountMinor: -unit * int64(count), PlanID: &planID, Quantity: &count,
		UnitWholesaleMinor: &unit, RetailMinor: retail, MarginMinor: margin, CardBatchID: &b.ID,
		Description: fmt.Sprintf("%d scratch cards for %s (%s)", count, pl.PlanName, b.Name), ActorID: &actorID})
	if err != nil {
		return nil, err
	}
	return &CardPurchase{Batch: b, Numbers: numbers, BalanceBefore: before, Transaction: t}, nil
}

// BuyCards creates a batch of scratch cards for an offered plan and debits
// the wholesale price per card from the caller's wallet. The numbers are
// returned once.
func (s *Service) BuyCards(ctx context.Context, p *authctx.Principal, name string, planID uuid.UUID, count int) (*CardPurchase, error) {
	var out *CardPurchase
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := active(ctx, tx, p)
		if err != nil {
			return err
		}
		if out, err = s.buyCards(ctx, tx, r, p.UserID, name, planID, count); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "reseller.cards_bought").Target("card_batch", out.Batch.ID.String()).
			With("reseller_id", r.ID.String()).With("plan_id", planID.String()).With("count", count).
			With("amount_minor", -out.Transaction.AmountMinor))
	})
	return out, err
}

// IssueCards is BuyCards on a reseller's behalf, by an administrator with
// both cards:write and resellers:write: the batch belongs to the reseller
// and its wholesale price is debited from the reseller's wallet.
func (s *Service) IssueCards(ctx context.Context, actor *authctx.Principal, resellerID uuid.UUID, name string, planID uuid.UUID, count int) (*CardPurchase, error) {
	if !actor.Has(cards.PermWrite) {
		return nil, ErrForbidden
	}
	var out *CardPurchase
	err := s.manage(ctx, actor, resellerID, func(tx pgx.Tx, r *Reseller) error {
		var err error
		if out, err = s.buyCards(ctx, tx, r, actor.UserID, name, planID, count); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.card_batch_created").Target("card_batch", out.Batch.ID.String()).
			With("reseller_id", r.ID.String()).With("name", out.Batch.Name).With("plan_id", planID.String()).With("count", count).
			With("amount_minor", -out.Transaction.AmountMinor))
	})
	return out, err
}

// mine returns the caller's reseller record (any status).
func (s *Service) mine(ctx context.Context, p *authctx.Principal) (*Reseller, error) {
	return me(ctx, s.pool, p, false)
}

// CardBatches lists the caller's batches.
func (s *Service) CardBatches(ctx context.Context, p *authctx.Principal, f cards.BatchFilter) ([]*cards.Batch, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	f.Issuer = cards.Issuer{ResellerID: r.ID}
	return cards.ListBatches(ctx, s.pool, f)
}

// CardBatch returns one of the caller's batches.
func (s *Service) CardBatch(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*cards.Batch, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.cards.ResellerBatch(ctx, r.ID, id)
}

// Cards lists the cards of the caller's batches. Each card shows its owner
// in full (address and account id) when the owner is one of the caller's
// customers, and otherwise without the id and with a partly hidden address
// (cards.ResellerViewer).
func (s *Service) Cards(ctx context.Context, p *authctx.Principal, f cards.CardFilter) ([]*cards.Card, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	f.Issuer = cards.Issuer{ResellerID: r.ID}
	f.Viewer = cards.ResellerViewer(r.ID)
	return s.cards.ListCards(ctx, s.pool, f)
}

// CardStats summarises the caller's batches.
func (s *Service) CardStats(ctx context.Context, p *authctx.Principal) (*cards.Stats, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	return cards.GetStats(ctx, s.pool, cards.Issuer{ResellerID: r.ID})
}

// ExportCards returns the numbers of the unused cards of one of the
// caller's batches, to print or sell again. The reseller must be active.
func (s *Service) ExportCards(ctx context.Context, p *authctx.Principal, batchID uuid.UUID) (*cards.Export, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusActive {
		return nil, ErrSuspended
	}
	return s.cards.ExportUnused(ctx, p.UserID, r.ID, batchID)
}

// RevealCard shows the full number of one unused card (not_active) of the
// caller's batches (ADR-0041, amended 2026-12-18). The reseller must be
// active. Another reseller's card is cards.ErrCardNotFound; a card that is
// not unused is cards.ErrCardState. See cards.Service.RevealUnused.
func (s *Service) RevealCard(ctx context.Context, p *authctx.Principal, cardID uuid.UUID) (*cards.Revealed, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusActive {
		return nil, ErrSuspended
	}
	return s.cards.RevealUnused(ctx, p.UserID, r.ID, cardID)
}

// ResetCard resets a scratch card from one of the caller's batches, by
// number or (cardID not uuid.Nil) by ID, so the customer can activate it on
// a new device (ADR-0031). The reseller must be active.
func (s *Service) ResetCard(ctx context.Context, p *authctx.Principal, number string, cardID uuid.UUID, reason string) (*cards.Reset, error) {
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusActive {
		return nil, ErrSuspended
	}
	if cardID != uuid.Nil {
		return s.cards.ResetByID(ctx, p.UserID, r.ID, cardID, reason)
	}
	return s.cards.ResetByNumber(ctx, p.UserID, r.ID, number, reason)
}

func plansOf(ctx context.Context, db database.DBTX, r *Reseller) ([]*Plan, error) {
	rows, err := db.Query(ctx, offersQuery+` ORDER BY p.sort_order, p.name`, r.ID, r.Currency)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Plan{}
	for rows.Next() {
		pl, err := scanOffer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pl)
	}
	return out, rows.Err()
}

// Plans lists the plans the caller may sell.
func (s *Service) Plans(ctx context.Context, p *authctx.Principal) ([]*Plan, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, err
	}
	return plansOf(ctx, s.pool, r)
}

func transactions(ctx context.Context, db database.DBTX, resellerID uuid.UUID, before int64, limit int) ([]*Transaction, error) {
	rows, err := db.Query(ctx, `SELECT id, reseller_id, kind, amount_minor, balance_after, currency, plan_id, quantity, unit_wholesale_minor,
		retail_minor, margin_minor, subscription_id, customer_id, card_batch_id, description, actor_id, created_at
		FROM reseller_transactions WHERE reseller_id = $1 AND ($2 = 0 OR id < $2) ORDER BY id DESC LIMIT $3`, resellerID, before, limitOf(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Transaction{}
	for rows.Next() {
		var t Transaction
		if err := rows.Scan(&t.ID, &t.ResellerID, &t.Kind, &t.AmountMinor, &t.BalanceAfter, &t.Currency, &t.PlanID, &t.Quantity,
			&t.UnitWholesaleMinor, &t.RetailMinor, &t.MarginMinor, &t.SubscriptionID, &t.CustomerID, &t.CardBatchID, &t.Description,
			&t.ActorID, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// Transactions lists the caller's wallet ledger, newest first.
func (s *Service) Transactions(ctx context.Context, p *authctx.Principal, before int64, limit int) ([]*Transaction, error) {
	r, err := me(ctx, s.pool, p, false)
	if err != nil {
		return nil, err
	}
	return transactions(ctx, s.pool, r.ID, before, limit)
}

// --- administration ------------------------------------------------------------

// Create makes an existing, active account a reseller with an empty wallet
// in currency, and gives it the reseller role.
func (s *Service) Create(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, name, currency string) (*Reseller, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	name, err := cleanName(name)
	if err != nil {
		return nil, err
	}
	if !currencyPattern.MatchString(currency) {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"}}}
	}
	var out *Reseller
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := s.manager.CheckManage(ctx, tx, actor, userID, PermWrite)
		if err != nil {
			return err
		}
		if u.Status != users.StatusActive {
			return ErrAccountInactive
		}
		var isCustomer bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM reseller_customers WHERE user_id = $1)`, userID).Scan(&isCustomer); err != nil {
			return err
		}
		if isCustomer {
			return ErrInvalidState // a reseller's customer cannot become a reseller
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		out, err = scanReseller(tx.QueryRow(ctx, `INSERT INTO resellers (id, user_id, name, currency, created_by) VALUES ($1, $2, $3, $4, $5)
			RETURNING `+resellerColumns, id, userID, name, currency, actor.UserID))
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "resellers_user_uq" {
			return ErrExists
		}
		if err != nil {
			return err
		}
		if err := s.roles.GrantRole(ctx, tx, userID, "reseller", &actor.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_created").Target("reseller", id.String()).
			With("user_id", userID.String()).With("currency", currency))
	})
	return out, err
}

// manage locks a reseller for an administrative action after authorising
// the actor against the reseller's account (no self-administration).
func (s *Service) manage(ctx context.Context, actor *authctx.Principal, id uuid.UUID, fn func(tx pgx.Tx, r *Reseller) error) error {
	if !actor.Has(PermWrite) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := s.manager.CheckManage(ctx, tx, actor, r.UserID, PermWrite); err != nil {
			return err
		}
		r, err = scanReseller(tx.QueryRow(ctx, `SELECT `+resellerColumns+` FROM resellers WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		return fn(tx, r)
	})
}

// Rename changes a reseller's display name.
func (s *Service) Rename(ctx context.Context, actor *authctx.Principal, id uuid.UUID, name string) (*Reseller, error) {
	name, err := cleanName(name)
	if err != nil {
		return nil, err
	}
	var out *Reseller
	err = s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		var err error
		if out, err = scanReseller(tx.QueryRow(ctx, `UPDATE resellers SET name = $2 WHERE id = $1 RETURNING `+resellerColumns, id, name)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_updated").Target("reseller", id.String()))
	})
	return out, err
}

// SetStatus suspends (with a reason) or reactivates a reseller. A suspended
// reseller cannot invite, sell or buy; its customers keep their service.
func (s *Service) SetStatus(ctx context.Context, actor *authctx.Principal, id uuid.UUID, suspend bool, reason string) (*Reseller, error) {
	if suspend {
		var err error
		if reason, err = users.ValidateReason(reason); err != nil {
			return nil, err
		}
	}
	var out *Reseller
	err := s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		var err error
		if suspend {
			if r.Status != StatusActive {
				return ErrInvalidState
			}
			out, err = scanReseller(tx.QueryRow(ctx, `UPDATE resellers SET status = 'suspended', suspended_at = now(), suspend_reason = $2
				WHERE id = $1 RETURNING `+resellerColumns, id, reason))
		} else {
			if r.Status != StatusSuspended {
				return ErrInvalidState
			}
			out, err = scanReseller(tx.QueryRow(ctx, `UPDATE resellers SET status = 'active', suspended_at = NULL, suspend_reason = NULL
				WHERE id = $1 RETURNING `+resellerColumns, id))
		}
		if err != nil {
			return err
		}
		action := "admin.reseller_reactivated"
		ev := audit.User(actor.UserID, action)
		if suspend {
			ev = audit.User(actor.UserID, "admin.reseller_suspended").With("reason", reason)
		}
		return audit.Record(ctx, tx, ev.Target("reseller", id.String()))
	})
	return out, err
}

// Credit adds money the reseller paid to its wallet; Adjust corrects the
// balance either way (it never goes negative). Both need a reason.
func (s *Service) Credit(ctx context.Context, actor *authctx.Principal, id uuid.UUID, amountMinor int64, reason string) (*Transaction, error) {
	if amountMinor < 1 || amountMinor > MaxBalance {
		return nil, ErrInvalidAmount
	}
	return s.change(ctx, actor, id, "credit", amountMinor, reason)
}

// Adjust corrects a wallet by a signed amount.
func (s *Service) Adjust(ctx context.Context, actor *authctx.Principal, id uuid.UUID, amountMinor int64, reason string) (*Transaction, error) {
	if amountMinor == 0 || amountMinor > MaxBalance || amountMinor < -MaxBalance {
		return nil, ErrInvalidAmount
	}
	return s.change(ctx, actor, id, "adjustment", amountMinor, reason)
}

func (s *Service) change(ctx context.Context, actor *authctx.Principal, id uuid.UUID, kind string, amountMinor int64, reason string) (*Transaction, error) {
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Transaction
	err = s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		desc := "Wallet credit: " + reason
		if kind == "adjustment" {
			desc = "Adjustment: " + reason
		}
		var err error
		if out, err = apply(ctx, tx, r, Transaction{Kind: kind, AmountMinor: amountMinor, Description: desc, ActorID: &actor.UserID}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_wallet_"+kind).Target("reseller", id.String()).
			With("amount_minor", amountMinor).With("balance_after", out.BalanceAfter).With("reason", reason))
	})
	return out, err
}

// SetPlan gives a reseller its own price for a plan (a wholesale price and
// an optional suggested retail price), overriding the plan's default for
// resellers, or offers the plan to this reseller only when it has none.
func (s *Service) SetPlan(ctx context.Context, actor *authctx.Principal, id, planID uuid.UUID, wholesale int64, retail *int64) (*Plan, error) {
	if wholesale < 0 || wholesale > 1_000_000_000_000 || (retail != nil && (*retail < wholesale || *retail > 1_000_000_000_000)) {
		return nil, ErrInvalidAmount
	}
	var out *Plan
	err := s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		p, err := plans.GetForShare(ctx, tx, planID)
		if err != nil {
			return err
		}
		if p.Status != plans.StatusActive {
			return subscriptions.ErrPlanArchived
		}
		if _, err := tx.Exec(ctx, `INSERT INTO reseller_plans (reseller_id, plan_id, wholesale_minor, retail_minor) VALUES ($1, $2, $3, $4)
			ON CONFLICT (reseller_id, plan_id) DO UPDATE SET wholesale_minor = EXCLUDED.wholesale_minor, retail_minor = EXCLUDED.retail_minor`,
			id, planID, wholesale, retail); err != nil {
			return err
		}
		if out, err = offered(ctx, tx, r, planID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_plan_set").Target("reseller", id.String()).
			With("plan_id", planID.String()).With("wholesale_minor", wholesale))
	})
	return out, err
}

// RemovePlan removes the reseller's own price for a plan. If the plan has a
// default reseller price in the reseller's currency, that applies again;
// otherwise the reseller can no longer sell the plan.
func (s *Service) RemovePlan(ctx context.Context, actor *authctx.Principal, id, planID uuid.UUID) error {
	return s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		tag, err := tx.Exec(ctx, `DELETE FROM reseller_plans WHERE reseller_id = $1 AND plan_id = $2`, id, planID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrPlanNotOffered
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_plan_removed").Target("reseller", id.String()).
			With("plan_id", planID.String()))
	})
}

// AdminGet returns a reseller (resellers:read).
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Reseller, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return get(ctx, s.pool, id)
}

// AdminList lists resellers by name (resellers:read).
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, limit int) ([]*Reseller, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	rows, err := s.pool.Query(ctx, `SELECT `+resellerColumns+` FROM resellers ORDER BY name, id LIMIT $1`, limitOf(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Reseller{}
	for rows.Next() {
		r, err := scanReseller(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AdminPlans lists a reseller's plans (resellers:read).
func (s *Service) AdminPlans(ctx context.Context, actor *authctx.Principal, id uuid.UUID) ([]*Plan, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	r, err := get(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	return plansOf(ctx, s.pool, r)
}

// AdminTransactions lists a reseller's ledger (resellers:read).
func (s *Service) AdminTransactions(ctx context.Context, actor *authctx.Principal, id uuid.UUID, before int64, limit int) ([]*Transaction, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if _, err := get(ctx, s.pool, id); err != nil {
		return nil, err
	}
	return transactions(ctx, s.pool, id, before, limit)
}

// AdminCustomers lists a reseller's customers (resellers:read).
func (s *Service) AdminCustomers(ctx context.Context, actor *authctx.Principal, id uuid.UUID, limit int) ([]*Customer, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if _, err := get(ctx, s.pool, id); err != nil {
		return nil, err
	}
	return customers(ctx, s.pool, id, limit)
}

// Reconcile checks every wallet against its ledger: the balance equals the
// sum of its rows, and each row's balance_after continues the previous
// one. It returns the IDs of resellers that do not reconcile.
func Reconcile(ctx context.Context, db database.DBTX) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, `
		WITH t AS (
		    SELECT reseller_id, amount_minor, balance_after,
		           sum(amount_minor) OVER (PARTITION BY reseller_id ORDER BY id) AS running
		    FROM reseller_transactions)
		SELECT r.id FROM resellers r
		WHERE r.balance_minor <> COALESCE((SELECT sum(amount_minor) FROM reseller_transactions WHERE reseller_id = r.id), 0)
		   OR EXISTS (SELECT 1 FROM t WHERE t.reseller_id = r.id AND t.running <> t.balance_after)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// AccountSuspended implements users.LifecycleHook (nothing to do: a
// suspended account cannot sign in).
func (s *Service) AccountSuspended(context.Context, pgx.Tx, uuid.UUID) error { return nil }

// AccountDeleted suspends the reseller of a deleted account.
func (s *Service) AccountDeleted(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE resellers SET status = 'suspended', suspended_at = now(), suspend_reason = 'account deleted'
		WHERE user_id = $1 AND status = 'active'`, userID)
	return err
}
