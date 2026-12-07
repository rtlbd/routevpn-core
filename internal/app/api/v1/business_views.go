package v1

import (
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/vouchers"
)

// --- billing and payments --------------------------------------------------------

type invoiceLineView struct {
	Kind         string     `json:"kind"`
	PlanID       *uuid.UUID `json:"plan_id"`
	Description  string     `json:"description"`
	Quantity     int        `json:"quantity"`
	UnitMinor    int64      `json:"unit_minor"`
	AmountMinor  int64      `json:"amount_minor"`
	DurationDays *int       `json:"duration_days"`
}

type invoiceView struct {
	ID         uuid.UUID         `json:"id"`
	Number     int64             `json:"number"`
	UserID     uuid.UUID         `json:"user_id"`
	Status     string            `json:"status"`
	Currency   string            `json:"currency"`
	TotalMinor int64             `json:"total_minor"`
	Lines      []invoiceLineView `json:"lines"`
	CreatedAt  time.Time         `json:"created_at"`
	PaidAt     *time.Time        `json:"paid_at"`
	VoidedAt   *time.Time        `json:"voided_at"`
	RefundedAt *time.Time        `json:"refunded_at"`
}

func newInvoiceView(i *billing.Invoice) invoiceView {
	v := invoiceView{ID: i.ID, Number: i.Number, UserID: i.UserID, Status: i.Status, Currency: i.Currency, TotalMinor: i.TotalMinor,
		Lines: make([]invoiceLineView, len(i.Lines)), CreatedAt: i.CreatedAt, PaidAt: i.PaidAt, VoidedAt: i.VoidedAt, RefundedAt: i.RefundedAt}
	for k, l := range i.Lines {
		v.Lines[k] = invoiceLineView{Kind: l.Kind, PlanID: l.PlanID, Description: l.Description, Quantity: l.Quantity, UnitMinor: l.UnitMinor,
			AmountMinor: l.AmountMinor, DurationDays: l.DurationDays}
	}
	return v
}

func newInvoiceViews(list []*billing.Invoice) []invoiceView {
	out := make([]invoiceView, len(list))
	for i, inv := range list {
		out[i] = newInvoiceView(inv)
	}
	return out
}

// paymentView is a payment as its owner sees it.
type paymentView struct {
	ID            uuid.UUID  `json:"id"`
	InvoiceID     uuid.UUID  `json:"invoice_id"`
	Provider      string     `json:"provider"`
	AmountMinor   int64      `json:"amount_minor"`
	Currency      string     `json:"currency"`
	Status        string     `json:"status"`
	CheckoutURL   *string    `json:"checkout_url"`
	FailureReason *string    `json:"failure_reason"`
	RefundedMinor int64      `json:"refunded_minor"`
	CreatedAt     time.Time  `json:"created_at"`
	SucceededAt   *time.Time `json:"succeeded_at"`
	FailedAt      *time.Time `json:"failed_at"`
}

func newPaymentView(p *payments.Payment) paymentView {
	v := paymentView{ID: p.ID, InvoiceID: p.InvoiceID, Provider: p.Provider, AmountMinor: p.AmountMinor, Currency: p.Currency, Status: p.Status,
		FailureReason: p.FailureReason, RefundedMinor: p.RefundedMinor, CreatedAt: p.CreatedAt, SucceededAt: p.SucceededAt, FailedAt: p.FailedAt}
	if p.Status == payments.StatusPending {
		v.CheckoutURL = p.CheckoutURL // only while it can still be used
	}
	return v
}

func newPaymentViews(list []*payments.Payment) []paymentView {
	out := make([]paymentView, len(list))
	for i, p := range list {
		out[i] = newPaymentView(p)
	}
	return out
}

// adminPaymentView adds the operational fields.
type adminPaymentView struct {
	paymentView
	UserID           uuid.UUID          `json:"user_id"`
	ProviderRef      *string            `json:"provider_ref"`
	ReviewReason     *string            `json:"review_reason"`
	ReceivedMinor    *int64             `json:"received_minor"`
	ReceivedCurrency *string            `json:"received_currency"`
	RecordedBy       *uuid.UUID         `json:"recorded_by"`
	UpdatedAt        time.Time          `json:"updated_at"`
	Events           []paymentEventView `json:"events,omitempty"`
}

type paymentEventView struct {
	ID              int64      `json:"id"`
	ProviderEventID string     `json:"provider_event_id"`
	Type            string     `json:"type"`
	ReceivedAt      time.Time  `json:"received_at"`
	ProcessedAt     *time.Time `json:"processed_at"`
	Outcome         *string    `json:"outcome"`
}

func newAdminPaymentView(p *payments.Payment, events []payments.Event) adminPaymentView {
	v := adminPaymentView{paymentView: newPaymentView(p), UserID: p.UserID, ProviderRef: p.ProviderRef, ReviewReason: p.ReviewReason,
		ReceivedMinor: p.ReceivedMinor, ReceivedCurrency: p.ReceivedCurrency, RecordedBy: p.RecordedBy, UpdatedAt: p.UpdatedAt}
	if events != nil {
		v.Events = make([]paymentEventView, len(events))
		for i, e := range events {
			v.Events[i] = paymentEventView{ID: e.ID, ProviderEventID: e.ProviderEventID, Type: e.Type, ReceivedAt: e.ReceivedAt,
				ProcessedAt: e.ProcessedAt, Outcome: e.Outcome}
		}
	}
	return v
}

type transactionView struct {
	ID          int64      `json:"id"`
	UserID      uuid.UUID  `json:"user_id"`
	InvoiceID   uuid.UUID  `json:"invoice_id"`
	PaymentID   uuid.UUID  `json:"payment_id"`
	Kind        string     `json:"kind"`
	AmountMinor int64      `json:"amount_minor"`
	Currency    string     `json:"currency"`
	Description string     `json:"description"`
	ActorID     *uuid.UUID `json:"actor_id"`
	CreatedAt   time.Time  `json:"created_at"`
}

func newTransactionViews(list []*billing.Transaction, admin bool) []transactionView {
	out := make([]transactionView, len(list))
	for i, t := range list {
		out[i] = transactionView{ID: t.ID, UserID: t.UserID, InvoiceID: t.InvoiceID, PaymentID: t.PaymentID, Kind: t.Kind,
			AmountMinor: t.AmountMinor, Currency: t.Currency, Description: t.Description, CreatedAt: t.CreatedAt}
		if admin {
			out[i].ActorID = t.ActorID
		}
	}
	return out
}

// --- vouchers ----------------------------------------------------------------------

type voucherBatchView struct {
	ID         uuid.UUID  `json:"id"`
	PlanID     uuid.UUID  `json:"plan_id"`
	ResellerID *uuid.UUID `json:"reseller_id"`
	Count      int        `json:"count"`
	Available  int        `json:"available"`
	Redeemed   int        `json:"redeemed"`
	Revoked    int        `json:"revoked"`
	ExpiresAt  time.Time  `json:"expires_at"`
	Note       *string    `json:"note"`
	CreatedBy  *uuid.UUID `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	// Codes are returned once, when the batch is created.
	Codes []string `json:"codes,omitempty"`
}

func newBatchView(b *vouchers.Batch, codes []string) voucherBatchView {
	return voucherBatchView{ID: b.ID, PlanID: b.PlanID, ResellerID: b.ResellerID, Count: b.Count, Available: b.Available, Redeemed: b.Redeemed,
		Revoked: b.Revoked, ExpiresAt: b.ExpiresAt, Note: b.Note, CreatedBy: b.CreatedBy, CreatedAt: b.CreatedAt, RevokedAt: b.RevokedAt,
		Codes: codes}
}

func newBatchViews(list []*vouchers.Batch) []voucherBatchView {
	out := make([]voucherBatchView, len(list))
	for i, b := range list {
		out[i] = newBatchView(b, nil)
	}
	return out
}

type voucherView struct {
	ID             uuid.UUID  `json:"id"`
	Hint           string     `json:"hint"`
	Status         string     `json:"status"`
	RedeemedAt     *time.Time `json:"redeemed_at"`
	RedeemedBy     *uuid.UUID `json:"redeemed_by"`
	SubscriptionID *uuid.UUID `json:"subscription_id"`
	RevokedAt      *time.Time `json:"revoked_at"`
}

// --- resellers ---------------------------------------------------------------------

type resellerView struct {
	ID            uuid.UUID  `json:"id"`
	UserID        uuid.UUID  `json:"user_id"`
	Name          string     `json:"name"`
	Status        string     `json:"status"`
	Currency      string     `json:"currency"`
	BalanceMinor  int64      `json:"balance_minor"`
	SuspendedAt   *time.Time `json:"suspended_at"`
	SuspendReason *string    `json:"suspend_reason"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func newResellerView(r *reseller.Reseller) resellerView {
	return resellerView{ID: r.ID, UserID: r.UserID, Name: r.Name, Status: r.Status, Currency: r.Currency, BalanceMinor: r.BalanceMinor,
		SuspendedAt: r.SuspendedAt, SuspendReason: r.SuspendReason, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

type resellerPlanView struct {
	PlanID         uuid.UUID `json:"plan_id"`
	PlanCode       string    `json:"plan_code"`
	PlanName       string    `json:"plan_name"`
	DurationDays   int       `json:"duration_days"`
	PlanStatus     string    `json:"plan_status"`
	WholesaleMinor int64     `json:"wholesale_minor"`
	RetailMinor    *int64    `json:"retail_minor"`
	// Custom: the reseller's own price (else the plan's default).
	Custom                bool   `json:"custom"`
	DefaultWholesaleMinor *int64 `json:"default_wholesale_minor"`
	DefaultRetailMinor    *int64 `json:"default_retail_minor"`
}

func newResellerPlanView(p *reseller.Plan) resellerPlanView {
	return resellerPlanView{PlanID: p.PlanID, PlanCode: p.PlanCode, PlanName: p.PlanName, DurationDays: p.DurationDays, PlanStatus: p.PlanStatus,
		WholesaleMinor: p.WholesaleMinor, RetailMinor: p.RetailMinor, Custom: p.Custom,
		DefaultWholesaleMinor: p.DefaultWholesaleMinor, DefaultRetailMinor: p.DefaultRetailMinor}
}

type walletTransactionView struct {
	ID                 int64      `json:"id"`
	Kind               string     `json:"kind"`
	AmountMinor        int64      `json:"amount_minor"`
	BalanceAfter       int64      `json:"balance_after"`
	Currency           string     `json:"currency"`
	PlanID             *uuid.UUID `json:"plan_id"`
	Quantity           *int       `json:"quantity"`
	UnitWholesaleMinor *int64     `json:"unit_wholesale_minor"`
	RetailMinor        *int64     `json:"retail_minor"`
	MarginMinor        *int64     `json:"margin_minor"`
	SubscriptionID     *uuid.UUID `json:"subscription_id"`
	CustomerID         *uuid.UUID `json:"customer_id"`
	VoucherBatchID     *uuid.UUID `json:"voucher_batch_id"`
	Description        string     `json:"description"`
	CreatedAt          time.Time  `json:"created_at"`
}

func newWalletTransactionView(t *reseller.Transaction) walletTransactionView {
	return walletTransactionView{ID: t.ID, Kind: t.Kind, AmountMinor: t.AmountMinor, BalanceAfter: t.BalanceAfter, Currency: t.Currency,
		PlanID: t.PlanID, Quantity: t.Quantity, UnitWholesaleMinor: t.UnitWholesaleMinor, RetailMinor: t.RetailMinor, MarginMinor: t.MarginMinor,
		SubscriptionID: t.SubscriptionID, CustomerID: t.CustomerID, VoucherBatchID: t.VoucherBatchID, Description: t.Description, CreatedAt: t.CreatedAt}
}

func newWalletTransactionViews(list []*reseller.Transaction) []walletTransactionView {
	out := make([]walletTransactionView, len(list))
	for i, t := range list {
		out[i] = newWalletTransactionView(t)
	}
	return out
}

type customerView struct {
	UserID    uuid.UUID `json:"user_id"`
	Email     string    `json:"email"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func newCustomerViews(list []*reseller.Customer) []customerView {
	out := make([]customerView, len(list))
	for i, c := range list {
		out[i] = customerView{UserID: c.UserID, Email: c.Email, Status: string(c.Status), CreatedAt: c.CreatedAt}
	}
	return out
}

// --- usage and notifications ---------------------------------------------------------

type usageTermView struct {
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	Term           int        `json:"term"`
	StartsAt       time.Time  `json:"starts_at"`
	EndsAt         time.Time  `json:"ends_at"`
	Bytes          int64      `json:"bytes"`
	LimitBytes     *int64     `json:"limit_bytes"`
	LimitReached   bool       `json:"limit_reached"`
	ExceededAt     *time.Time `json:"exceeded_at"`
}

type usageDayView struct {
	Day      string    `json:"day"`
	DeviceID uuid.UUID `json:"device_id"`
	RxBytes  int64     `json:"rx_bytes"`
	TxBytes  int64     `json:"tx_bytes"`
}

type usageView struct {
	CurrentTerm *usageTermView `json:"current_term"`
	Daily       []usageDayView `json:"daily"`
}

func newUsageView(s *usage.Summary) usageView {
	v := usageView{Daily: make([]usageDayView, len(s.Daily))}
	if t := s.Term; t != nil {
		v.CurrentTerm = &usageTermView{SubscriptionID: t.SubscriptionID, Term: t.Term, StartsAt: t.StartsAt, EndsAt: t.EndsAt, Bytes: t.Bytes,
			LimitBytes: t.LimitBytes, LimitReached: t.LimitBytes != nil && t.Bytes >= *t.LimitBytes, ExceededAt: t.ExceededAt}
	}
	for i, d := range s.Daily {
		v.Daily[i] = usageDayView{Day: d.Day.Format("2006-01-02"), DeviceID: d.DeviceID, RxBytes: d.RxBytes, TxBytes: d.TxBytes}
	}
	return v
}

type notificationView struct {
	ID        uuid.UUID         `json:"id"`
	Template  string            `json:"template"`
	Channel   string            `json:"channel"`
	Data      map[string]string `json:"data"`
	Status    string            `json:"status"`
	CreatedAt time.Time         `json:"created_at"`
	SentAt    *time.Time        `json:"sent_at"`
	ReadAt    *time.Time        `json:"read_at"`
}

func newNotificationView(n *notifications.Notification) notificationView {
	data := n.Data
	if data == nil {
		data = map[string]string{}
	}
	return notificationView{ID: n.ID, Template: string(n.Template), Channel: n.Channel, Data: data, Status: n.Status, CreatedAt: n.CreatedAt,
		SentAt: n.SentAt, ReadAt: n.ReadAt}
}
