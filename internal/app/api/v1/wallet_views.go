package v1

import (
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

// --- customer wallets (ADR-0054) -----------------------------------------------------

type walletBalanceView struct {
	BalanceMinor int64  `json:"balance_minor"`
	Currency     string `json:"currency"`
}

type walletMethodView struct {
	Method string `json:"method"`
	Number string `json:"number"`
}

type walletTopupOfferView struct {
	MinMinor        int64              `json:"min_minor"`
	MaxMinor        int64              `json:"max_minor"`
	MaxBalanceMinor int64              `json:"max_balance_minor"`
	Methods         []walletMethodView `json:"methods"`
}

type walletView struct {
	walletBalanceView
	Topup walletTopupOfferView `json:"topup"`
}

func newWalletView(w *wallet.Wallet) walletView {
	v := walletView{walletBalanceView: walletBalanceView{BalanceMinor: w.BalanceMinor, Currency: wallet.Currency},
		Topup: walletTopupOfferView{MinMinor: wallet.MinTopup, MaxMinor: wallet.MaxTopup, MaxBalanceMinor: wallet.MaxBalance,
			Methods: []walletMethodView{}}}
	for _, m := range []string{wallet.MethodBkash, wallet.MethodNagad} {
		if n := w.Settings.Number(m); n != nil {
			v.Topup.Methods = append(v.Topup.Methods, walletMethodView{Method: m, Number: *n})
		}
	}
	return v
}

// walletTopupView is a top-up as its owner sees it.
type walletTopupView struct {
	ID           uuid.UUID  `json:"id"`
	Method       string     `json:"method"`
	Reference    string     `json:"reference"`
	AmountMinor  int64      `json:"amount_minor"`
	Currency     string     `json:"currency"`
	Status       string     `json:"status"`
	RejectReason *string    `json:"reject_reason"`
	DecidedAt    *time.Time `json:"decided_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

func newWalletTopupView(t *wallet.Topup) walletTopupView {
	return walletTopupView{ID: t.ID, Method: t.Method, Reference: t.Reference, AmountMinor: t.AmountMinor, Currency: t.Currency,
		Status: t.Status, RejectReason: t.RejectReason, DecidedAt: utcPtr(t.DecidedAt), CreatedAt: t.CreatedAt.UTC()}
}

type adminWalletTopupView struct {
	walletTopupView
	UserID        uuid.UUID  `json:"user_id"`
	UserEmail     *string    `json:"user_email"`
	UserCardLast4 *string    `json:"user_card_last4"`
	BalanceMinor  int64      `json:"balance_minor"`
	RecordedBy    *uuid.UUID `json:"recorded_by"`
	DecidedBy     *uuid.UUID `json:"decided_by"`
}

func newAdminWalletTopupView(t *wallet.AdminTopup) adminWalletTopupView {
	return adminWalletTopupView{walletTopupView: newWalletTopupView(&t.Topup), UserID: t.UserID, UserEmail: t.UserEmail,
		UserCardLast4: t.UserCardLast4, BalanceMinor: t.BalanceMinor, RecordedBy: t.RecordedBy, DecidedBy: t.DecidedBy}
}

// customerWalletTransactionView is a ledger row as the customer sees it:
// without who acted and why.
type customerWalletTransactionView struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	AmountMinor  int64      `json:"amount_minor"`
	BalanceAfter int64      `json:"balance_after"`
	Currency     string     `json:"currency"`
	Method       *string    `json:"method"`
	PlanName     *string    `json:"plan_name"`
	InvoiceID    *uuid.UUID `json:"invoice_id"`
	Automatic    bool       `json:"automatic"`
	CreatedAt    time.Time  `json:"created_at"`
}

func newCustomerWalletTransactionView(t *wallet.Transaction) customerWalletTransactionView {
	return customerWalletTransactionView{ID: t.ID, Kind: t.Kind, AmountMinor: t.AmountMinor, BalanceAfter: t.BalanceAfter, Currency: t.Currency,
		Method: t.Method, PlanName: t.PlanName, InvoiceID: t.InvoiceID, Automatic: t.Automatic(), CreatedAt: t.CreatedAt.UTC()}
}

type adminCustomerWalletTransactionView struct {
	customerWalletTransactionView
	Description string     `json:"description"`
	Reference   *string    `json:"reference"`
	ActorID     *uuid.UUID `json:"actor_id"`
	ActorEmail  *string    `json:"actor_email"`
}

func newAdminCustomerWalletTransactionView(t *wallet.Transaction) adminCustomerWalletTransactionView {
	return adminCustomerWalletTransactionView{customerWalletTransactionView: newCustomerWalletTransactionView(t), Description: t.Description,
		Reference: t.Reference, ActorID: t.ActorID, ActorEmail: t.ActorEmail}
}

type walletPurchaseView struct {
	Payment      paymentView      `json:"payment"`
	Subscription subscriptionView `json:"subscription"`
	BalanceMinor int64            `json:"balance_minor"`
}

func newWalletPurchaseView(p *payments.WalletPurchase) walletPurchaseView {
	return walletPurchaseView{Payment: newPaymentView(p.Payment), Subscription: newSubscriptionView(p.Subscription), BalanceMinor: p.BalanceMinor}
}

// autoRenewView is the automatic renewal, the same for the customer and for
// staff (ADR-0055).
type autoRenewView struct {
	Enabled      bool       `json:"enabled"`
	Status       string     `json:"status"`
	ChangesPlan  bool       `json:"changes_plan"`
	PlanID       *uuid.UUID `json:"plan_id"`
	PlanName     *string    `json:"plan_name"`
	DurationDays *int       `json:"duration_days"`
	AmountMinor  *int64     `json:"amount_minor"`
	AgreedMinor  *int64     `json:"agreed_minor"`
	AgreedDays   *int       `json:"agreed_days"`
	MissingMinor int64      `json:"missing_minor"`
	PendingMinor int64      `json:"pending_minor"`
	Excess       int        `json:"excess_devices"`
	Currency     string     `json:"currency"`
	RenewsAt     *time.Time `json:"renews_at"`
	EndsAt       *time.Time `json:"ends_at"`
}

func newAutoRenewView(a *payments.AutoRenew) autoRenewView {
	return autoRenewView{Enabled: a.Enabled, Status: a.Status, ChangesPlan: a.ChangesPlan, PlanID: a.PlanID, PlanName: a.PlanName, DurationDays: a.DurationDays,
		AmountMinor: a.AmountMinor, AgreedMinor: a.AgreedMinor, AgreedDays: a.AgreedDays, MissingMinor: a.MissingMinor, PendingMinor: a.PendingMinor, Excess: a.ExcessDevices, Currency: payments.WalletCurrency,
		RenewsAt: utcPtr(a.RenewsAt), EndsAt: utcPtr(a.EndsAt)}
}

// planChangeView is what changing to one plan costs now (ADR-0056).
type planChangeView struct {
	PlanID        uuid.UUID  `json:"plan_id"`
	Starts        string     `json:"starts"`
	AmountMinor   int64      `json:"amount_minor"`
	PriceMinor    int64      `json:"price_minor"`
	DurationDays  int        `json:"duration_days"`
	DaysLeft      int        `json:"days_left"`
	ExtraBytes    *int64     `json:"extra_bytes"`
	Currency      string     `json:"currency"`
	EndsAt        time.Time  `json:"ends_at"`
	RenewsAt      *time.Time `json:"renews_at"`
	ExcessDevices int        `json:"excess_devices"`
	Scheduled     bool       `json:"scheduled"`
}

func newPlanChangeView(c *payments.PlanChange) planChangeView {
	return planChangeView{PlanID: c.PlanID, Starts: c.Starts, AmountMinor: c.AmountMinor, PriceMinor: c.PriceMinor, DurationDays: c.DurationDays,
		DaysLeft: c.DaysLeft, ExtraBytes: c.ExtraBytes, Currency: payments.WalletCurrency, EndsAt: c.EndsAt.UTC(), RenewsAt: utcPtr(c.RenewsAt),
		ExcessDevices: c.ExcessDevices, Scheduled: c.Scheduled}
}

// planChangedView is a change that was made or scheduled; Purchase is null
// for the latter.
type planChangedView struct {
	Purchase  *walletPurchaseView `json:"purchase"`
	AutoRenew autoRenewView       `json:"auto_renew"`
}

func newPlanChangedView(c *payments.PlanChanged) planChangedView {
	out := planChangedView{AutoRenew: newAutoRenewView(c.AutoRenew)}
	if c.Purchase != nil {
		v := newWalletPurchaseView(c.Purchase)
		out.Purchase = &v
	}
	return out
}

type walletSummaryView struct {
	PendingTopups      int64  `json:"pending_topups"`
	PendingMinor       int64  `json:"pending_minor"`
	BalanceMinor       int64  `json:"balance_minor"`
	ToppedUpTodayMinor int64  `json:"topped_up_today_minor"`
	ToppedUpMonthMinor int64  `json:"topped_up_month_minor"`
	Currency           string `json:"currency"`
}

type walletSettingsView struct {
	BkashNumber *string    `json:"bkash_number"`
	NagadNumber *string    `json:"nagad_number"`
	UpdatedAt   *time.Time `json:"updated_at"`
	UpdatedBy   *uuid.UUID `json:"updated_by"`
}

func newWalletSettingsView(s *wallet.Settings) walletSettingsView {
	return walletSettingsView{BkashNumber: s.BkashNumber, NagadNumber: s.NagadNumber, UpdatedAt: utcPtr(s.UpdatedAt), UpdatedBy: s.UpdatedBy}
}

func viewsOf[T, V any](list []*T, view func(*T) V) []V {
	out := make([]V, len(list))
	for i, v := range list {
		out[i] = view(v)
	}
	return out
}
