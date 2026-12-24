package wallet

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue): those
// of payments (ADR-0054).
const (
	PermRead  authctx.Permission = "payments:read"
	PermWrite authctx.Permission = "payments:write"
)

// Limits, in minor units of Currency.
const (
	// Currency of every wallet.
	Currency = "BDT"
	// MinTopup and MaxTopup bound one top-up; it is a multiple of
	// TopupStep (whole taka: bKash and Nagad send nothing smaller).
	MinTopup  = 1_000
	MaxTopup  = 1_000_000
	TopupStep = 100
	// MaxBalance is the most a top-up or a correction may take a balance
	// to. A refund may exceed it: the money is the customer's.
	MaxBalance = 5_000_000
	// MaxPending is how many undecided top-ups a customer may have.
	MaxPending = 3
	// maxAdjustment bounds a correction (as the CHECK of the ledger).
	maxAdjustment = 1_000_000_000_000
)

// Methods of a top-up. Customers use bkash and nagad; bank and cash are
// recorded by staff.
const (
	MethodBkash = "bkash"
	MethodNagad = "nagad"
	MethodBank  = "bank"
	MethodCash  = "cash"
)

// Statuses of a top-up.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
)

// Kinds of ledger rows.
const (
	KindTopup      = "topup"
	KindPurchase   = "purchase"
	KindRefund     = "refund"
	KindAdjustment = "adjustment"
	KindForfeit    = "forfeit"
)

// Errors.
var (
	ErrNotFound            = errors.New("wallet: top-up not found")
	ErrForbidden           = errors.New("wallet: forbidden")
	ErrAccountInactive     = errors.New("wallet: the account must be active")
	ErrAccountDeleted      = errors.New("wallet: the account is deleted")
	ErrMethodUnavailable   = errors.New("wallet: the method is not on offer")
	ErrTooManyPending      = errors.New("wallet: too many pending top-ups")
	ErrAlreadySubmitted    = errors.New("wallet: a top-up with this reference is pending or approved")
	ErrReferenceUsed       = errors.New("wallet: the reference belongs to a manual payment")
	ErrInvalidState        = errors.New("wallet: the top-up is no longer pending")
	ErrInsufficientBalance = errors.New("wallet: the balance is too low")
	ErrLimitReached        = errors.New("wallet: the balance would pass its limit")
	// ErrSettingsChanged: somebody saved the settings after they were read.
	ErrSettingsChanged = errors.New("wallet: the settings changed meanwhile")
)

var ruleSubmit = ratelimit.Rule{Name: "wallet.topup.user", Limit: 10, Window: time.Hour}

// Lengths of a reference, after billing.NormalizeReference.
const (
	minTrxID     = 6
	maxTrxID     = 40
	minReference = 4
	maxReference = 64
)

var numberPattern = regexp.MustCompile(`^01[3-9][0-9]{8}$`)

// Manager authorises administrative actions on a user (*users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Reauther confirms who is asking before the numbers customers send money
// to are changed: the password, and an authenticator code when two-factor
// authentication is on (*auth.Passkeys).
type Reauther interface {
	Reauthenticate(ctx context.Context, p *authctx.Principal, re auth.Reauth) error
	// LockLiveSession locks the caller's users row and refuses a session
	// that ended meanwhile.
	LockLiveSession(ctx context.Context, tx pgx.Tx, p *authctx.Principal) error
}

// Config holds what the service needs.
type Config struct {
	Pool    *pgxpool.Pool
	Manager Manager
	Limiter ratelimit.Hitter
	// ManualPaymentExists reports whether a manual payment has the
	// normalised reference (payments.ManualReferenceUsed). Injected, so
	// that neither module imports the other.
	ManualPaymentExists func(ctx context.Context, tx pgx.Tx, reference string) (bool, error)
	// Registerer may be nil.
	Registerer prometheus.Registerer
}

// Ledger moves the money of purchases and reads balances. It needs only the
// caller's transaction, so the worker, which renews plans (ADR-0055), uses
// it without the rest of the module. It implements payments.Wallet.
type Ledger struct{}

// Service implements wallet use cases.
type Service struct {
	Ledger
	pool         *pgxpool.Pool
	manager      Manager
	limiter      ratelimit.Hitter
	reauth       Reauther
	manualExists func(ctx context.Context, tx pgx.Tx, reference string) (bool, error)
	topups       *prometheus.CounterVec
}

// NewService returns the service.
func NewService(c Config) (*Service, error) {
	if c.Pool == nil || c.Manager == nil || c.Limiter == nil || c.ManualPaymentExists == nil {
		return nil, errors.New("wallet: incomplete configuration")
	}
	s := &Service{pool: c.Pool, manager: c.Manager, limiter: c.Limiter, manualExists: c.ManualPaymentExists,
		topups: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "wallet", Name: "topups_total",
			Help: "Wallet top-ups by method and outcome (submitted, approved, rejected, cancelled: by the customer; " +
				"recorded: entered and credited by staff)."}, []string{"method", "outcome"})}
	if c.Registerer != nil {
		if err := c.Registerer.Register(s.topups); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// WithReauth sets what confirms the caller of SetSettings. Without it the
// settings cannot be changed.
func (s *Service) WithReauth(r Reauther) *Service {
	s.reauth = r
	return s
}

func (s *Service) count(t *Topup, outcome string) { s.topups.WithLabelValues(t.Method, outcome).Inc() }

// invalid is a validation error of one field.
func invalid(field, reason string) error {
	return &users.ValidationError{Fields: []users.FieldError{{Field: field, Reason: reason}}}
}

// normalizeReference returns the stored form of a reference
// (billing.NormalizeReference), the same for every method.
func normalizeReference(method, raw string) (string, error) {
	ref := billing.NormalizeReference(raw)
	if method == MethodBkash || method == MethodNagad {
		if len(ref) < minTrxID || len(ref) > maxTrxID {
			return "", invalid("reference", fmt.Sprintf("must be the transaction ID (TrxID): %d-%d letters (A-Z) and digits", minTrxID, maxTrxID))
		}
		return ref, nil
	}
	if len(ref) < minReference || len(ref) > maxReference {
		return "", invalid("reference", fmt.Sprintf("must have %d-%d letters (A-Z) and digits; other characters are left out", minReference, maxReference))
	}
	return ref, nil
}

func validAmount(minor int64) error {
	if minor < MinTopup || minor > MaxTopup || minor%TopupStep != 0 {
		return invalid("amount_minor", fmt.Sprintf("must be %d-%d taka, without paisa", MinTopup/TopupStep, MaxTopup/TopupStep))
	}
	return nil
}

// entry is one change of a wallet.
type entry struct {
	kind        string
	amount      int64
	topupID     *uuid.UUID
	paymentID   *uuid.UUID
	description string
	actor       *uuid.UUID
	// capped refuses a change that takes the balance above MaxBalance.
	capped bool
}

// change is the only function that changes a balance: it locks the wallet
// (making it first if the customer has none), checks the new balance, and
// writes it with its ledger row. The caller holds the customer's user row
// (see the package comment) and authorised the change.
func change(ctx context.Context, tx pgx.Tx, userID uuid.UUID, e entry) (id, balance int64, err error) {
	if _, err := tx.Exec(ctx, `INSERT INTO customer_wallets (user_id, currency) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, Currency); err != nil {
		return 0, 0, fmt.Errorf("wallet: create: %w", err)
	}
	var before int64
	if err := tx.QueryRow(ctx, `SELECT balance_minor FROM customer_wallets WHERE user_id = $1 FOR UPDATE`, userID).Scan(&before); err != nil {
		return 0, 0, fmt.Errorf("wallet: lock: %w", err)
	}
	after := before + e.amount
	if after < 0 {
		return 0, 0, ErrInsufficientBalance
	}
	if e.capped && after > MaxBalance {
		return 0, 0, ErrLimitReached
	}
	if _, err := tx.Exec(ctx, `UPDATE customer_wallets SET balance_minor = $2 WHERE user_id = $1`, userID, after); err != nil {
		return 0, 0, fmt.Errorf("wallet: update balance: %w", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO customer_wallet_transactions
		(user_id, kind, amount_minor, balance_after, currency, topup_id, payment_id, description, actor_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		userID, e.kind, e.amount, after, Currency, e.topupID, e.paymentID, e.description, e.actor).Scan(&id); err != nil {
		return 0, 0, fmt.Errorf("wallet: insert ledger row: %w", err)
	}
	return id, after, nil
}

// Debit takes the price of a purchase from a customer's wallet
// (payments.Wallet) and returns the balance left. actorID is the customer;
// nil marks an automatic renewal (Transaction.Automatic).
func (Ledger) Debit(ctx context.Context, tx pgx.Tx, actorID *uuid.UUID, userID, paymentID uuid.UUID, amountMinor int64, description string) (int64, error) {
	if amountMinor < 1 {
		return 0, fmt.Errorf("wallet: invalid debit of %d", amountMinor)
	}
	_, balance, err := change(ctx, tx, userID, entry{kind: KindPurchase, amount: -amountMinor, paymentID: &paymentID,
		description: description, actor: actorID})
	return balance, err
}

// Refund puts money of a refunded purchase back into the customer's wallet
// (payments.Wallet), also above MaxBalance.
func (Ledger) Refund(ctx context.Context, tx pgx.Tx, actorID, userID, paymentID uuid.UUID, amountMinor int64, description string) error {
	if amountMinor < 1 {
		return fmt.Errorf("wallet: invalid refund of %d", amountMinor)
	}
	_, _, err := change(ctx, tx, userID, entry{kind: KindRefund, amount: amountMinor, paymentID: &paymentID,
		description: description, actor: &actorID})
	return err
}

// AccountSuspended implements users.LifecycleHook (nothing to do: the
// customer cannot sign in, and the money stays theirs).
func (s *Service) AccountSuspended(context.Context, pgx.Tx, uuid.UUID) error { return nil }

// AccountDeleted implements users.LifecycleHook: open top-ups are
// cancelled and the balance is forfeited. The caller holds the user row and
// audits the deletion.
func (s *Service) AccountDeleted(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE wallet_topups SET status = 'cancelled', decided_at = now()
		WHERE user_id = $1 AND status = 'pending'`, userID); err != nil {
		return fmt.Errorf("wallet: cancel top-ups of a deleted account: %w", err)
	}
	balance, err := s.Balance(ctx, tx, userID)
	if err != nil || balance == 0 {
		return err
	}
	_, _, err = change(ctx, tx, userID, entry{kind: KindForfeit, amount: -balance, description: "Account deleted"})
	return err
}
