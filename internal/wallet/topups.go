package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// maxRejectReason bounds the reason of a rejection, which the customer
// reads.
const maxRejectReason = 200

var methodNames = map[string]string{MethodBkash: "bKash", MethodNagad: "Nagad", MethodBank: "bank", MethodCash: "cash"}

func violates(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.ConstraintName == constraint
}

// referenceTaken is the unique index that lets one top-up at a time have a
// reference, whoever submitted it and with whichever method. A rejected or
// cancelled one frees it.
const referenceTaken = "wallet_topups_reference_uq"

// ReferenceCredited reports whether the normalised reference was credited
// to a wallet, whatever the method (payments.Wallet). The caller holds
// billing.LockReference.
func (Ledger) ReferenceCredited(ctx context.Context, tx pgx.Tx, reference string) (bool, error) {
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM wallet_topups WHERE reference = $1 AND status = 'approved')`, reference).
		Scan(&used); err != nil {
		return false, fmt.Errorf("wallet: look up reference: %w", err)
	}
	return used, nil
}

// Submit records that the caller sent money. It changes no balance: staff
// approve it. A transaction ID belongs to one payment, so a reference
// somebody submitted already is refused (ErrAlreadySubmitted), until staff
// reject that top-up or its customer cancels it.
func (s *Service) Submit(ctx context.Context, p *authctx.Principal, method string, amountMinor int64, reference string) (*Topup, error) {
	if method != MethodBkash && method != MethodNagad {
		return nil, invalid("method", "must be bkash or nagad")
	}
	if err := validAmount(amountMinor); err != nil {
		return nil, err
	}
	ref, err := normalizeReference(method, reference)
	if err != nil {
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleSubmit, p.UserID.String()); err != nil {
		return nil, err
	}
	var out *Topup
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		// The user row lock makes concurrent submissions count each other.
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if u.Status != users.StatusActive {
			return ErrAccountInactive
		}
		set, err := readSettings(ctx, tx, "")
		if err != nil {
			return err
		}
		if set.Number(method) == nil {
			return ErrMethodUnavailable
		}
		// Without the reference's lock: Approve checks again, with it.
		if err := s.refuseManual(ctx, tx, ref); err != nil {
			return err
		}
		var pending int
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM wallet_topups WHERE user_id = $1 AND status = 'pending'),
			EXISTS (SELECT 1 FROM wallet_topups WHERE reference = $2 AND status IN ('pending', 'approved'))`,
			p.UserID, ref).Scan(&pending, &taken); err != nil {
			return fmt.Errorf("wallet: count pending: %w", err)
		}
		if taken {
			return ErrAlreadySubmitted
		}
		if pending >= MaxPending {
			return ErrTooManyPending
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		out, err = scanTopup(tx.QueryRow(ctx, `INSERT INTO wallet_topups AS t (id, user_id, method, reference, amount_minor, currency)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+topupColumns, id, p.UserID, method, ref, amountMinor, Currency))
		if violates(err, referenceTaken) {
			return ErrAlreadySubmitted // by another customer at the same time
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, topupEvent(p.UserID, "wallet.topup_submitted", out))
	})
	if err != nil {
		return nil, err
	}
	s.count(out, "submitted")
	return out, nil
}

func topupEvent(actor uuid.UUID, action string, t *Topup) audit.Event {
	return audit.User(actor, action).Target("wallet_topup", t.ID.String()).With("user_id", t.UserID.String()).
		With("method", t.Method).With("reference", t.Reference).With("amount_minor", t.AmountMinor)
}

// refuseManual refuses a reference that belongs to a manual payment.
func (s *Service) refuseManual(ctx context.Context, tx pgx.Tx, ref string) error {
	used, err := s.manualExists(ctx, tx, ref)
	if err != nil {
		return err
	}
	if used {
		return ErrReferenceUsed
	}
	return nil
}

func lockTopup(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Topup, error) {
	return scanTopup(tx.QueryRow(ctx, `SELECT `+topupColumns+` FROM wallet_topups t WHERE t.id = $1 FOR UPDATE`, id))
}

// Cancel withdraws one of the caller's pending top-ups.
func (s *Service) Cancel(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*Topup, error) {
	var out *Topup
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
			return err
		}
		t, err := scanTopup(tx.QueryRow(ctx, `SELECT `+topupColumns+` FROM wallet_topups t WHERE t.id = $1 AND t.user_id = $2 FOR UPDATE`,
			id, p.UserID))
		if err != nil {
			return err
		}
		if t.Status != StatusPending {
			return ErrInvalidState
		}
		if out, err = scanTopup(tx.QueryRow(ctx, `UPDATE wallet_topups t SET status = 'cancelled', decided_at = now()
			WHERE t.id = $1 RETURNING `+topupColumns, id)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, topupEvent(p.UserID, "wallet.topup_cancelled", out))
	})
	if err != nil {
		return nil, err
	}
	s.count(out, "cancelled")
	return out, nil
}

// decide runs fn on a pending top-up, locked, after authorising the actor
// against the customer, and returns the top-up after it.
func (s *Service) decide(ctx context.Context, actor *authctx.Principal, id uuid.UUID, fn func(tx pgx.Tx, u *users.User, t *Topup) error) (*AdminTopup, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var out *AdminTopup
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM wallet_topups WHERE id = $1`, id).Scan(&owner); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("wallet: read top-up: %w", err)
		}
		u, err := s.manager.CheckManage(ctx, tx, actor, owner, PermWrite)
		if err != nil {
			return err
		}
		t, err := lockTopup(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.Status != StatusPending {
			return ErrInvalidState
		}
		if err := fn(tx, u, t); err != nil {
			return err
		}
		out, err = getAdminTopup(ctx, tx, id)
		return err
	})
	return out, err
}

// Approve credits a pending top-up, once. Staff saw the money: the Core
// cannot check a transaction ID.
func (s *Service) Approve(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*AdminTopup, error) {
	out, err := s.decide(ctx, actor, id, func(tx pgx.Tx, u *users.User, t *Topup) error {
		if u.Status == users.StatusDeleted {
			return ErrAccountDeleted
		}
		if err := billing.LockReference(ctx, tx, t.Reference); err != nil {
			return err
		}
		if err := s.refuseManual(ctx, tx, t.Reference); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE wallet_topups SET status = 'approved', decided_by = $2, decided_at = now() WHERE id = $1`,
			t.ID, actor.UserID); err != nil {
			return fmt.Errorf("wallet: approve: %w", err)
		}
		return credit(ctx, tx, actor, t, "admin.wallet_topup_approved")
	})
	if err != nil {
		return nil, err
	}
	s.count(&out.Topup, "approved")
	return out, nil
}

// credit puts an approved top-up into the wallet, tells the customer and
// audits it.
func credit(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, t *Topup, action string) error {
	_, balance, err := change(ctx, tx, t.UserID, entry{kind: KindTopup, amount: t.AmountMinor, topupID: &t.ID,
		description: "Top-up, " + methodNames[t.Method] + " " + t.Reference, actor: &actor.UserID, capped: true})
	if err != nil {
		return err
	}
	if _, err := notifications.Notify(ctx, tx, t.UserID, notifications.WalletToppedUp, t.ID.String(), map[string]string{
		"amount_minor": fmt.Sprint(t.AmountMinor), "currency": t.Currency, "balance_minor": fmt.Sprint(balance)}); err != nil {
		return err
	}
	return audit.Record(ctx, tx, topupEvent(actor.UserID, action, t).With("balance_after", balance))
}

// Reject refuses a pending top-up; the customer is told why.
func (s *Service) Reject(ctx context.Context, actor *authctx.Principal, id uuid.UUID, reason string) (*AdminTopup, error) {
	reason, err := users.ValidateReason(reason)
	if err != nil || utf8.RuneCountInString(reason) > maxRejectReason {
		return nil, invalid("reason", fmt.Sprintf("is required, at most %d characters, without control characters", maxRejectReason))
	}
	out, err := s.decide(ctx, actor, id, func(tx pgx.Tx, _ *users.User, t *Topup) error {
		if _, err := tx.Exec(ctx, `UPDATE wallet_topups SET status = 'rejected', reject_reason = $2, decided_by = $3, decided_at = now()
			WHERE id = $1`, t.ID, reason, actor.UserID); err != nil {
			return fmt.Errorf("wallet: reject: %w", err)
		}
		if _, err := notifications.Notify(ctx, tx, t.UserID, notifications.WalletTopupRejected, t.ID.String(), map[string]string{
			"amount_minor": fmt.Sprint(t.AmountMinor), "currency": t.Currency, "reference": t.Reference, "reason": reason}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, topupEvent(actor.UserID, "admin.wallet_topup_rejected", t).With("reason", reason))
	})
	if err != nil {
		return nil, err
	}
	s.count(&out.Topup, "rejected")
	return out, nil
}

// TopUp records money staff received from a customer and credits it at
// once, as an approved top-up.
func (s *Service) TopUp(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, method string, amountMinor int64, reference string) (*AdminTopup, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if methodNames[method] == "" {
		return nil, invalid("method", "must be bkash, nagad, bank or cash")
	}
	if err := validAmount(amountMinor); err != nil {
		return nil, err
	}
	ref, err := normalizeReference(method, reference)
	if err != nil {
		return nil, err
	}
	var out *AdminTopup
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.manage(ctx, tx, actor, userID); err != nil {
			return err
		}
		if err := billing.LockReference(ctx, tx, ref); err != nil {
			return err
		}
		if err := s.refuseManual(ctx, tx, ref); err != nil {
			return err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		t, err := scanTopup(tx.QueryRow(ctx, `INSERT INTO wallet_topups AS t
			(id, user_id, method, reference, amount_minor, currency, status, recorded_by, decided_by, decided_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'approved', $7, $7, now()) RETURNING `+topupColumns,
			id, userID, method, ref, amountMinor, Currency, actor.UserID))
		if violates(err, referenceTaken) {
			return ErrAlreadySubmitted
		}
		if err != nil {
			return err
		}
		if err := credit(ctx, tx, actor, t, "admin.wallet_topped_up"); err != nil {
			return err
		}
		out, err = getAdminTopup(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.count(&out.Topup, "recorded")
	return out, nil
}

// manage authorises a change of an account's wallet and locks the account,
// which must not be deleted.
func (s *Service) manage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID uuid.UUID) error {
	u, err := s.manager.CheckManage(ctx, tx, actor, userID, PermWrite)
	if err != nil {
		return err
	}
	if u.Status == users.StatusDeleted {
		return ErrAccountDeleted
	}
	return nil
}

// Adjust corrects a balance by a signed amount. The reason is for staff:
// the customer sees only that there was a correction.
func (s *Service) Adjust(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, amountMinor int64, reason string) (*Transaction, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if amountMinor == 0 || amountMinor > maxAdjustment || amountMinor < -maxAdjustment {
		return nil, invalid("amount_minor", "must not be 0, and at most 1000000000000 either way")
	}
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	var out *Transaction
	err = idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.manage(ctx, tx, actor, userID); err != nil {
			return err
		}
		id, balance, err := change(ctx, tx, userID, entry{kind: KindAdjustment, amount: amountMinor, description: "Adjustment: " + reason,
			actor: &actor.UserID, capped: amountMinor > 0})
		if err != nil {
			return err
		}
		if out, err = getTransaction(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.wallet_adjusted").Target("user", userID.String()).
			With("amount_minor", amountMinor).With("balance_after", balance).With("reason", reason))
	})
	return out, err
}

// NewSettings replaces the numbers customers send money to; nil takes the
// method off offer.
type NewSettings struct {
	BkashNumber *string
	NagadNumber *string
	// UpdatedAt is the one of the settings that were read (nil: never
	// saved).
	UpdatedAt *time.Time
}

func (n NewSettings) validate() error {
	var fields []users.FieldError
	for _, v := range []struct {
		field string
		value *string
	}{{"bkash_number", n.BkashNumber}, {"nagad_number", n.NagadNumber}} {
		if v.value != nil && !numberPattern.MatchString(*v.value) {
			fields = append(fields, users.FieldError{Field: v.field, Reason: "must be a mobile number of 11 digits such as 01712345678, or null"})
		}
	}
	if len(fields) > 0 {
		return &users.ValidationError{Fields: fields}
	}
	return nil
}

// unchanged refuses settings that somebody saved after the caller read
// them.
func (n NewSettings) unchanged(s *Settings) error {
	if (n.UpdatedAt == nil) != (s.UpdatedAt == nil) || (n.UpdatedAt != nil && !n.UpdatedAt.Equal(*s.UpdatedAt)) {
		return ErrSettingsChanged
	}
	return nil
}

// SetSettings replaces the numbers customers send money to
// (payments:write). A wrong number sends customers' money to a stranger, so
// the caller confirms with their password (and an authenticator code when
// two-factor authentication is on), and the audit log keeps the old and
// the new numbers.
func (s *Service) SetSettings(ctx context.Context, actor *authctx.Principal, n NewSettings, re auth.Reauth) (*Settings, error) {
	if !actor.Has(PermWrite) || s.reauth == nil {
		return nil, ErrForbidden
	}
	if err := n.validate(); err != nil {
		return nil, err
	}
	// Checked again under the lock; here first, so that an authenticator
	// code is not used up for nothing.
	now, err := readSettings(ctx, s.pool, "")
	if err != nil {
		return nil, err
	}
	if err := n.unchanged(now); err != nil {
		return nil, err
	}
	if err := s.reauth.Reauthenticate(ctx, actor, re); err != nil {
		return nil, err
	}
	var out *Settings
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.reauth.LockLiveSession(ctx, tx, actor); err != nil {
			return err
		}
		old, err := readSettings(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}
		if err := n.unchanged(old); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE wallet_settings SET bkash_number = $1, nagad_number = $2, updated_at = now(), updated_by = $3`,
			n.BkashNumber, n.NagadNumber, actor.UserID); err != nil {
			return fmt.Errorf("wallet: save settings: %w", err)
		}
		if out, err = readSettings(ctx, tx, ""); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.wallet_settings_updated").Target("wallet_settings", "default").
			With("bkash_number", n.BkashNumber).With("previous_bkash_number", old.BkashNumber).
			With("nagad_number", n.NagadNumber).With("previous_nagad_number", old.NagadNumber))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
