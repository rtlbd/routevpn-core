// Package cards issues scratch cards and manages them: batches of 12-digit
// card numbers for a plan, activated from the app without an account and
// bound to one device (ADR-0031), and the card manager for administrators
// and resellers (ADR-0032): statistics, batch suspension and removal, and
// card resets. Administrators also suspend single cards and show a card's
// full number, one at a time; a reseller shows the number of one of their
// own unused cards (ADR-0041, amended). Card listings show each card's
// owner as far as the reader may see it (Viewer).
//
// A card number is shown when its batch is created. It is stored as a keyed
// hash, to look it up, and sealed (AES-GCM), so the unused cards of a batch
// can be exported again and an administrator with cards:reveal can show one
// card's number; a number is never stored in the clear. Activation
// and redemption are single-use under concurrency (a conditional update on a card locked in the same
// transaction), rate limited, and answer the same error for every number
// that cannot be used.
//
// Design: docs/modules/cards.md.
package cards

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "cards:read"
	PermWrite authctx.Permission = "cards:write"
	// PermReveal shows one card's full number (ADR-0041).
	PermReveal authctx.Permission = "cards:reveal"
	// PermApproveOwn approves the staff batches its holder makes when they
	// are made (ADR-0041).
	PermApproveOwn authctx.Permission = "cards:approve_own"
)

// Limits.
const (
	MaxBatch     = 10000
	maxNameChars = 100
	// MaxListed bounds batch and card listings.
	MaxListed = 200
)

// Errors.
var (
	// ErrInvalidCard is returned for every number that cannot be used
	// (malformed, unknown, in a suspended or removed batch, or already
	// used, for a renewal).
	ErrInvalidCard = errors.New("cards: the card number is not valid")
	// ErrCardInUse is returned when a card bound to a device is activated
	// again without a reset. Only someone holding a real number sees it.
	ErrCardInUse = errors.New("cards: the card is already in use on another device")
	// ErrCardNotFound is returned by a reset for a card that is not a used
	// card the caller may reset.
	ErrCardNotFound = errors.New("cards: card not found")
	// ErrCardNotBound is returned by a reset for a card an e-mail account
	// redeemed as a renewal: no device is bound to it.
	ErrCardNotBound = errors.New("cards: the card was redeemed by an e-mail account and is not bound to a device")
	// ErrCardLapsed is returned by a reset when the card's subscription is
	// not current (ended or suspended): the new device could not be
	// registered, and the card account, which has no other way to sign in,
	// would be locked out of renewing.
	ErrCardLapsed = errors.New("cards: the card's subscription is not current")
	// ErrSelfApproval is returned when an administrator approves a batch
	// they created: a second administrator has to.
	ErrSelfApproval = errors.New("cards: a batch must be approved by another administrator")
	ErrNotFound     = errors.New("cards: batch not found")
	ErrForbidden    = errors.New("cards: forbidden")
	ErrPlanArchived = errors.New("cards: the plan is archived")
	// ErrBatchRemoved is returned for a change to a removed batch.
	ErrBatchRemoved = errors.New("cards: the batch was removed")
	// ErrBatchState is returned when a batch is not in the state an
	// operation needs (suspending a suspended batch, reactivating an active one).
	ErrBatchState = errors.New("cards: not allowed in the batch's current state")
	// ErrCardState is returned when a card is not in the state an
	// operation needs (suspending a suspended card, resetting one).
	ErrCardState = errors.New("cards: not allowed in the card's current state")
	// ErrNumberUnavailable is returned when a card's number cannot be
	// shown: the card was made before numbers were sealed (migration 00031).
	ErrNumberUnavailable = errors.New("cards: the card's number was not kept")
)

var (
	ruleRedeemUser = ratelimit.Rule{Name: "cards.redeem.user", Limit: 10, Window: time.Hour}
	ruleRedeemIP   = ratelimit.Rule{Name: "cards.redeem.ip", Limit: 30, Window: time.Hour}
	// ruleActivateIP limits activations, which need no account, per client
	// address (fail closed). Guessing shows in rejected_total.
	ruleActivateIP = ratelimit.Rule{Name: "cards.activate.ip", Limit: 10, Window: time.Hour}
	ruleResetActor = ratelimit.Rule{Name: "cards.reset.user", Limit: 60, Window: time.Hour}
	// ruleSignInCard limits sign-ins with a used card, per card: a card
	// number signs its account in like a password (amendment of
	// 2026-12-18).
	ruleSignInCard = ratelimit.Rule{Name: "cards.signin.card", Limit: 20, Window: time.Hour}
	// ruleDeleteUser limits attempts to delete a card account with a card
	// number, per account.
	ruleDeleteUser = ratelimit.Rule{Name: "cards.delete.user", Limit: 5, Window: time.Hour}
	// ruleExportActor limits exports of unused card numbers per user.
	ruleExportActor = ratelimit.Rule{Name: "cards.export.user", Limit: 30, Window: time.Hour}
	// ruleRevealActor limits how many card numbers one administrator can
	// show (ADR-0041): enough for support, not for copying a batch.
	ruleRevealActor = ratelimit.Rule{Name: "cards.reveal.user", Limit: 20, Window: time.Hour}
)

// The fleet-wide budget of failed attempts. The limits above are per
// address and per account, so a guesser with many addresses is bounded
// only by this one: every attempt that answers invalid_card, on activation
// or redemption, from any client, counts against one counter (successes
// and refusals do not). Both rules share the counter (same Name, hence
// the same Valkey key and window) and differ only in where they refuse:
//
//   - ruleFailedAnonymous refuses activations (no account, nothing to
//     hold a guesser to) once 250 attempts failed in the window;
//   - ruleFailedSignedIn refuses redemptions only at 1000. A redemption
//     needs a signed-in, active account and is held to 10 an hour per
//     account, so it continues during an attack on activation: card
//     accounts and e-mail accounts can still renew. Refused activations
//     are not attempts and do not count, so anonymous guessing alone
//     never reaches 1000 (beyond requests in flight when the budget runs
//     out); getting there takes about 75 accounts guessing at once.
//
// Values: 250 per 15 minutes (1000 an hour) is 2.5 times the burst that
// fires RouteVPNCardGuessing (100 in 15 minutes), so operators are warned
// before customers are refused, and far above honest typos (the check
// digit catches them before the database, but they count). It bounds
// guessing at 24 000 numbers a day for activation (96 000 with
// redemption): with 100 000 unused cards among 10^11 numbers, one card
// every 40 days (10 days), instead of about two a day for 10 000 addresses
// at the per-address limit. The 15-minute window keeps a refusal short:
// Retry-After is at most 15 minutes. Fail closed, like every card limit.
const (
	failedWindow         = 15 * time.Minute
	failedLimitAnonymous = 250
	failedLimitSignedIn  = 1000
	// failedKey is the one key of the fleet-wide counter.
	failedKey = "all"
)

var (
	ruleFailedAnonymous = ratelimit.Rule{Name: "cards.failed.global", Limit: failedLimitAnonymous, Window: failedWindow}
	ruleFailedSignedIn  = ratelimit.Rule{Name: "cards.failed.global", Limit: failedLimitSignedIn, Window: failedWindow}
)

// Endpoints, as metric labels.
const (
	endpointActivate = "activate"
	endpointRedeem   = "redeem"
)

// Limiter is the part of *ratelimit.Limiter the service uses: Hit for the
// per-address and per-account limits, Exceeded for the fleet-wide budget
// of failed attempts, which counts failures only.
type Limiter interface {
	ratelimit.Hitter
	Exceeded(ctx context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error)
}

// BatchStatus is a batch's state.
type BatchStatus string

// Batch states.
const (
	// BatchPending: a staff batch waiting for a second administrator's
	// approval; its cards cannot be used yet.
	BatchPending   BatchStatus = "pending"
	BatchActive    BatchStatus = "active"
	BatchSuspended BatchStatus = "suspended"
	BatchRemoved   BatchStatus = "removed"
)

// Status is a card's state, derived from the card, its batch and the
// subscription it started.
type Status string

// Card states.
const (
	// NotActive: not activated yet; it can be.
	NotActive Status = "not_active"
	// Active: activated, and its subscription is current.
	Active Status = "active"
	// Expired: activated, and its subscription has ended.
	Expired Status = "expired"
	// Pending: not activated, and its batch waits for approval.
	Pending Status = "pending"
	// Suspended: the card itself is suspended (ADR-0041), or it was not
	// activated and its batch is suspended.
	Suspended Status = "suspended"
	// Removed: not activated, and its batch was removed.
	Removed Status = "removed"
)

// ValidStatus reports whether s is a card state.
func ValidStatus(s Status) bool {
	switch s {
	case NotActive, Active, Expired, Pending, Suspended, Removed:
		return true
	}
	return false
}

// statusSQL derives a card's Status from c (cards), b (card_batches) and s
// (the card's subscription, LEFT JOINed). A suspended card is suspended
// whether it was activated or not, unless it is an unused card of a
// removed batch.
const statusSQL = `CASE
	WHEN c.suspended_at IS NOT NULL AND c.status <> 'revoked' AND (c.status = 'redeemed' OR b.removed_at IS NULL) THEN 'suspended'
	WHEN c.status = 'redeemed' THEN
		CASE WHEN s.status IN ('active', 'suspended') AND s.ends_at > now() THEN 'active' ELSE 'expired' END
	WHEN c.status = 'revoked' OR b.removed_at IS NOT NULL THEN 'removed'
	WHEN b.approved_at IS NULL THEN 'pending'
	WHEN b.suspended_at IS NOT NULL THEN 'suspended'
	ELSE 'not_active' END`

// Counts are cards by state.
type Counts struct {
	NotActive, Active, Expired, Pending, Suspended, Removed int
}

// Batch is a set of cards for one plan.
type Batch struct {
	ID           uuid.UUID
	Name         string
	PlanID       uuid.UUID
	PlanName     string
	PlanDays     int
	ResellerID   *uuid.UUID
	ResellerName *string
	Count        int
	Status       BatchStatus
	Counts       Counts
	CreatedBy    *uuid.UUID
	CreatedAt    time.Time
	// ApprovedAt is nil while a staff batch waits for approval. ApprovedBy
	// is nil for a reseller's batch (approved when made) and for batches
	// made before approvals existed.
	ApprovedAt *time.Time
	ApprovedBy *uuid.UUID
	// SelfApproved: a holder of cards:approve_own approved the batch they
	// made (ADR-0041).
	SelfApproved  bool
	SuspendedAt   *time.Time
	SuspendReason *string
	RemovedAt     *time.Time
	RemoveReason  *string
}

// Card is one card's state (never its number).
type Card struct {
	ID uuid.UUID
	// Serial is the card's place in its batch, from 1, printed on the card.
	Serial      int
	Hint        string
	BatchID     uuid.UUID
	BatchName   string
	ResellerID  *uuid.UUID
	Status      Status
	ActivatedAt *time.Time
	// AccountID is the account the card was activated or redeemed on.
	AccountID          *uuid.UUID
	SubscriptionID     *uuid.UUID
	SubscriptionEndsAt *time.Time
	ResetCount         int
	// RebindPending: reset, waiting to be activated on a new device.
	RebindPending bool
	// SuspendedAt and SuspendReason are set while the card itself is
	// suspended (not its batch).
	SuspendedAt   *time.Time
	SuspendReason *string
	// NumberKept: the number is stored sealed and can be shown
	// (cards:reveal); false for cards made before migration 00031.
	NumberKept bool
	// RevealedAt and RevealedBy: the last time the full number was shown,
	// and by whom; RevealCount how often.
	RevealedAt  *time.Time
	RevealedBy  *uuid.UUID
	RevealCount int
	// Account is the card's owner as the reader may see it (Viewer); nil
	// for a card never used, or when the reader may not see it.
	Account *Account
	// owner is the stored owner, before the Viewer decides.
	owner *owner
}

// Stats summarise batches that were not removed.
type Stats struct {
	Batches int
	Cards   int
	Counts
}

// DeviceBinder registers and revokes devices inside a transaction
// (implemented by *devices.Service).
type DeviceBinder interface {
	RegisterTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, in devices.Input) (*devices.Device, error)
	RevokeAllTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, reason string, by *uuid.UUID) (int, error)
	// Counted updates the device metric after the transaction commits.
	Counted(event string, n int)
}

// Sessions signs card accounts in and out inside a transaction
// (implemented by *auth.Service).
type Sessions interface {
	StartSessionTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, method string) (*auth.TokenPair, error)
	RevokeSessionsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, reason string) (int64, error)
	// RemovePasskeysTx deletes the account's passkeys and audits it
	// (ADR-0043).
	RemovePasskeysTx(ctx context.Context, tx pgx.Tx, userID, actorID uuid.UUID, reason string) (int64, error)
}

// AccountDeleter deletes an account inside a transaction (implemented by
// *users.Service).
type AccountDeleter interface {
	DeleteAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, event audit.Event) error
}

// RoleGranter grants a role by name (implemented by internal/admin).
type RoleGranter interface {
	GrantRole(ctx context.Context, db database.DBTX, userID uuid.UUID, role string, grantedBy *uuid.UUID) error
}

// Config wires the service.
type Config struct {
	Pool    *pgxpool.Pool
	Subs    *subscriptions.Service
	Limiter Limiter
	Log     *slog.Logger
	// Registerer may be nil.
	Registerer prometheus.Registerer
	// Key keys the stored hashes of card numbers (DeriveKey).
	Key          []byte
	Devices      DeviceBinder
	Sessions     Sessions
	Roles        RoleGranter
	CustomerRole string
	// Accounts deletes card accounts (DeleteOwnAccount); it may be nil
	// where nothing deletes them (tools, tests).
	Accounts AccountDeleter
}

// Service implements card use cases.
type Service struct {
	pool         *pgxpool.Pool
	subs         *subscriptions.Service
	limiter      Limiter
	log          *slog.Logger
	key          []byte
	sealer       cipher.AEAD
	devices      DeviceBinder
	sessions     Sessions
	roles        RoleGranter
	customerRole string
	accounts     AccountDeleter
	redeemed     prometheus.Counter
	rejected     prometheus.Counter
	events       *prometheus.CounterVec
	// failed and refused follow the fleet-wide budget of failed attempts,
	// by endpoint (activate, redeem).
	failed  *prometheus.CounterVec
	refused *prometheus.CounterVec
}

// NewService returns the service.
func NewService(c Config) (*Service, error) {
	if c.Pool == nil || c.Subs == nil || c.Limiter == nil || c.Log == nil || c.Devices == nil || c.Sessions == nil ||
		c.Roles == nil || c.CustomerRole == "" {
		return nil, errors.New("cards: incomplete service configuration")
	}
	if len(c.Key) != KeySize {
		return nil, ErrKey
	}
	s := &Service{pool: c.Pool, subs: c.Subs, limiter: c.Limiter, log: c.Log, key: c.Key,
		devices: c.Devices, sessions: c.Sessions, roles: c.Roles, customerRole: c.CustomerRole, accounts: c.Accounts,
		redeemed: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "cards", Name: "redeemed_total",
			Help: "Cards activated or redeemed."}),
		rejected: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "cards", Name: "rejected_total",
			Help: "Activation and redemption attempts with a number that cannot be used (guessing shows here)."}),
		events: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "cards", Name: "events_total",
			Help: "Card events: activated, rebound, signed_in_again, redeemed, reset, in_use, batch_created, batch_approved, batch_suspended, batch_reactivated, batch_removed, numbers_exported, number_revealed, reseller_number_revealed, card_suspended, card_reactivated."},
			[]string{"event"}),
		failed: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "cards", Name: "failed_attempts_total",
			Help: "Activations and redemptions that failed with invalid_card, counted against the fleet-wide budget, by endpoint."},
			[]string{"endpoint"}),
		refused: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "cards", Name: "global_limit_refused_total",
			Help: "Activations and redemptions refused because the fleet-wide budget of failed attempts is used up, by endpoint."},
			[]string{"endpoint"}),
	}
	var err error
	if s.sealer, err = newSealer(c.Key); err != nil {
		return nil, err
	}
	if c.Registerer != nil {
		for _, col := range []prometheus.Collector{s.redeemed, s.rejected, s.events, s.failed, s.refused} {
			if err := c.Registerer.Register(col); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// NewBatch describes a batch to create.
type NewBatch struct {
	Name       string
	PlanID     uuid.UUID
	Count      int
	ResellerID *uuid.UUID
	// SelfApproved approves a staff batch when it is made, by its creator
	// (CreateBatch sets it for holders of cards:approve_own). Ignored for a
	// reseller's batch, which is always approved when made.
	SelfApproved bool
}

// ValidateName checks a batch name and returns it trimmed.
func ValidateName(name string) (string, bool) {
	n := strings.TrimSpace(name)
	return n, n != "" && utf8.RuneCountInString(n) <= maxNameChars && strings.IndexFunc(n, unicode.IsControl) < 0
}

func (n *NewBatch) validate() error {
	var fe []users.FieldError
	var ok bool
	if n.Name, ok = ValidateName(n.Name); !ok {
		fe = append(fe, users.FieldError{Field: "name", Reason: fmt.Sprintf("is required: at most %d characters without control characters", maxNameChars)})
	}
	if n.Count < 1 || n.Count > MaxBatch {
		fe = append(fe, users.FieldError{Field: "count", Reason: fmt.Sprintf("must be 1-%d", MaxBatch)})
	}
	if len(fe) > 0 {
		return &users.ValidationError{Fields: fe}
	}
	return nil
}

// CreateBatchTx creates a batch and its cards in tx and returns the card
// numbers. The plan must be active. The caller authorises and audits
// (administrators, or the reseller module, which debits the wallet in the
// same transaction). Cards never expire with their batch.
func (s *Service) CreateBatchTx(ctx context.Context, tx pgx.Tx, n NewBatch, createdBy uuid.UUID) (*Batch, []string, error) {
	if err := n.validate(); err != nil {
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
	// A reseller's batch is paid from its wallet and usable at once; a
	// staff batch waits for another administrator's approval (ApproveBatch),
	// unless its creator may approve their own (ADR-0041).
	self := n.SelfApproved && n.ResellerID == nil
	if _, err := tx.Exec(ctx, `INSERT INTO card_batches (id, name, plan_id, reseller_id, count, created_by, approved_at, approved_by, self_approved)
		VALUES ($1, $2, $3, $4, $5, $6, CASE WHEN $4::uuid IS NOT NULL OR $7 THEN now() END, CASE WHEN $7 THEN $6::uuid END, $7)`,
		id, n.Name, n.PlanID, n.ResellerID, n.Count, createdBy, self); err != nil {
		return nil, nil, fmt.Errorf("cards: insert batch: %w", err)
	}
	numbers := make([]string, 0, n.Count)
	seen := make(map[string]bool, n.Count)
	for len(numbers) < n.Count {
		c, err := newNumber()
		if err != nil {
			return nil, nil, err
		}
		if !seen[c] {
			seen[c] = true
			numbers = append(numbers, c)
		}
	}
	if err := s.insertNumbers(ctx, tx, id, numbers); err != nil {
		return nil, nil, err
	}
	b, err := getBatch(ctx, tx, id, uuid.Nil)
	if err != nil {
		return nil, nil, err
	}
	s.events.WithLabelValues("batch_created").Inc()
	return b, numbers, nil
}

// maxNumberRounds bounds the rounds of replacing numbers that clash with
// existing cards. With 10^11 numbers a clash is rare; several rounds in a
// row mean something else is wrong.
const maxNumberRounds = 5

// insertNumbers inserts the batch's cards, numbers[i] with serial i+1. A
// number that already exists is replaced, in place in numbers, and inserted
// again with the same serial.
func (s *Service) insertNumbers(ctx context.Context, tx pgx.Tx, batchID uuid.UUID, numbers []string) error {
	pending := make([]int, len(numbers))
	for i := range pending {
		pending[i] = i
	}
	for round := 0; len(pending) > 0; round++ {
		if round == maxNumberRounds {
			return errors.New("cards: could not generate unique card numbers")
		}
		ids := make([]uuid.UUID, len(pending))
		hashes := make([][]byte, len(pending))
		hints := make([]string, len(pending))
		serials := make([]int, len(pending))
		sealed := make([][]byte, len(pending))
		for j, i := range pending {
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			if sealed[j], err = sealNumber(s.sealer, id, numbers[i]); err != nil {
				return err
			}
			ids[j], hashes[j], hints[j], serials[j] = id, numberHash(s.key, numbers[i]), hint(numbers[i]), i+1
		}
		rows, err := tx.Query(ctx, `INSERT INTO cards (id, batch_id, code_hash, code_hint, serial, code_sealed)
			SELECT i, $1, h, x, n, z FROM unnest($2::uuid[], $3::bytea[], $4::text[], $5::int[], $6::bytea[]) AS t(i, h, x, n, z)
			ON CONFLICT (code_hash) DO NOTHING RETURNING code_hash`, batchID, ids, hashes, hints, serials, sealed)
		if err != nil {
			return err
		}
		inserted, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			return err
		}
		// Each inserted row accounts for one number: two equal new numbers
		// in one round insert one row, and the other is replaced.
		done := make(map[string]int, len(inserted))
		for _, h := range inserted {
			done[string(h)]++
		}
		var clashing []int
		for j, i := range pending {
			if h := string(hashes[j]); done[h] > 0 {
				done[h]--
				continue
			}
			c, err := newNumber()
			if err != nil {
				return err
			}
			numbers[i] = c
			clashing = append(clashing, i)
		}
		pending = clashing
	}
	return nil
}

// CreateBatch creates a staff batch (cards:write): no reseller, no wallet.
// The batch is pending: its cards work once another administrator approves
// it (ApproveBatch). A holder of cards:approve_own (superadmin) makes it
// approved at once, by themselves (ADR-0041); the audit records that.
func (s *Service) CreateBatch(ctx context.Context, actor *authctx.Principal, n NewBatch) (*Batch, []string, error) {
	if !actor.Has(PermWrite) {
		return nil, nil, ErrForbidden
	}
	n.ResellerID = nil
	n.SelfApproved = actor.Has(PermApproveOwn)
	var b *Batch
	var numbers []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if b, numbers, err = s.CreateBatchTx(ctx, tx, n, actor.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.card_batch_created").Target("card_batch", b.ID.String()).
			With("name", b.Name).With("plan_id", n.PlanID.String()).With("count", n.Count).With("self_approved", n.SelfApproved))
	})
	if err != nil {
		return nil, nil, err
	}
	return b, numbers, nil
}

// --- reading ---------------------------------------------------------------------

// Issuer narrows listings to who issued a batch.
type Issuer struct {
	// Staff: batches no reseller bought.
	Staff bool
	// ResellerID: one reseller's batches (uuid.Nil: any).
	ResellerID uuid.UUID
}

func (i Issuer) where(col string, args *[]any) string {
	switch {
	case i.Staff:
		return " AND " + col + " IS NULL"
	case i.ResellerID != uuid.Nil:
		*args = append(*args, i.ResellerID)
		return fmt.Sprintf(" AND %s = $%d", col, len(*args))
	}
	return ""
}

const batchSelect = `SELECT b.id, b.name, b.plan_id, p.name, p.duration_days, b.reseller_id, r.name, b.count,
	b.created_by, b.created_at, b.approved_at, b.approved_by, b.self_approved, b.suspended_at, b.suspend_reason, b.removed_at, b.remove_reason,
	k.not_active, k.active, k.expired, k.pending, k.suspended, k.removed
FROM card_batches b
JOIN plans p ON p.id = b.plan_id
LEFT JOIN resellers r ON r.id = b.reseller_id
CROSS JOIN LATERAL (
	SELECT count(*) FILTER (WHERE st = 'not_active') AS not_active, count(*) FILTER (WHERE st = 'active') AS active,
	       count(*) FILTER (WHERE st = 'expired') AS expired, count(*) FILTER (WHERE st = 'pending') AS pending,
	       count(*) FILTER (WHERE st = 'suspended') AS suspended, count(*) FILTER (WHERE st = 'removed') AS removed
	FROM (SELECT ` + statusSQL + ` AS st FROM cards c LEFT JOIN subscriptions s ON s.id = c.subscription_id WHERE c.batch_id = b.id) x
) k`

func scanBatch(row pgx.Row) (*Batch, error) {
	var b Batch
	err := row.Scan(&b.ID, &b.Name, &b.PlanID, &b.PlanName, &b.PlanDays, &b.ResellerID, &b.ResellerName, &b.Count,
		&b.CreatedBy, &b.CreatedAt, &b.ApprovedAt, &b.ApprovedBy, &b.SelfApproved, &b.SuspendedAt, &b.SuspendReason, &b.RemovedAt, &b.RemoveReason,
		&b.Counts.NotActive, &b.Counts.Active, &b.Counts.Expired, &b.Counts.Pending, &b.Counts.Suspended, &b.Counts.Removed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	switch {
	case b.RemovedAt != nil:
		b.Status = BatchRemoved
	case b.ApprovedAt == nil:
		b.Status = BatchPending
	case b.SuspendedAt != nil:
		b.Status = BatchSuspended
	default:
		b.Status = BatchActive
	}
	return &b, nil
}

// getBatch loads a batch; resellerID (not uuid.Nil) requires it to be that
// reseller's.
func getBatch(ctx context.Context, db database.DBTX, id, resellerID uuid.UUID) (*Batch, error) {
	b, err := scanBatch(db.QueryRow(ctx, batchSelect+` WHERE b.id = $1`, id))
	if err != nil {
		return nil, err
	}
	if resellerID != uuid.Nil && (b.ResellerID == nil || *b.ResellerID != resellerID) {
		return nil, ErrNotFound
	}
	return b, nil
}

// BatchFilter selects batches, newest first.
type BatchFilter struct {
	Issuer Issuer
	// Status: "" for every batch that was not removed, or one BatchStatus.
	Status BatchStatus
	// Query matches the batch name (case-insensitive substring).
	Query  string
	Before uuid.UUID
	Limit  int
}

// ListBatches returns batches with their card counts.
func ListBatches(ctx context.Context, db database.DBTX, f BatchFilter) ([]*Batch, error) {
	var args []any
	q := batchSelect + ` WHERE true`
	q += f.Issuer.where("b.reseller_id", &args)
	switch f.Status {
	case "":
		q += ` AND b.removed_at IS NULL`
	case BatchPending:
		q += ` AND b.removed_at IS NULL AND b.approved_at IS NULL`
	case BatchActive:
		q += ` AND b.removed_at IS NULL AND b.approved_at IS NOT NULL AND b.suspended_at IS NULL`
	case BatchSuspended:
		q += ` AND b.removed_at IS NULL AND b.approved_at IS NOT NULL AND b.suspended_at IS NOT NULL`
	case BatchRemoved:
		q += ` AND b.removed_at IS NOT NULL`
	default:
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "status", Reason: "must be pending, active, suspended or removed"}}}
	}
	if f.Query = strings.TrimSpace(f.Query); f.Query != "" {
		args = append(args, "%"+likeEscape(f.Query)+"%")
		q += fmt.Sprintf(` AND b.name ILIKE $%d`, len(args))
	}
	if f.Before != uuid.Nil {
		args = append(args, f.Before)
		q += fmt.Sprintf(` AND b.id < $%d`, len(args))
	}
	args = append(args, limit(f.Limit))
	q += fmt.Sprintf(` ORDER BY b.id DESC LIMIT $%d`, len(args))
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Batch{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func limit(n int) int {
	if n <= 0 || n > MaxListed {
		return MaxListed
	}
	return n
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// CardFilter selects cards, newest first.
type CardFilter struct {
	Issuer  Issuer
	BatchID uuid.UUID
	// Status: "" for every state, or one Status.
	Status Status
	// Query is a full card number, or its last 1-4 digits.
	Query string
	// Serial (not 0) is a card's serial, within BatchID or across batches.
	Serial int
	Before uuid.UUID
	Limit  int
	// Viewer decides what each card's Account shows (the zero Viewer: none).
	Viewer Viewer
}

// cardSelect reads a card with its owner: the account it was activated or
// redeemed on, and the reseller that account is a customer of.
const cardSelect = `SELECT c.id, c.serial, c.code_hint, c.batch_id, b.name, b.reseller_id, ` + statusSQL + `,
	c.redeemed_at, c.redeemed_by, c.subscription_id, s.ends_at, c.reset_count, c.rebind_allowed_at IS NOT NULL,
	c.suspended_at, c.suspend_reason, c.code_sealed IS NOT NULL, c.revealed_at, c.revealed_by, c.reveal_count,
	u.id, u.kind, u.status, u.email, rc.reseller_id
FROM cards c JOIN card_batches b ON b.id = c.batch_id LEFT JOIN subscriptions s ON s.id = c.subscription_id
LEFT JOIN users u ON u.id = c.redeemed_by LEFT JOIN reseller_customers rc ON rc.user_id = u.id`

func scanCard(row pgx.Row) (*Card, error) {
	var (
		c                         Card
		st                        string
		ownerID, customerOf       *uuid.UUID
		ownerKind, ownerStatus, e *string
	)
	err := row.Scan(&c.ID, &c.Serial, &c.Hint, &c.BatchID, &c.BatchName, &c.ResellerID, &st, &c.ActivatedAt, &c.AccountID,
		&c.SubscriptionID, &c.SubscriptionEndsAt, &c.ResetCount, &c.RebindPending,
		&c.SuspendedAt, &c.SuspendReason, &c.NumberKept, &c.RevealedAt, &c.RevealedBy, &c.RevealCount,
		&ownerID, &ownerKind, &ownerStatus, &e, &customerOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCardNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Status = Status(st)
	if ownerID != nil && ownerKind != nil && ownerStatus != nil {
		c.owner = &owner{id: *ownerID, kind: *ownerKind, status: *ownerStatus, customerOf: customerOf}
		if e != nil {
			c.owner.email = *e
		}
	}
	return &c, nil
}

// ListCards returns cards. Cards of removed batches that were never
// activated are listed only when asked for by status or batch; activated
// ones (active or expired) stay listed, so support can still find a
// customer's card. Each card's Account is what f.Viewer may see.
func (s *Service) ListCards(ctx context.Context, db database.DBTX, f CardFilter) ([]*Card, error) {
	if f.Status != "" && !ValidStatus(f.Status) {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "status", Reason: "must be not_active, active, expired, pending, suspended or removed"}}}
	}
	var args []any
	q := cardSelect + ` WHERE true`
	q += f.Issuer.where("b.reseller_id", &args)
	if f.BatchID != uuid.Nil {
		args = append(args, f.BatchID)
		q += fmt.Sprintf(` AND c.batch_id = $%d`, len(args))
	} else if f.Status != Removed {
		q += ` AND (b.removed_at IS NULL OR c.status = 'redeemed')`
	}
	if f.Status != "" {
		args = append(args, string(f.Status))
		q += fmt.Sprintf(` AND (`+statusSQL+`) = $%d`, len(args))
	}
	if query := strings.TrimSpace(f.Query); query != "" {
		if n, ok := ParseNumber(query); ok {
			args = append(args, numberHash(s.key, n))
			q += fmt.Sprintf(` AND c.code_hash = $%d`, len(args))
		} else if len(query) <= 4 && strings.Trim(query, "0123456789") == "" {
			args = append(args, "%"+query)
			q += fmt.Sprintf(` AND c.code_hint LIKE $%d`, len(args))
		} else {
			return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "q", Reason: "must be a 12-digit card number or its last 1-4 digits"}}}
		}
	}
	if f.Serial != 0 {
		if f.Serial < 1 || f.Serial > MaxBatch {
			return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "serial", Reason: fmt.Sprintf("must be 1-%d", MaxBatch)}}}
		}
		args = append(args, f.Serial)
		q += fmt.Sprintf(` AND c.serial = $%d`, len(args))
	}
	if f.Before != uuid.Nil {
		args = append(args, f.Before)
		q += fmt.Sprintf(` AND c.id < $%d`, len(args))
	}
	args = append(args, limit(f.Limit))
	q += fmt.Sprintf(` ORDER BY c.id DESC LIMIT $%d`, len(args))
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Card{}
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	f.Viewer.showAll(out)
	return out, nil
}

// GetStats summarises the batches that were not removed.
func GetStats(ctx context.Context, db database.DBTX, issuer Issuer) (*Stats, error) {
	var args []any
	q := `SELECT count(DISTINCT b.id), count(c.id),
		count(*) FILTER (WHERE c.id IS NOT NULL AND st.v = 'not_active'), count(*) FILTER (WHERE st.v = 'active'),
		count(*) FILTER (WHERE st.v = 'expired'), count(*) FILTER (WHERE c.id IS NOT NULL AND st.v = 'pending'),
		count(*) FILTER (WHERE c.id IS NOT NULL AND st.v = 'suspended')
		FROM card_batches b
		LEFT JOIN cards c ON c.batch_id = b.id
		LEFT JOIN subscriptions s ON s.id = c.subscription_id
		CROSS JOIN LATERAL (SELECT ` + statusSQL + ` AS v) st
		WHERE b.removed_at IS NULL`
	q += issuer.where("b.reseller_id", &args)
	var st Stats
	err := db.QueryRow(ctx, q, args...).Scan(&st.Batches, &st.Cards, &st.NotActive, &st.Active, &st.Expired, &st.Pending, &st.Suspended)
	return &st, err
}

// AdminListBatches lists batches (cards:read).
func (s *Service) AdminListBatches(ctx context.Context, actor *authctx.Principal, f BatchFilter) ([]*Batch, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return ListBatches(ctx, s.pool, f)
}

// AdminGetBatch returns a batch (cards:read).
func (s *Service) AdminGetBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Batch, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return getBatch(ctx, s.pool, id, uuid.Nil)
}

// AdminListCards lists cards (cards:read). Each card's owner is shown only
// to a holder of users:read (StaffViewer).
func (s *Service) AdminListCards(ctx context.Context, actor *authctx.Principal, f CardFilter) ([]*Card, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	f.Viewer = StaffViewer(actor)
	return s.ListCards(ctx, s.pool, f)
}

// AdminStats summarises batches (cards:read).
func (s *Service) AdminStats(ctx context.Context, actor *authctx.Principal, issuer Issuer) (*Stats, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return GetStats(ctx, s.pool, issuer)
}

// ResellerBatch returns one of a reseller's batches.
func (s *Service) ResellerBatch(ctx context.Context, resellerID, id uuid.UUID) (*Batch, error) {
	return getBatch(ctx, s.pool, id, resellerID)
}

// Pool exposes the database for the reseller module's scoped reads.
func (s *Service) Pool() *pgxpool.Pool { return s.pool }

// --- exporting unused cards again -------------------------------------------------

// Numbered is a card number with its serial.
type Numbered struct {
	Serial int
	Number string
}

// Export is a batch's unused cards, to print or sell again.
type Export struct {
	Batch *Batch
	Cards []Numbered
	// Unavailable counts unused cards whose number was not stored sealed
	// (made before numbers were sealed): they cannot be exported.
	Unavailable int
}

// ExportUnused returns the numbers of the batch's cards that are not active
// (never activated, in a batch that is neither suspended nor removed), in
// serial order. Activated cards are never exported. resellerID (not
// uuid.Nil) requires the batch to be that reseller's. The export is audited
// and rate limited per actor.
func (s *Service) ExportUnused(ctx context.Context, actorID, resellerID, batchID uuid.UUID) (*Export, error) {
	if err := ratelimit.Enforce(ctx, s.limiter, ruleExportActor, actorID.String()); err != nil {
		return nil, err
	}
	out := &Export{Cards: []Numbered{}}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if out.Batch, err = getBatch(ctx, tx, batchID, resellerID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT c.id, c.serial, c.code_sealed FROM cards c
			JOIN card_batches b ON b.id = c.batch_id LEFT JOIN subscriptions s ON s.id = c.subscription_id
			WHERE c.batch_id = $1 AND (`+statusSQL+`) = 'not_active' ORDER BY c.serial`, batchID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id     uuid.UUID
				serial int
				sealed []byte
			)
			if err := rows.Scan(&id, &serial, &sealed); err != nil {
				return err
			}
			if sealed == nil {
				out.Unavailable++
				continue
			}
			number, err := openNumber(s.sealer, id, sealed)
			if err != nil {
				return fmt.Errorf("cards: card %s: %w", id, err)
			}
			out.Cards = append(out.Cards, Numbered{Serial: serial, Number: number})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		e := audit.User(actorID, "cards.numbers_exported").Target("card_batch", batchID.String()).
			With("count", len(out.Cards)).With("unavailable", out.Unavailable)
		if resellerID != uuid.Nil {
			e = e.With("reseller_id", resellerID.String())
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("numbers_exported").Inc()
	return out, nil
}

// AdminExportUnused exports any batch's unused cards (cards:write: whoever
// holds the numbers can use them).
func (s *Service) AdminExportUnused(ctx context.Context, actor *authctx.Principal, batchID uuid.UUID) (*Export, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	return s.ExportUnused(ctx, actor.UserID, uuid.Nil, batchID)
}

// --- batch administration ---------------------------------------------------------

// batchState is a locked batch's lifecycle.
type batchState struct {
	pending, suspended, removed bool
	createdBy                   *uuid.UUID
}

// lockBatch locks a batch for a change.
func lockBatch(ctx context.Context, tx pgx.Tx, id uuid.UUID) (batchState, error) {
	var a, s, r *time.Time
	var st batchState
	err := tx.QueryRow(ctx, `SELECT approved_at, suspended_at, removed_at, created_by FROM card_batches WHERE id = $1 FOR UPDATE`, id).
		Scan(&a, &s, &r, &st.createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, ErrNotFound
	}
	st.pending, st.suspended, st.removed = a == nil, s != nil, r != nil
	return st, err
}

// ApproveBatch makes a pending staff batch's cards usable (cards:write).
// The administrator who created the batch cannot approve it: two people
// have to agree before staff-made cards are worth anything. A holder of
// cards:approve_own may (ADR-0041); the batch is then self-approved.
func (s *Service) ApproveBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Batch, error) {
	return s.changeBatch(ctx, actor, id, reason, "batch_approved", func(ctx context.Context, tx pgx.Tx, st batchState, _ string) error {
		if st.removed {
			return ErrBatchRemoved
		}
		if !st.pending {
			return ErrBatchState
		}
		// created_by is NULL only once the creator's account is gone, and
		// then anyone else may approve.
		self := st.createdBy != nil && *st.createdBy == actor.UserID
		if self && !actor.Has(PermApproveOwn) {
			return ErrSelfApproval
		}
		_, err := tx.Exec(ctx, `UPDATE card_batches SET approved_at = now(), approved_by = $2, self_approved = $3 WHERE id = $1`,
			id, actor.UserID, self)
		return err
	})
}

// SuspendBatch stops the batch's unused cards from being activated or
// redeemed until it is reactivated (cards:write). Cards already activated
// keep working.
func (s *Service) SuspendBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Batch, error) {
	return s.changeBatch(ctx, actor, id, reason, "batch_suspended", func(ctx context.Context, tx pgx.Tx, st batchState, reason string) error {
		if st.removed {
			return ErrBatchRemoved
		}
		// A pending batch's cards do not work yet: remove it to reject it.
		if st.suspended || st.pending {
			return ErrBatchState
		}
		_, err := tx.Exec(ctx, `UPDATE card_batches SET suspended_at = now(), suspended_by = $2, suspend_reason = $3 WHERE id = $1`,
			id, actor.UserID, reason)
		return err
	})
}

// ReactivateBatch lifts a suspension (cards:write).
func (s *Service) ReactivateBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Batch, error) {
	return s.changeBatch(ctx, actor, id, reason, "batch_reactivated", func(ctx context.Context, tx pgx.Tx, st batchState, _ string) error {
		if st.removed {
			return ErrBatchRemoved
		}
		if !st.suspended {
			return ErrBatchState
		}
		_, err := tx.Exec(ctx, `UPDATE card_batches SET suspended_at = NULL, suspended_by = NULL, suspend_reason = NULL WHERE id = $1`, id)
		return err
	})
}

// RemoveBatch removes a batch (cards:write). Removal is soft: the batch and
// its cards stay for the records (redemptions, subscriptions, wallet
// purchases), unused cards stop working for good, and the batch leaves the
// default listings and the statistics. It cannot be undone through the API.
// Reseller batches are not refunded. Removing a pending batch rejects it.
func (s *Service) RemoveBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*Batch, error) {
	return s.changeBatch(ctx, actor, id, reason, "batch_removed", func(ctx context.Context, tx pgx.Tx, st batchState, reason string) error {
		if st.removed {
			return ErrBatchRemoved
		}
		_, err := tx.Exec(ctx, `UPDATE card_batches SET removed_at = now(), removed_by = $2, remove_reason = $3 WHERE id = $1`,
			id, actor.UserID, reason)
		return err
	})
}

func (s *Service) changeBatch(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason, event string,
	change func(ctx context.Context, tx pgx.Tx, st batchState, reason string) error) (*Batch, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Batch
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		st, err := lockBatch(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := change(ctx, tx, st, reason); err != nil {
			return err
		}
		if out, err = getBatch(ctx, tx, id, uuid.Nil); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.card_"+event).Target("card_batch", id.String()).
			With("reason", reason).With("not_active", out.Counts.NotActive+out.Counts.Pending+out.Counts.Suspended))
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues(event).Inc()
	return out, nil
}
