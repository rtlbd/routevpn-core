package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Creating accounts for someone else (ADR-0045).
//
// An administrator (users:create) or a reseller creates an account in one
// of two ways:
//
//   - with a password: the account is active at once and can sign in, and
//     its address counts as confirmed: the creator vouches for it. No
//     e-mail is sent (the creator hands over the sign-in details). Being
//     confirmed, it is never claimed by a code or a registration
//     (claim.go); the address's owner can still take it over with a
//     password reset, which proves the inbox;
//   - without one: an invitation to choose a password (Invite).
//
// The password is validated and hashed before the transaction opens, as at
// registration, and is never logged, audited or returned.

// Permissions an administrator needs to start a new account on a plan.
const (
	permPaymentsWrite      authctx.Permission = "payments:write"
	permSubscriptionsWrite authctx.Permission = "subscriptions:write"
)

// PlanSale is how a new account is started on a plan.
type PlanSale string

// Plan sales.
const (
	// SalePaid records a payment received by other means, like
	// payments.Service.RecordManual (payments:write).
	SalePaid PlanSale = "paid"
	// SaleFree grants the plan, like subscriptions.Service.Grant
	// (subscriptions:write).
	SaleFree PlanSale = "free"
)

// PlanStart is a plan to start a new account on, in the transaction that
// creates it.
type PlanStart struct {
	PlanID uuid.UUID
	Sale   PlanSale
	// Currency, Reference and Note belong to a paid sale.
	Currency  string
	Reference string
	Note      string
	// Reason belongs to a free sale.
	Reason string
}

// PlanSales starts a new account on a plan inside the caller's transaction
// (internal/app/api adapts subscriptions.Service and payments.Service). Each
// method authorises the actor again and records its own audit event.
type PlanSales interface {
	// GrantTx is subscriptions.Service.GrantTx.
	GrantTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, reason string) error
	// RecordManualTx is payments.Service.RecordManualTx.
	RecordManualTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, currency, reference, note string) error
	// Granted counts a grant once its transaction committed.
	Granted()
}

// NewUser is an account an administrator creates.
type NewUser struct {
	Email string
	// Name is the display name; "" for none.
	Name string
	// Password makes the account active at once; "" sends an invitation.
	Password string
	// Plan starts the account on a plan; it needs a Password.
	Plan *PlanStart
}

// errPlanSalesMissing means the service was built without PlanSales.
var errPlanSalesMissing = errors.New("auth: plan sales are not configured")

// CreateUser creates an account for someone else, as an administrator: with
// a password (active, no e-mail) or with an invitation, optionally with a
// display name, and with a password optionally on a plan. Everything
// happens in one transaction: if any part fails nothing is created.
func (s *Service) CreateUser(ctx context.Context, actor *authctx.Principal, n NewUser) (*users.User, error) {
	if !actor.Has(permUsersCreate) {
		return nil, ErrForbidden
	}
	norm, err := users.NormalizeEmail(n.Email)
	if err != nil {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	name := ""
	if n.Name != "" {
		if name, err = users.ValidDisplayName(n.Name, "name"); err != nil {
			return nil, err
		}
	}
	if n.Plan != nil {
		if err := s.authorisePlan(actor, n); err != nil {
			return nil, err
		}
	}
	method, hash := "invite", ""
	if n.Password != "" {
		method = "password"
		if hash, err = s.HashNewPassword(ctx, norm, n.Password); err != nil {
			return nil, err
		}
	}
	var out *users.User
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		var u *users.User
		var err error
		if hash != "" {
			u, err = s.CreateAccount(ctx, tx, users.NewAccount{Email: norm, PasswordHash: hash, DisplayName: name}, actor.UserID)
		} else {
			u, err = s.InviteNamed(ctx, tx, norm, name, actor.UserID)
		}
		if err != nil {
			return err
		}
		if p := n.Plan; p != nil {
			switch p.Sale {
			case SalePaid:
				err = s.plans.RecordManualTx(ctx, tx, actor, u.ID, p.PlanID, p.Currency, p.Reference, p.Note)
			case SaleFree:
				err = s.plans.GrantTx(ctx, tx, actor, u.ID, p.PlanID, p.Reason)
			}
			if err != nil {
				return err
			}
		}
		out = u
		// After the plan: a paid one waits for its reference
		// (billing.LockReference), and whoever holds that waits for the
		// lock of the audit log next.
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.user_created").Target("user", u.ID.String()).
			With("method", method))
	})
	if err != nil {
		return nil, err
	}
	if n.Plan != nil && n.Plan.Sale == SaleFree {
		s.plans.Granted()
	}
	return out, nil
}

// authorisePlan checks, before anything is created, that a plan may be
// started for n: only with a password, and with the permission of the sale.
func (s *Service) authorisePlan(actor *authctx.Principal, n NewUser) error {
	if n.Password == "" {
		return &users.ValidationError{Fields: []users.FieldError{{Field: "plan",
			Reason: "needs a password: an invited account starts without a plan"}}}
	}
	var perm authctx.Permission
	switch n.Plan.Sale {
	case SalePaid:
		perm = permPaymentsWrite
	case SaleFree:
		perm = permSubscriptionsWrite
	default:
		return &users.ValidationError{Fields: []users.FieldError{{Field: "plan.sale", Reason: "must be paid or free"}}}
	}
	if !actor.Has(perm) {
		return ErrForbidden
	}
	if s.plans == nil {
		return errPlanSalesMissing
	}
	return nil
}

// HashNewPassword checks password against the policy for the (normalised)
// address and hashes it, as registration does. Call it before opening the
// transaction that stores the hash: hashing is deliberately slow.
// Violations are reported under the field "password".
func (s *Service) HashNewPassword(ctx context.Context, email, password string) (string, error) {
	if err := ValidatePassword(password, email); err != nil {
		return "", err
	}
	return s.hasher.Hash(ctx, password)
}

// CreateAccount creates an active account with a password (from
// HashNewPassword) and the default role granted by createdBy, in tx. The
// address counts as confirmed (the creator vouches for it) and no e-mail is
// sent. An existing address is
// users.ErrEmailTaken. The caller authorises and audits.
func (s *Service) CreateAccount(ctx context.Context, tx pgx.Tx, a users.NewAccount, createdBy uuid.UUID) (*users.User, error) {
	u, err := users.CreateActive(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	if err := s.roles.GrantRole(ctx, tx, u.ID, s.defaultRole, &createdBy); err != nil {
		return nil, err
	}
	return u, nil
}

// InviteNamed is Invite that also sets the display name (validated by
// users.ValidDisplayName; "" for none).
func (s *Service) InviteNamed(ctx context.Context, tx pgx.Tx, email, name string, invitedBy uuid.UUID) (*users.User, error) {
	u, err := s.Invite(ctx, tx, email, invitedBy)
	if err != nil || name == "" {
		return u, err
	}
	if err := users.UpdateProfile(ctx, tx, u.ID, users.ProfilePatch{DisplayName: &name}); err != nil {
		return nil, err
	}
	u.Profile.DisplayName = &name
	return u, nil
}
