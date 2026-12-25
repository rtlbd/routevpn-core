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
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Reseller onboarding (ADR-0046): creating a reseller in one step, and the
// administrators' list, counts and default offers.

// permUsersCreate (admin catalogue) lets an administrator create an
// account, here a new reseller's.
const permUsersCreate authctx.Permission = "users:create"

// NewReseller is a reseller an administrator creates. Exactly one of UserID
// and Account is set.
type NewReseller struct {
	// UserID is an existing account.
	UserID uuid.UUID
	// Account is a new account, created with a password like
	// auth.Service.CreateUser (ADR-0045); it needs users:create.
	Account *NewAccount
	// Name is the shop's name.
	Name     string
	Currency string
	// Deposit credits the new wallet, like Credit.
	Deposit *Deposit
}

// NewAccount is a new reseller's account. The password is never logged,
// audited or returned.
type NewAccount struct {
	Email    string
	Password string
	// Name is the profile's display name; "" for none.
	Name string
}

// Deposit is money the reseller paid, credited to the new wallet.
type Deposit struct {
	AmountMinor int64
	Reason      string
}

// Create makes an existing, active account a reseller with an empty wallet
// in currency (CreateReseller with UserID only).
func (s *Service) Create(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, name, currency string) (*Reseller, error) {
	return s.CreateReseller(ctx, actor, NewReseller{UserID: userID, Name: name, Currency: currency})
}

// fieldsOf returns the field errors of a *users.ValidationError, renamed
// from "from" to "to" when from is not "".
func fieldsOf(err error, from, to string) ([]users.FieldError, error) {
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		return nil, err
	}
	out := make([]users.FieldError, len(ve.Fields))
	for i, f := range ve.Fields {
		if from != "" && f.Field == from {
			f.Field = to
		}
		out[i] = f
	}
	return out, nil
}

// CreateReseller makes an account a reseller (resellers:write), in one
// transaction (ADR-0046): an existing account (UserID; active, not a
// reseller's customer, not the actor's own) or a new one (Account; also
// users:create), created exactly like auth.Service.CreateUser with a
// password: active, the address counted as confirmed, no e-mail, audited
// as admin.user_created (method password). The account gets the reseller
// role and a wallet in Currency; a Deposit is credited like Credit. If any
// part fails nothing is created.
func (s *Service) CreateReseller(ctx context.Context, actor *authctx.Principal, n NewReseller) (*Reseller, error) {
	if !actor.Has(PermWrite) || (n.Account != nil && !actor.Has(permUsersCreate)) {
		return nil, ErrForbidden
	}
	var fe []users.FieldError
	add := func(err error, from, to string) error {
		if err == nil {
			return nil
		}
		f, err := fieldsOf(err, from, to)
		fe = append(fe, f...)
		return err
	}
	if (n.UserID == uuid.Nil) == (n.Account == nil) {
		fe = append(fe, users.FieldError{Field: "user_id", Reason: "give exactly one of user_id and account"})
	}
	name, err := cleanName(n.Name)
	if err := add(err, "", ""); err != nil {
		return nil, err
	}
	if !currencyPattern.MatchString(n.Currency) {
		fe = append(fe, users.FieldError{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"})
	}
	var reason string
	if d := n.Deposit; d != nil {
		if d.AmountMinor < 1 || d.AmountMinor > MaxBalance {
			fe = append(fe, users.FieldError{Field: "deposit.amount_minor", Reason: fmt.Sprintf("must be 1 to %d (minor units)", int64(MaxBalance))})
		}
		r, err := users.ValidateReason(d.Reason)
		if err := add(err, "reason", "deposit.reason"); err != nil {
			return nil, err
		}
		reason = r
	}
	var email, displayName string
	if a := n.Account; a != nil {
		if email, err = users.NormalizeEmail(a.Email); err != nil {
			fe = append(fe, users.FieldError{Field: "account.email", Reason: "must be a valid e-mail address"})
		}
		if a.Name != "" {
			displayName, err = users.ValidDisplayName(a.Name, "account.name")
			if err := add(err, "", ""); err != nil {
				return nil, err
			}
		}
	}
	if len(fe) > 0 {
		return nil, &users.ValidationError{Fields: fe}
	}
	// The password is checked and hashed (slowly) before the transaction,
	// as at registration.
	hash := ""
	if n.Account != nil {
		if hash, err = s.inviter.HashNewPassword(ctx, email, n.Account.Password); err != nil {
			if err := add(err, "password", "account.password"); err != nil {
				return nil, err
			}
			return nil, &users.ValidationError{Fields: fe}
		}
	}
	var out *Reseller
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		userID := n.UserID
		if hash != "" {
			u, err := s.inviter.CreateAccount(ctx, tx, users.NewAccount{Email: email, PasswordHash: hash, DisplayName: displayName}, actor.UserID)
			if err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.user_created").Target("user", u.ID.String()).
				With("method", "password")); err != nil {
				return err
			}
			userID = u.ID
		}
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
		r, err := scanReseller(tx.QueryRow(ctx, `INSERT INTO resellers (id, user_id, name, currency, created_by) VALUES ($1, $2, $3, $4, $5)
			RETURNING `+resellerColumns, id, userID, name, n.Currency, actor.UserID))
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
		if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_created").Target("reseller", id.String()).
			With("user_id", userID.String()).With("currency", n.Currency).With("new_account", hash != "")); err != nil {
			return err
		}
		if d := n.Deposit; d != nil {
			t, err := apply(ctx, tx, r, Transaction{Kind: "credit", AmountMinor: d.AmountMinor, Description: "Wallet credit: " + reason,
				ActorID: &actor.UserID})
			if err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.reseller_wallet_credit").Target("reseller", id.String()).
				With("amount_minor", d.AmountMinor).With("balance_after", t.BalanceAfter).With("reason", reason)); err != nil {
				return err
			}
		}
		out, err = get(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Sort orders of AdminList.
const (
	// SortName is by name, A to Z (the default).
	SortName = "name"
	// SortBalance is by balance, lowest first.
	SortBalance = "balance"
	// SortNewest is by creation, newest first.
	SortNewest = "newest"
)

// MaxQueryLength bounds ListFilter.Query (characters).
const MaxQueryLength = 100

// ListFilter selects resellers for AdminList. The filters combine.
type ListFilter struct {
	// Query is a case-insensitive part of the name or the account's
	// e-mail address ("" for any).
	Query string
	// Status is StatusActive or StatusSuspended ("" for any).
	Status string
	// ZeroBalance keeps only empty wallets.
	ZeroBalance bool
	// Currency is the wallet's currency ("" for any).
	Currency string
	// Sort is SortName (also ""), SortBalance or SortNewest.
	Sort string
	// After is the cursor of the page to return (nil: the first).
	After *ListCursor
	// Limit is the page size (1-MaxListed; otherwise MaxListed).
	Limit int
}

// ListCursor is the position after which the next page of AdminList starts:
// the last reseller's sort key and ID (keyset pagination). Only the key of
// Sort is set.
type ListCursor struct {
	Sort      string     `json:"s"`
	Name      *string    `json:"n,omitempty"`
	Balance   *int64     `json:"b,omitempty"`
	CreatedAt *time.Time `json:"t,omitempty"`
	ID        uuid.UUID  `json:"id"`
}

func listCursor(sort string, r *Reseller) *ListCursor {
	c := &ListCursor{Sort: sort, ID: r.ID}
	switch sort {
	case SortBalance:
		c.Balance = &r.BalanceMinor
	case SortNewest:
		t := r.CreatedAt
		c.CreatedAt = &t
	default:
		c.Name = &r.Name
	}
	return c
}

// escapeLike escapes LIKE's wildcards and its escape character.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// AdminList returns one page of resellers and the cursor of the next page
// (nil on the last) (resellers:read).
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, f ListFilter) ([]*Reseller, *ListCursor, error) {
	if !actor.Has(PermRead) {
		return nil, nil, ErrForbidden
	}
	if f.Sort == "" {
		f.Sort = SortName
	}
	var fe []users.FieldError
	f.Query = strings.TrimSpace(f.Query)
	if utf8.RuneCountInString(f.Query) > MaxQueryLength || !utf8.ValidString(f.Query) || strings.IndexFunc(f.Query, unicode.IsControl) >= 0 {
		fe = append(fe, users.FieldError{Field: "q", Reason: fmt.Sprintf("must be at most %d characters without control characters", MaxQueryLength)})
	}
	if f.Status != "" && f.Status != StatusActive && f.Status != StatusSuspended {
		fe = append(fe, users.FieldError{Field: "status", Reason: "must be active or suspended"})
	}
	if f.Currency != "" && !currencyPattern.MatchString(f.Currency) {
		fe = append(fe, users.FieldError{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"})
	}
	switch f.Sort {
	case SortName, SortBalance, SortNewest:
		if c := f.After; c != nil && (c.Sort != f.Sort || c.ID == uuid.Nil ||
			(f.Sort == SortName && c.Name == nil) || (f.Sort == SortBalance && c.Balance == nil) || (f.Sort == SortNewest && c.CreatedAt == nil)) {
			fe = append(fe, users.FieldError{Field: "cursor", Reason: "is not a cursor of this listing"})
		}
	default:
		fe = append(fe, users.FieldError{Field: "sort", Reason: "must be name, balance or newest"})
	}
	if len(fe) > 0 {
		return nil, nil, &users.ValidationError{Fields: fe}
	}

	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Query != "" {
		p := arg("%" + escapeLike(f.Query) + "%")
		where = append(where, fmt.Sprintf(`(r.name ILIKE %s ESCAPE '\' OR u.email ILIKE %s ESCAPE '\')`, p, p))
	}
	if f.Status != "" {
		where = append(where, "r.status = "+arg(f.Status))
	}
	if f.ZeroBalance {
		where = append(where, "r.balance_minor = 0")
	}
	if f.Currency != "" {
		where = append(where, "r.currency = "+arg(f.Currency))
	}
	var order string
	switch f.Sort {
	case SortBalance:
		order = "r.balance_minor, r.id"
		if c := f.After; c != nil {
			where = append(where, fmt.Sprintf("(r.balance_minor, r.id) > (%s, %s)", arg(*c.Balance), arg(c.ID)))
		}
	case SortNewest:
		order = "r.created_at DESC, r.id DESC"
		if c := f.After; c != nil {
			where = append(where, fmt.Sprintf("(r.created_at, r.id) < (%s, %s)", arg(*c.CreatedAt), arg(c.ID)))
		}
	default:
		order = "r.name, r.id"
		if c := f.After; c != nil {
			where = append(where, fmt.Sprintf("(r.name, r.id) > (%s, %s)", arg(*c.Name), arg(c.ID)))
		}
	}
	limit := limitOf(f.Limit)
	q := `SELECT r.id, r.user_id, u.email, r.name, r.status, r.currency, r.balance_minor, r.suspended_at, r.suspend_reason, r.api_enabled, r.api_daily_limit_minor, r.created_by,
		r.created_at, r.updated_at FROM resellers r JOIN users u ON u.id = r.user_id`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY " + order + " LIMIT " + arg(limit+1)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("reseller: list: %w", err)
	}
	defer rows.Close()
	out := []*Reseller{}
	for rows.Next() {
		r, err := scanReseller(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("reseller: list: %w", err)
	}
	var next *ListCursor
	if len(out) > limit {
		out = out[:limit]
		next = listCursor(f.Sort, out[len(out)-1])
	}
	return out, next, nil
}

// Summary counts resellers.
type Summary struct {
	Total     int64
	Active    int64
	Suspended int64
	// ZeroBalance counts wallets that hold nothing.
	ZeroBalance int64
}

// AdminSummary counts every reseller (resellers:read).
func (s *Service) AdminSummary(ctx context.Context, actor *authctx.Principal) (*Summary, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	var out Summary
	if err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'active'), count(*) FILTER (WHERE status = 'suspended'),
		count(*) FILTER (WHERE balance_minor = 0) FROM resellers`).Scan(&out.Total, &out.Active, &out.Suspended, &out.ZeroBalance); err != nil {
		return nil, fmt.Errorf("reseller: summary: %w", err)
	}
	return &out, nil
}

// DefaultPlans lists, by name, what a reseller with a wallet in currency
// and no prices of its own would be offered (resellers:read).
func (s *Service) DefaultPlans(ctx context.Context, actor *authctx.Principal, currency string) ([]*Plan, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	if !currencyPattern.MatchString(currency) {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"}}}
	}
	return s.plansOf(ctx, s.pool, uuid.Nil, currency, plansByName)
}
