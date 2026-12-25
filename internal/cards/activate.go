package cards

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// reasonCardReset is the revocation reason written by a card reset
// (migration 00029). card_signin (migration 00036) was written by a card
// sign-in on another device until the amendment of 2026-12-18; it stays in
// the schema for the devices it marked.
const reasonCardReset = "card_reset"

// SignInMethod is recorded as the method of a card sign-in.
const SignInMethod = "card"

// usableSQL is true for a card that can be activated or redeemed: unused,
// not suspended itself (ADR-0041), in a batch that is approved and neither
// suspended nor removed. Legacy batches keep an expiry date, which still
// applies.
const usableSQL = `c.status = 'available' AND c.suspended_at IS NULL AND b.approved_at IS NOT NULL AND b.suspended_at IS NULL AND b.removed_at IS NULL
	AND (b.expires_at IS NULL OR b.expires_at > now())`

// Activation is the result of activating a card.
type Activation struct {
	CardID       uuid.UUID
	UserID       uuid.UUID
	Tokens       *auth.TokenPair
	Device       *devices.Device
	Subscription *subscriptions.Subscription
	// Rebound is true when the card signed in an account that existed
	// already (after a reset, or a sign-in with one of its cards).
	Rebound bool
	// Device is nil when no device was asked for (a sign-in with the card
	// number alone, as the dashboard does), when the account's term has
	// ended (Subscription is nil too: the account renews with a new card,
	// POST /api/v1/cards/redeem, before it registers one), or when the
	// plan's device limit is reached (the customer removes a device first).
	// SignedInAgain is true for a sign-in with a card the account used
	// before (neither a first activation nor a rebind after a reset).
	SignedInAgain bool
}

// Activate signs in with a card (ADR-0031). No account is needed. dev is
// the device to register in the same request, or nil to sign in only (the
// dashboard, amendment of 2026-12-18):
//
//   - an unused card creates a card account, starts one term of the
//     card's plan from now, registers the device if one was given and
//     signs in;
//   - a card that was reset is bound again: the device, if given, is
//     registered on the card's account, which is signed in;
//   - any other card redeemed by an active card account signs that
//     account in, like a password: its devices and sessions are kept, and
//     the device, if given, is registered when the plan's device limit
//     allows (amendment of 2026-12-18). This is limited per card
//     (ruleSignInCard);
//   - a card redeemed by an e-mail account gives ErrCardInUse.
//
// A card account has as many devices as its plan allows, like an e-mail
// account. Whoever holds a card's number can sign its account in; a reset
// (by an administrator or the card's reseller) revokes the account's
// devices and sessions.
//
// Every other number, a suspended card's included (ADR-0041), gives
// ErrInvalidCard. Activation is rate limited per
// client address and by the fleet-wide budget of failed attempts
// (ruleFailedAnonymous), and fails closed.
func (s *Service) Activate(ctx context.Context, input string, dev *devices.Input) (*Activation, error) {
	// The fleet-wide budget first: while it is used up, an attempt is
	// refused without using the caller's per-address allowance.
	if err := s.checkFailureBudget(ctx, ruleFailedAnonymous, endpointActivate); err != nil {
		return nil, err
	}
	ip, _ := reqctx.ClientIP(ctx)
	if err := ratelimit.Enforce(ctx, s.limiter, ruleActivateIP, ratelimit.IPKey(ip)); err != nil {
		return nil, err
	}
	// The device is checked before the card, so a bad request cannot tell
	// whether a number is valid.
	if dev != nil {
		if err := dev.Validate(); err != nil {
			return nil, err
		}
	}
	number, ok := ParseNumber(input)
	if !ok {
		s.recordFailure(ctx, endpointActivate)
		return nil, ErrInvalidCard
	}
	var out *Activation
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			id, planID      uuid.UUID
			status          string
			redeemedBy      *uuid.UUID
			rebindAllowedAt *time.Time
			usable          bool
			suspended       bool
		)
		err := tx.QueryRow(ctx, `SELECT c.id, b.plan_id, c.status, c.redeemed_by, c.rebind_allowed_at, `+usableSQL+`,
			    c.suspended_at IS NOT NULL
			FROM cards c JOIN card_batches b ON b.id = c.batch_id WHERE c.code_hash = $1 FOR UPDATE OF c`,
			numberHash(s.key, number)).Scan(&id, &planID, &status, &redeemedBy, &rebindAllowedAt, &usable, &suspended)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidCard
		}
		if err != nil {
			return err
		}
		switch {
		case suspended:
			// A suspended card neither activates nor signs in (ADR-0041);
			// the answer is the uniform one.
			return ErrInvalidCard
		case usable:
			out, err = s.activateNew(ctx, tx, id, planID, dev)
			return err
		case status == "redeemed" && rebindAllowedAt != nil && redeemedBy != nil:
			out, err = s.rebind(ctx, tx, id, *redeemedBy, dev)
			return err
		case status == "redeemed" && redeemedBy != nil:
			out, err = s.signInAgain(ctx, tx, id, *redeemedBy, dev)
			return err
		case status == "redeemed":
			return ErrCardInUse
		default:
			return ErrInvalidCard // a suspended or removed batch
		}
	})
	switch {
	case errors.Is(err, ErrInvalidCard):
		s.recordFailure(ctx, endpointActivate)
	case errors.Is(err, ErrCardInUse):
		s.events.WithLabelValues("in_use").Inc()
	}
	if err != nil {
		return nil, err
	}
	if out.Device != nil {
		s.devices.Counted("registered", 1)
	}
	switch {
	case out.SignedInAgain:
		s.events.WithLabelValues("signed_in_again").Inc()
	case out.Rebound:
		s.events.WithLabelValues("rebound").Inc()
	default:
		s.events.WithLabelValues("activated").Inc()
		s.redeemed.Inc()
	}
	return out, nil
}

func (s *Service) activateNew(ctx context.Context, tx pgx.Tx, cardID, planID uuid.UUID, dev *devices.Input) (*Activation, error) {
	u, err := users.CreateCard(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := s.roles.GrantRole(ctx, tx, u.ID, s.customerRole, nil); err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(u.ID, "auth.registered").Target("user", u.ID.String()).
		With("kind", string(users.KindCard))); err != nil {
		return nil, err
	}
	// The term starts now, at activation: not when the card was made.
	f, err := s.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: u.ID, PlanID: planID, Source: subscriptions.SourceCard,
		Actor: &authctx.Principal{UserID: u.ID}, AllowArchived: true, Reason: "card " + cardID.String()})
	if err != nil {
		return nil, err
	}
	if err := markRedeemed(ctx, tx, cardID, u.ID, f.Subscription.ID); err != nil {
		return nil, err
	}
	var d *devices.Device
	if dev != nil {
		if d, err = s.devices.RegisterTx(ctx, tx, u.ID, *dev); err != nil {
			return nil, err
		}
	}
	pair, err := s.sessions.StartSessionTx(ctx, tx, u.ID, SignInMethod)
	if err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(u.ID, "cards.activated").Target("card", cardID.String()).
		With("subscription_id", f.Subscription.ID.String()).With("device_id", deviceIDOf(d))); err != nil {
		return nil, err
	}
	return &Activation{CardID: cardID, UserID: u.ID, Tokens: pair, Device: d, Subscription: f.Subscription}, nil
}

func markRedeemed(ctx context.Context, tx pgx.Tx, cardID, userID, subscriptionID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE cards SET status = 'redeemed', redeemed_at = now(), redeemed_by = $2, subscription_id = $3
		WHERE id = $1 AND status = 'available'`, cardID, userID, subscriptionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidCard // cannot happen under the row lock; never use a card twice
	}
	return nil
}

func (s *Service) rebind(ctx context.Context, tx pgx.Tx, cardID, userID uuid.UUID, dev *devices.Input) (*Activation, error) {
	u, err := users.GetByIDForUpdate(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if u.Kind != users.KindCard || u.Status != users.StatusActive {
		return nil, ErrInvalidCard
	}
	// A term that ended after the reset signs in without a device.
	d, sub, err := s.deviceIfCurrent(ctx, tx, u.ID, dev)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET rebind_allowed_at = NULL WHERE id = $1`, cardID); err != nil {
		return nil, err
	}
	pair, err := s.sessions.StartSessionTx(ctx, tx, u.ID, SignInMethod)
	if err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(u.ID, "cards.rebound").Target("card", cardID.String()).
		With("device_id", deviceIDOf(d))); err != nil {
		return nil, err
	}
	return &Activation{CardID: cardID, UserID: u.ID, Tokens: pair, Device: d, Subscription: sub, Rebound: true}, nil
}

// signInAgain signs a card account in with one of its cards, like a
// password (amendment of 2026-12-18): the account's devices and sessions
// are kept, and dev, if given, is registered when the term is current and
// the plan's device limit allows. A card redeemed by an e-mail account
// gives ErrCardInUse; one of a deleted or suspended card account gives
// ErrInvalidCard.
func (s *Service) signInAgain(ctx context.Context, tx pgx.Tx, cardID, userID uuid.UUID, dev *devices.Input) (*Activation, error) {
	u, err := users.GetByIDForUpdate(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if u.Kind != users.KindCard {
		return nil, ErrCardInUse
	}
	if u.Status != users.StatusActive {
		return nil, ErrInvalidCard // a deleted or suspended card account
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleSignInCard, cardID.String()); err != nil {
		return nil, err
	}
	d, sub, err := s.deviceIfCurrent(ctx, tx, u.ID, dev)
	if err != nil {
		return nil, err
	}
	pair, err := s.sessions.StartSessionTx(ctx, tx, u.ID, SignInMethod)
	if err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(u.ID, "cards.signed_in_again").Target("card", cardID.String()).
		With("device_id", deviceIDOf(d))); err != nil {
		return nil, err
	}
	return &Activation{CardID: cardID, UserID: u.ID, Tokens: pair, Device: d, Subscription: sub, Rebound: true, SignedInAgain: true}, nil
}

// deviceIfCurrent returns the subscription of a card account whose term is
// current, with dev registered on it when dev is given and the plan's
// device limit allows (otherwise a nil device: the customer removes a
// device, then adds this one). With no current term it registers nothing
// and returns nil for both (amendment of 2026-12-12).
func (s *Service) deviceIfCurrent(ctx context.Context, tx pgx.Tx, userID uuid.UUID, dev *devices.Input) (*devices.Device, *subscriptions.Subscription, error) {
	sub, err := subscriptions.ActiveForUpdate(ctx, tx, userID)
	if err != nil || sub == nil || dev == nil {
		return nil, sub, err
	}
	d, err := s.devices.RegisterTx(ctx, tx, userID, *dev)
	if errors.Is(err, devices.ErrLimitReached) {
		return nil, sub, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return d, sub, nil
}

// deviceIDOf is the audit value of a device that may not exist.
func deviceIDOf(d *devices.Device) any {
	if d == nil {
		return nil
	}
	return d.ID.String()
}

// AccountCardHint returns the last four digits of the card that created a
// card account (its first card), or "" when the account has none.
func (s *Service) AccountCardHint(ctx context.Context, userID uuid.UUID) (string, error) {
	var hint string
	err := s.pool.QueryRow(ctx, `SELECT c.code_hint FROM cards c JOIN users u ON u.id = c.redeemed_by
		WHERE c.redeemed_by = $1 AND u.kind = 'card' ORDER BY c.redeemed_at, c.id LIMIT 1`, userID).Scan(&hint)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("cards: account card: %w", err)
	}
	return hint, nil
}

// Redemption is a card redeemed by a signed-in account.
type Redemption struct {
	CardID       uuid.UUID
	Subscription *subscriptions.Subscription
	Created      bool
}

// Redeem applies a card to the caller's account: a new subscription, or
// one more term of the current subscription to the same plan. A card
// account renews this way; an e-mail account can too (that card is not
// bound to a device).
//
// Redemption is rate limited per account and per client address, and by
// the fleet-wide budget of failed attempts at its signed-in threshold
// (ruleFailedSignedIn): it keeps working while guessing has used up the
// budget for activation.
func (s *Service) Redeem(ctx context.Context, p *authctx.Principal, input string) (*Redemption, error) {
	if err := s.checkFailureBudget(ctx, ruleFailedSignedIn, endpointRedeem); err != nil {
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRedeemUser, p.UserID.String()); err != nil {
		return nil, err
	}
	ip, _ := reqctx.ClientIP(ctx)
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRedeemIP, ratelimit.IPKey(ip)); err != nil {
		return nil, err
	}
	number, ok := ParseNumber(input)
	if !ok {
		s.recordFailure(ctx, endpointRedeem)
		return nil, ErrInvalidCard
	}
	var out *Redemption
	err := idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		// The account is checked before the card, so this answer cannot
		// tell whether a number is valid.
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1`, p.UserID).Scan(&status); err != nil {
			return err
		}
		if status != string(users.StatusActive) {
			return subscriptions.ErrAccountNotEligible
		}
		var id, planID uuid.UUID
		var usable bool
		// A staff batch cannot be redeemed by the administrator who
		// created it: that would bypass the rule against granting yourself
		// a subscription. The answer is the uniform one.
		err := tx.QueryRow(ctx, `SELECT c.id, b.plan_id, `+usableSQL+`
			    AND NOT (b.reseller_id IS NULL AND b.created_by IS NOT DISTINCT FROM $2)
			FROM cards c JOIN card_batches b ON b.id = c.batch_id WHERE c.code_hash = $1 FOR UPDATE OF c`,
			numberHash(s.key, number), p.UserID).Scan(&id, &planID, &usable)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !usable) {
			return ErrInvalidCard
		}
		if err != nil {
			return err
		}
		f, err := s.subs.Fulfil(ctx, tx, subscriptions.FulfilRequest{UserID: p.UserID, PlanID: planID, Source: subscriptions.SourceCard,
			Actor: p, AllowArchived: true, Reason: "card " + id.String()})
		if err != nil {
			return err
		}
		if err := markRedeemed(ctx, tx, id, p.UserID, f.Subscription.ID); err != nil {
			return err
		}
		if _, err := notifications.Notify(ctx, tx, p.UserID, notifications.CardRedeemed, id.String(), map[string]string{
			"plan_name": f.Subscription.PlanName, "ends_at": f.Subscription.EndsAt.UTC().Format(time.RFC3339),
		}); err != nil {
			return err
		}
		out = &Redemption{CardID: id, Subscription: f.Subscription, Created: f.Created}
		return audit.Record(ctx, tx, audit.User(p.UserID, "cards.redeemed").Target("card", id.String()).
			With("subscription_id", f.Subscription.ID.String()).With("created", f.Created))
	})
	if errors.Is(err, ErrInvalidCard) {
		s.recordFailure(ctx, endpointRedeem)
	}
	if err != nil {
		return nil, err
	}
	s.redeemed.Inc()
	s.events.WithLabelValues("redeemed").Inc()
	return out, nil
}

// checkFailureBudget refuses an attempt with *ratelimit.ExceededError
// (429 rate_limited, Retry-After until the window ends) when the
// fleet-wide budget of failed attempts has reached r's limit. It does not
// count the attempt; recordFailure counts it if it fails. The check fails
// closed: without Valkey the answer is ratelimit.ErrUnavailable (503).
func (s *Service) checkFailureBudget(ctx context.Context, r ratelimit.Rule, endpoint string) error {
	d, err := s.limiter.Exceeded(ctx, r, failedKey)
	if err != nil {
		return err
	}
	if !d.Allowed {
		s.refused.WithLabelValues(endpoint).Inc()
		return &ratelimit.ExceededError{RetryAfter: d.RetryAfter}
	}
	return nil
}

// recordFailure counts an attempt that answered invalid_card against the
// fleet-wide budget. The attempt was processed, so its answer stays
// invalid_card even if the counter cannot be written: that is logged (the
// limiter also counts it as an error), never the number.
func (s *Service) recordFailure(ctx context.Context, endpoint string) {
	s.rejected.Inc()
	s.failed.WithLabelValues(endpoint).Inc()
	if _, err := s.limiter.Hit(ctx, ruleFailedSignedIn, failedKey); err != nil {
		s.log.WarnContext(ctx, "cards: failed attempt not counted against the fleet-wide budget",
			slog.String("endpoint", endpoint), slog.Any("error", err))
	}
}

// Reset is the result of a card reset.
type Reset struct {
	CardID         uuid.UUID
	Hint           string
	UserID         uuid.UUID
	ResetCount     int
	DevicesRevoked int
}

// ResetByNumber resets a used card given its number; ResetByID given its
// ID. Either lets the card be activated once more on a new device
// (ADR-0031): the card account's devices are revoked (their peers are
// removed from the nodes), its sessions end, its passkeys are deleted
// (ADR-0043), and the next activation of the
// same number binds the new device to the same account and subscription.
//
// resellerID scopes the reset to the cards of one reseller's batches
// (uuid.Nil: any card, for administrators). A card outside the scope is
// ErrCardNotFound, like an unknown one.
func (s *Service) ResetByNumber(ctx context.Context, actorID, resellerID uuid.UUID, input, reason string) (*Reset, error) {
	number, ok := ParseNumber(input)
	if !ok {
		return nil, ErrCardNotFound
	}
	return s.reset(ctx, actorID, resellerID, `c.code_hash = $1`, numberHash(s.key, number), reason)
}

// ResetByID resets a used card given its ID (see ResetByNumber).
func (s *Service) ResetByID(ctx context.Context, actorID, resellerID, cardID uuid.UUID, reason string) (*Reset, error) {
	return s.reset(ctx, actorID, resellerID, `c.id = $1`, cardID, reason)
}

func (s *Service) reset(ctx context.Context, actorID, resellerID uuid.UUID, where string, key any, reason string) (*Reset, error) {
	if err := ratelimit.Enforce(ctx, s.limiter, ruleResetActor, actorID.String()); err != nil {
		return nil, err
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Reset
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			id         uuid.UUID
			hint       string
			redeemedBy *uuid.UUID
			batchRes   *uuid.UUID
			suspended  bool
		)
		err := tx.QueryRow(ctx, `SELECT c.id, c.code_hint, c.redeemed_by, b.reseller_id, c.suspended_at IS NOT NULL
			FROM cards c JOIN card_batches b ON b.id = c.batch_id
			WHERE `+where+` AND c.status = 'redeemed' FOR UPDATE OF c`, key).Scan(&id, &hint, &redeemedBy, &batchRes, &suspended)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCardNotFound
		}
		if err != nil {
			return err
		}
		if resellerID != uuid.Nil && (batchRes == nil || *batchRes != resellerID) {
			return ErrCardNotFound
		}
		// A suspended card cannot be moved to a new device: it could not
		// sign the new one in.
		if suspended {
			return ErrCardState
		}
		u, err := users.GetByIDForUpdate(ctx, tx, *redeemedBy)
		if err != nil {
			return err
		}
		if u.Kind != users.KindCard {
			return ErrCardNotBound
		}
		if u.Status == users.StatusDeleted {
			return ErrCardNotFound
		}
		// Only a card whose term is current can be moved to a new device:
		// the reset ends every session, and a lapsed card account could
		// neither register the new device nor sign in to renew.
		sub, err := subscriptions.ActiveForUpdate(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if sub == nil {
			return ErrCardLapsed
		}
		n, err := s.devices.RevokeAllTx(ctx, tx, u.ID, reasonCardReset, &actorID)
		if err != nil {
			return err
		}
		if _, err := s.sessions.RevokeSessionsTx(ctx, tx, u.ID, reasonCardReset); err != nil {
			return err
		}
		// Whoever knew the card number may have added a passkey of their
		// own (ADR-0043); the holder of the new device adds theirs again.
		if _, err := s.sessions.RemovePasskeysTx(ctx, tx, u.ID, actorID, reasonCardReset); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `UPDATE cards SET rebind_allowed_at = now(), reset_count = reset_count + 1
			WHERE id = $1 RETURNING reset_count`, id).Scan(&count); err != nil {
			return err
		}
		e := audit.User(actorID, "cards.reset").Target("card", id.String()).
			With("user_id", u.ID.String()).With("devices_revoked", n).With("reset_count", count).With("reason", reason)
		if resellerID != uuid.Nil {
			e = e.With("reseller_id", resellerID.String())
		}
		out = &Reset{CardID: id, Hint: hint, UserID: u.ID, ResetCount: count, DevicesRevoked: n}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	s.devices.Counted("revoked", out.DevicesRevoked)
	s.events.WithLabelValues("reset").Inc()
	return out, nil
}

// AdminResetByNumber resets any card (cards:write).
func (s *Service) AdminResetByNumber(ctx context.Context, actor *authctx.Principal, input, reason string) (*Reset, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	return s.ResetByNumber(ctx, actor.UserID, uuid.Nil, input, reason)
}

// AdminResetByID resets any card (cards:write).
func (s *Service) AdminResetByID(ctx context.Context, actor *authctx.Principal, cardID uuid.UUID, reason string) (*Reset, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	return s.ResetByID(ctx, actor.UserID, uuid.Nil, cardID, reason)
}

// AccountCardMatches reports whether input is the number of a card the
// card account userID redeemed, as DeleteOwnAccount checks it. It confirms
// the owner of a card account before a passkey is added or removed
// (ADR-0043); the caller limits the attempts.
func (s *Service) AccountCardMatches(ctx context.Context, userID uuid.UUID, input string) (bool, error) {
	number, ok := ParseNumber(input)
	if !ok {
		return false, nil
	}
	var found bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cards c JOIN users u ON u.id = c.redeemed_by
		WHERE c.code_hash = $1 AND c.redeemed_by = $2 AND u.kind = 'card')`, numberHash(s.key, number), userID).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("cards: account card: %w", err)
	}
	return found, nil
}

// ErrNotCardAccount is returned when an account that is not a card account
// tries to delete itself with a card number.
var ErrNotCardAccount = errors.New("cards: not a card account")

// DeleteOwnAccount deletes the caller's card account (amendment of
// 2026-12-12 to ADR-0031). A card account has no password; it confirms
// with the number of any card it redeemed, which only its holder knows.
// Another number is ErrInvalidCard; an e-mail account gets
// ErrNotCardAccount (it confirms with its password instead). Attempts are
// limited per account (ruleDeleteUser).
func (s *Service) DeleteOwnAccount(ctx context.Context, p *authctx.Principal, input string) error {
	if s.accounts == nil {
		return errors.New("cards: account deletion is not configured")
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleDeleteUser, p.UserID.String()); err != nil {
		return err
	}
	number, ok := ParseNumber(input)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if u.Kind != users.KindCard {
			return ErrNotCardAccount
		}
		if !ok {
			return ErrInvalidCard
		}
		var cardID uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM cards WHERE code_hash = $1 AND redeemed_by = $2`,
			numberHash(s.key, number), u.ID).Scan(&cardID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidCard
		}
		if err != nil {
			return fmt.Errorf("cards: account card: %w", err)
		}
		return s.accounts.DeleteAccount(ctx, tx, u.ID, audit.User(u.ID, "users.self_deleted").Target("user", u.ID.String()).
			With("method", "card").With("card_id", cardID.String()))
	})
}
