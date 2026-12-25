package payments

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// WalletCurrency is the currency of customer wallets (wallet.Currency).
const WalletCurrency = "BDT"

// Wallet is a customer's prepaid balance (wallet.Ledger, ADR-0054). The
// caller holds the customer's user row (FOR UPDATE), so the balance cannot
// change until its transaction ends.
type Wallet interface {
	Balance(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error)
	// Pending is the sum of the top-ups that wait for approval.
	Pending(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error)
	// Debit pays for a purchase and returns the balance left. A nil actorID
	// is an automatic renewal.
	Debit(ctx context.Context, tx pgx.Tx, actorID *uuid.UUID, userID, paymentID uuid.UUID, amountMinor int64, description string) (int64, error)
	// Refund puts money of a purchase back.
	Refund(ctx context.Context, tx pgx.Tx, actorID, userID, paymentID uuid.UUID, amountMinor int64, description string) error
	// ReferenceCredited reports whether money with this normalised
	// reference was added to a wallet.
	ReferenceCredited(ctx context.Context, tx pgx.Tx, reference string) (bool, error)
}

var errNoWallet = errors.New("payments: this needs the wallet and, for customers, the rate limiter")

var ruleWalletPurchase = ratelimit.Rule{Name: "wallet.purchase.user", Limit: 20, Window: time.Hour}

// refuseUsed refuses a manual payment whose reference was credited to a
// wallet or belongs to another manual payment, however it was typed, and
// keeps the reference locked so that neither happens meanwhile. A
// reference without a key (too short, or no Latin letters and digits, such
// as "নগদ") is only compared as it was typed (payments_provider_ref_uq).
func (s *Service) refuseUsed(ctx context.Context, tx pgx.Tx, reference string) error {
	if s.wallet == nil {
		return errNoWallet
	}
	ref := billing.NormalizeReference(reference)
	if ref == "" {
		return nil
	}
	if err := billing.LockReference(ctx, tx, ref); err != nil {
		return err
	}
	used, err := s.wallet.ReferenceCredited(ctx, tx, ref)
	if err != nil {
		return err
	}
	if used {
		return ErrReferenceCredited
	}
	used, err = ManualReferenceUsed(ctx, tx, ref)
	if err == nil && used {
		return ErrDuplicateReference
	}
	return err
}

// ManualReferenceUsed reports whether a manual payment has the normalised
// reference (billing.NormalizeReference, not ""), however it was typed. The
// wallet module asks before it credits a top-up. The query uses
// payments_manual_reference_key_idx.
func ManualReferenceUsed(ctx context.Context, tx pgx.Tx, reference string) (bool, error) {
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments
		WHERE provider = 'manual' AND payment_reference_key(provider_ref) = $1)`, reference).Scan(&used); err != nil {
		return false, fmt.Errorf("payments: look up manual reference: %w", err)
	}
	return used, nil
}

// WalletPurchase is a plan term bought with the wallet.
type WalletPurchase struct {
	Payment      *Payment
	Subscription *subscriptions.Subscription
	// BalanceMinor is what is left in the wallet.
	BalanceMinor int64
}

// PayWithWallet buys one term of a public plan with the caller's balance:
// the invoice, the payment (ProviderWallet), the debit, the subscription
// term, the money ledger, the receipt and the audit event commit together
// or not at all. amountMinor is the price the customer saw; if it is no
// longer the price, nothing is bought (ErrPriceChanged). expectedEndsAt is
// the end of the subscription they saw, or nil: if it no longer ends then,
// nothing is bought (ErrSubscriptionChanged), so that a term the automatic
// renewal just bought is not bought again from an old page.
func (s *Service) PayWithWallet(ctx context.Context, p *authctx.Principal, planID uuid.UUID, amountMinor int64, expectedEndsAt *time.Time) (*WalletPurchase, error) {
	if s.wallet == nil || s.limiter == nil {
		return nil, errNoWallet
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleWalletPurchase, p.UserID.String()); err != nil {
		return nil, err
	}
	var out *WalletPurchase
	err := idempotency.Apply(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.payWithWallet(ctx, tx, p, planID, amountMinor, expectedEndsAt)
		return err
	})
	s.purchases.WithLabelValues(purchaseOutcome(err)).Inc()
	if err != nil {
		return nil, err
	}
	return out, nil
}

func purchaseOutcome(err error) string {
	switch {
	case err == nil:
		return "succeeded"
	case errors.Is(err, ErrInsufficientBalance):
		return "insufficient_balance"
	case errors.Is(err, ErrPriceChanged):
		return "price_changed"
	case errors.Is(err, ErrPlanUnavailable), errors.Is(err, ErrAccountInactive), errors.Is(err, subscriptions.ErrPlanChange),
		errors.Is(err, ErrSubscriptionSuspended), errors.Is(err, ErrSubscriptionChanged),
		errors.Is(err, ErrChangeUnavailable), errors.Is(err, ErrTooManyDevices):
		return "refused"
	}
	return "error"
}

func (s *Service) payWithWallet(ctx context.Context, tx pgx.Tx, p *authctx.Principal, planID uuid.UUID, amountMinor int64, expectedEndsAt *time.Time) (*WalletPurchase, error) {
	u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
	if err != nil {
		return nil, err
	}
	if u.Status != users.StatusActive {
		return nil, ErrAccountInactive
	}
	if expectedEndsAt != nil {
		sub, err := subscriptions.CurrentForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return nil, err
		}
		if sub == nil || !sub.EndsAt.Equal(*expectedEndsAt) {
			return nil, ErrSubscriptionChanged
		}
	}
	plan, err := sellable(ctx, tx, p.UserID, planID, WalletCurrency, true)
	if errors.Is(err, billing.ErrNoPrice) {
		return nil, ErrPlanUnavailable
	}
	if err != nil {
		return nil, err
	}
	price, _, err := billing.PriceFor(ctx, tx, p.UserID, plan, WalletCurrency)
	if err != nil {
		return nil, err
	}
	if price <= 0 {
		return nil, ErrPlanUnavailable // free plans are granted, not sold
	}
	if price != amountMinor {
		return nil, ErrPriceChanged
	}
	if err := refusePlanChange(ctx, tx, p.UserID, planID); err != nil {
		return nil, err
	}
	// Staff suspended it: the customer would pay for days they cannot use.
	var suspended bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions WHERE user_id = $1 AND status = 'suspended')`, p.UserID).
		Scan(&suspended); err != nil {
		return nil, fmt.Errorf("payments: read subscription: %w", err)
	}
	if suspended {
		return nil, ErrSubscriptionSuspended
	}
	out, _, err := s.buyTerm(ctx, tx, p.UserID, term{plan: plan, price: price}, p)
	if err != nil {
		return nil, err
	}
	// Buying by hand agrees to this plan and price for the next renewals
	// (ADR-0055).
	agreed, err := agreeByPurchase(ctx, tx, p.UserID, out.Subscription.ID, plan, price)
	if err != nil {
		return nil, err
	}
	ev := out.describe(audit.User(p.UserID, "payments.wallet_purchase"))
	if agreed {
		ev = ev.With("auto_renew_agreed", true)
	}
	return out, audit.Record(ctx, tx, ev)
}

// term is what buyTerm buys: one term of plan, for price.
type term struct {
	plan  *plans.Plan
	price int64
	// change: the current subscription is for another plan (ADR-0056). With
	// ChangeKeepingEnd, price is for its days left instead of a term, and
	// from is the name of its plan.
	change subscriptions.PlanChange
	from   string
	days   int
}

func (t term) invoice(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*billing.Invoice, error) {
	if t.change == subscriptions.ChangeKeepingEnd {
		return billing.CreateChangeInvoice(ctx, tx, userID, t.plan, WalletCurrency, t.from, t.price, t.days)
	}
	return billing.CreatePlanInvoice(ctx, tx, userID, t.plan, WalletCurrency)
}

// buyTerm buys one term of a locked plan with the wallet of a locked,
// active customer: the invoice, the payment, the debit and what settle
// does. The caller decided that the term may be sold at price, and records
// the audit event (describe). A nil actor is the automatic renewal. created
// reports that the customer had no current subscription.
func (s *Service) buyTerm(ctx context.Context, tx pgx.Tx, userID uuid.UUID, t term, actor *authctx.Principal) (out *WalletPurchase, created bool, err error) {
	// Checked before the invoice, so that a purchase that cannot be paid
	// uses up no invoice number. Debit checks again.
	balance, err := s.wallet.Balance(ctx, tx, userID)
	if err != nil {
		return nil, false, err
	}
	if balance < t.price {
		return nil, false, ErrInsufficientBalance
	}
	inv, err := t.invoice(ctx, tx, userID)
	if err != nil {
		return nil, false, err
	}
	// The plan is locked, but the customer's own price is not: it can have
	// changed between the check and the invoice.
	if inv.TotalMinor != t.price {
		return nil, false, ErrPriceChanged
	}
	pay, err := insertPayment(ctx, tx, inv, ProviderWallet, nil, nil)
	if err != nil {
		return nil, false, err
	}
	what, actorID := "Automatic renewal", (*uuid.UUID)(nil)
	if actor != nil {
		what, actorID = "Purchase", &actor.UserID
	}
	out = &WalletPurchase{}
	if out.BalanceMinor, err = s.wallet.Debit(ctx, tx, actorID, userID, pay.ID, t.price, what+", invoice "+fmt.Sprint(inv.Number)); err != nil {
		return nil, false, err
	}
	f, err := s.settle(ctx, tx, pay, inv, t.price, actor, false, t.change)
	if err != nil {
		return nil, false, err
	}
	out.Subscription = f.Subscription
	if out.Payment, err = getPayment(ctx, tx, pay.ID); err != nil {
		return nil, false, err
	}
	return out, f.Created, nil
}

// describe adds what was bought to an audit event.
func (w *WalletPurchase) describe(ev audit.Event) audit.Event {
	return ev.Target("payment", w.Payment.ID.String()).With("invoice_id", w.Payment.InvoiceID.String()).
		With("plan_id", w.Subscription.PlanID.String()).With("amount_minor", w.Payment.AmountMinor).
		With("balance_after", w.BalanceMinor).With("subscription_id", w.Subscription.ID.String())
}

// refundToWallet puts the refunded money of a wallet payment back into the
// customer's wallet. A deleted account has none to use.
func (s *Service) refundToWallet(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, customer *users.User, pay *Payment, amountMinor int64) error {
	if s.wallet == nil {
		return errNoWallet
	}
	if customer.Status == users.StatusDeleted {
		return ErrAccountDeleted
	}
	inv, err := billing.Get(ctx, tx, pay.InvoiceID)
	if err != nil {
		return err
	}
	return s.wallet.Refund(ctx, tx, actor.UserID, pay.UserID, pay.ID, amountMinor, "Refund, invoice "+fmt.Sprint(inv.Number))
}
