package cards

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Administrator control of single cards (ADR-0041): showing a card's full
// number, and suspending or reactivating one card.

// getCard loads one card's state.
func getCard(ctx context.Context, db database.DBTX, id uuid.UUID) (*Card, error) {
	return scanCard(db.QueryRow(ctx, cardSelect+` WHERE c.id = $1`, id))
}

// Revealed is a card's full number, shown to an administrator.
type Revealed struct {
	Card   *Card
	Number string
}

// Reveal returns the full number of any card, whatever its state, to a
// holder of cards:reveal (ADR-0041). A reason is required. Every reveal is
// audited (admin.card_revealed, with the reason; never the number), counted
// on the card (revealed_at, revealed_by, reveal_count), and rate limited per
// administrator (ruleRevealActor), failing closed. A card made before
// numbers were sealed gives ErrNumberUnavailable.
func (s *Service) Reveal(ctx context.Context, actor *authctx.Principal, cardID uuid.UUID, reason string) (*Revealed, error) {
	if !actor.Has(PermReveal) {
		return nil, ErrForbidden
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRevealActor, actor.UserID.String()); err != nil {
		return nil, err
	}
	out := &Revealed{}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			sealed  []byte
			serial  int
			batchID uuid.UUID
		)
		err := tx.QueryRow(ctx, `SELECT code_sealed, serial, batch_id FROM cards WHERE id = $1 FOR UPDATE`, cardID).
			Scan(&sealed, &serial, &batchID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCardNotFound
		}
		if err != nil {
			return err
		}
		if sealed == nil {
			return ErrNumberUnavailable
		}
		if out.Number, err = openNumber(s.sealer, cardID, sealed); err != nil {
			return fmt.Errorf("cards: card %s: %w", cardID, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET revealed_at = now(), revealed_by = $2, reveal_count = reveal_count + 1 WHERE id = $1`,
			cardID, actor.UserID); err != nil {
			return err
		}
		if out.Card, err = getCard(ctx, tx, cardID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.card_revealed").Target("card", cardID.String()).
			With("batch_id", batchID.String()).With("serial", serial).With("status", string(out.Card.Status)).With("reason", reason))
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("number_revealed").Inc()
	return out, nil
}

// SuspendCard suspends one card (cards:write, ADR-0041). A suspended card
// can be neither activated, redeemed nor used to sign in, and cannot be
// reset. If the card was activated or redeemed and its subscription is
// active, the subscription is suspended too (the account's VPN peers are
// revoked); that needs subscriptions:write and the right to manage the
// account as well. The card is unused, or its subscription is not active
// (ended, already suspended): only the card is suspended.
func (s *Service) SuspendCard(ctx context.Context, actor *authctx.Principal, cardID uuid.UUID, reason string) (*Card, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Card
	var subSuspended bool
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			status, subStatus  string
			suspended, removed bool
			subID, account     *uuid.UUID
			endsAt             *time.Time
		)
		// Lock order: the card, then (in SuspendTx) the account and the
		// subscription, as activation does.
		err := tx.QueryRow(ctx, `SELECT c.status, c.suspended_at IS NOT NULL, b.removed_at IS NOT NULL, c.subscription_id, c.redeemed_by,
			    COALESCE(s.status, ''), s.ends_at
			FROM cards c JOIN card_batches b ON b.id = c.batch_id LEFT JOIN subscriptions s ON s.id = c.subscription_id
			WHERE c.id = $1 FOR UPDATE OF c`, cardID).Scan(&status, &suspended, &removed, &subID, &account, &subStatus, &endsAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCardNotFound
		}
		if err != nil {
			return err
		}
		switch {
		case suspended || status == "revoked":
			return ErrCardState
		case removed && status != "redeemed":
			// An unused card of a removed batch can never be used again.
			return ErrBatchRemoved
		}
		if status == "redeemed" && subID != nil && subStatus == "active" && endsAt != nil && endsAt.After(time.Now()) {
			if _, err := s.subs.SuspendTx(ctx, tx, actor, *subID, subscriptionReason(reason)); err != nil {
				return err
			}
			subSuspended = true
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET suspended_at = now(), suspended_by = $2, suspend_reason = $3, subscription_suspended = $4
			WHERE id = $1`, cardID, actor.UserID, reason, subSuspended); err != nil {
			return err
		}
		if out, err = getCard(ctx, tx, cardID); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "admin.card_suspended").Target("card", cardID.String()).
			With("reason", reason).With("subscription_suspended", subSuspended)
		if account != nil {
			e = e.With("user_id", account.String())
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	if subSuspended {
		s.subs.Observe("suspended")
	}
	s.events.WithLabelValues("card_suspended").Inc()
	return out, nil
}

// ReactivateCard lifts a card's suspension (cards:write). If suspending the
// card suspended its subscription, and that subscription is still
// suspended, it is reactivated as well (or ends, if its period ran out
// meanwhile); a suspension made some other way is left alone.
func (s *Service) ReactivateCard(ctx context.Context, actor *authctx.Principal, cardID uuid.UUID, reason string) (*Card, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Card
	var subEvent string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			suspended, subSuspended bool
			subID, account          *uuid.UUID
			subStatus               string
		)
		err := tx.QueryRow(ctx, `SELECT c.suspended_at IS NOT NULL, c.subscription_suspended, c.subscription_id, c.redeemed_by,
			    COALESCE(s.status, '')
			FROM cards c LEFT JOIN subscriptions s ON s.id = c.subscription_id
			WHERE c.id = $1 FOR UPDATE OF c`, cardID).Scan(&suspended, &subSuspended, &subID, &account, &subStatus)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCardNotFound
		}
		if err != nil {
			return err
		}
		if !suspended {
			return ErrCardState
		}
		if subSuspended && subID != nil && subStatus == "suspended" {
			if _, subEvent, err = s.subs.ReactivateTx(ctx, tx, actor, *subID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET suspended_at = NULL, suspended_by = NULL, suspend_reason = NULL,
			subscription_suspended = false WHERE id = $1`, cardID); err != nil {
			return err
		}
		if out, err = getCard(ctx, tx, cardID); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "admin.card_reactivated").Target("card", cardID.String()).
			With("reason", reason).With("subscription_result", subEvent)
		if account != nil {
			e = e.With("user_id", account.String())
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	if subEvent != "" {
		s.subs.Observe(subEvent)
	}
	s.events.WithLabelValues("card_reactivated").Inc()
	return out, nil
}

// subscriptionReason is the subscription's suspension reason for a card
// suspension: the card's reason with a prefix, within the 500 characters a
// reason may have.
func subscriptionReason(reason string) string {
	const prefix = "card suspended: "
	r := []rune(reason)
	if room := 500 - len(prefix); len(r) > room {
		r = r[:room]
	}
	return prefix + string(r)
}

// AccountCard is the card that created a card account (its first card).
type AccountCard struct {
	ID        uuid.UUID
	Serial    int
	Hint      string
	BatchID   uuid.UUID
	BatchName string
}

// AccountCards returns, for each of userIDs that is a card account, the
// card that created it (cards:read): what support reads to tell a card
// account apart. Accounts that are not card accounts are absent.
func (s *Service) AccountCards(ctx context.Context, actor *authctx.Principal, userIDs []uuid.UUID) (map[uuid.UUID]AccountCard, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	out := make(map[uuid.UUID]AccountCard, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (c.redeemed_by) c.redeemed_by, c.id, c.serial, c.code_hint, c.batch_id, b.name
		FROM cards c JOIN card_batches b ON b.id = c.batch_id JOIN users u ON u.id = c.redeemed_by
		WHERE c.redeemed_by = ANY($1) AND u.kind = 'card'
		ORDER BY c.redeemed_by, c.redeemed_at, c.id`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("cards: account cards: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var user uuid.UUID
		var c AccountCard
		if err := rows.Scan(&user, &c.ID, &c.Serial, &c.Hint, &c.BatchID, &c.BatchName); err != nil {
			return nil, err
		}
		out[user] = c
	}
	return out, rows.Err()
}
