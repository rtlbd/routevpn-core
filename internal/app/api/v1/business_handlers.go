package v1

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/money"
	"github.com/rtlbd/routevpn-core/internal/usage"
)

// beforeID parses the "before" keyset cursor of UUID-keyed listings.
func beforeID(r *http.Request, fc *fieldCheck) uuid.UUID { return optionalUUID(r, "before", fc) }

// beforeSeq parses the "before" cursor of ledger listings (row IDs).
func beforeSeq(r *http.Request, fc *fieldCheck) int64 {
	raw := r.URL.Query().Get("before")
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 {
		*fc = append(*fc, httpx.FieldError{Field: "before", Reason: "must be a positive integer"})
	}
	return n
}

func oneOf(r *http.Request, name string, fc *fieldCheck, allowed ...string) string {
	v := r.URL.Query().Get(name)
	if v == "" {
		return ""
	}
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	*fc = append(*fc, httpx.FieldError{Field: name, Reason: "is not a valid value"})
	return ""
}

func parseUUIDField(fc *fieldCheck, field, raw string) uuid.UUID {
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		*fc = append(*fc, httpx.FieldError{Field: field, Reason: "must be a UUID"})
		return uuid.Nil
	}
	return id
}

// --- payments (customer) -------------------------------------------------------------

func (h *handlers) checkout(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		PlanID   string `json:"plan_id"`
		Currency string `json:"currency"`
		Provider string `json:"provider"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	planID := parseUUIDField(&fc, "plan_id", req.PlanID)
	if !money.ValidCurrency(req.Currency) {
		fc = append(fc, httpx.FieldError{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"})
	}
	if len(req.Provider) > 32 {
		fc = append(fc, httpx.FieldError{Field: "provider", Reason: "is not a configured provider"})
	}
	if err := fc.err(); err != nil {
		return err
	}
	pay, err := h.Payments.Checkout(r.Context(), p, planID, req.Currency, req.Provider)
	if errors.Is(err, payments.ErrUnknownProvider) {
		return validation("provider", "is not a configured provider")
	}
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/payments/"+pay.ID.String())
	return writeData(w, r, http.StatusCreated, newPaymentView(pay))
}

func (h *handlers) listPayments(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeID(r, &fc), listLimit(r, payments.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.ListOwn(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPaymentViews(list))
}

func (h *handlers) getPayment(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "paymentID", "payment ID")
	if err != nil {
		return err
	}
	pay, err := h.Payments.GetOwn(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPaymentView(pay))
}

func (h *handlers) listInvoices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeID(r, &fc), listLimit(r, billing.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.InvoicesOwn(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newInvoiceViews(list))
}

func (h *handlers) getInvoice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "invoiceID", "invoice ID")
	if err != nil {
		return err
	}
	inv, err := h.Payments.InvoiceOwn(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newInvoiceView(inv))
}

func (h *handlers) listTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeSeq(r, &fc), listLimit(r, billing.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.TransactionsOwn(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newTransactionViews(list, false))
}

// paymentWebhook receives a provider's webhook. It is unauthenticated: the
// provider adapter verifies the request's signature. The body is never
// logged.
func (h *handlers) paymentWebhook(w http.ResponseWriter, r *http.Request) error {
	name := chiURLParam(r, "provider")
	body, err := io.ReadAll(io.LimitReader(r.Body, payments.MaxWebhookBytes+1))
	if err != nil {
		return httpx.ErrInvalidRequest("the request body could not be read")
	}
	if len(body) > payments.MaxWebhookBytes {
		return httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, "the webhook body is too large")
	}
	n, err := h.Payments.Webhook(r.Context(), name, r.Header, body)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, map[string]int{"accepted": n})
}

// --- usage, notifications (customer) -------------------------------------------

// usageRange parses from/to (YYYY-MM-DD, UTC): the last 30 days by
// default, at most usage.MaxDays days.
func usageRange(r *http.Request, now time.Time) (time.Time, time.Time, error) {
	var fc fieldCheck
	day := func(name string, def time.Time) time.Time {
		raw := r.URL.Query().Get(name)
		if raw == "" {
			return def
		}
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			fc = append(fc, httpx.FieldError{Field: name, Reason: "must be a date (YYYY-MM-DD)"})
		}
		return t
	}
	today := now.UTC().Truncate(24 * time.Hour)
	to := day("to", today)
	from := day("from", to.AddDate(0, 0, -29))
	if len(fc) == 0 && (to.Before(from) || to.Sub(from) >= usage.MaxDays*24*time.Hour) {
		fc = append(fc, httpx.FieldError{Field: "from", Reason: "must be on or before to, at most 366 days earlier"})
	}
	return from, to, fc.err()
}

func (h *handlers) ownUsage(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	from, to, err := usageRange(r, h.Now())
	if err != nil {
		return err
	}
	s, err := h.Usage.Own(r.Context(), p, from, to)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newUsageView(s))
}

func (h *handlers) listNotifications(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeID(r, &fc), listLimit(r, notifications.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := notifications.List(r.Context(), h.Pool, p.UserID, before, limit)
	if err != nil {
		return err
	}
	out := make([]notificationView, len(list))
	for i, n := range list {
		out[i] = newNotificationView(n)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) markNotification(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "notificationID", "notification ID")
	if err != nil {
		return err
	}
	var req struct {
		Read *bool `json:"read"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Read == nil || !*req.Read {
		return validation("read", "must be true")
	}
	n, err := notifications.MarkRead(r.Context(), h.Pool, p.UserID, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newNotificationView(n))
}

// --- payments (admin) ------------------------------------------------------------------

func (h *handlers) adminListPayments(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := payments.Filter{UserID: optionalUUID(r, "user_id", &fc), BeforeID: beforeID(r, &fc), Limit: listLimit(r, payments.MaxListed, &fc),
		Status: oneOf(r, "status", &fc, payments.StatusPending, payments.StatusSucceeded, payments.StatusFailed, payments.StatusReview, payments.StatusRefunded, payments.StatusReturned)}
	if v := r.URL.Query().Get("provider"); v != "" {
		if len(v) > 32 {
			fc = append(fc, httpx.FieldError{Field: "provider", Reason: "is not a valid value"})
		}
		f.Provider = v
	}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.AdminList(r.Context(), p, f)
	if err != nil {
		return err
	}
	out := make([]adminPaymentView, len(list))
	for i, pay := range list {
		out[i] = newAdminPaymentView(pay, nil)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminGetPayment(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "paymentID", "payment ID")
	if err != nil {
		return err
	}
	pay, events, err := h.Payments.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminPaymentView(pay, events))
}

func (h *handlers) adminRecordPayment(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		UserID    string `json:"user_id"`
		PlanID    string `json:"plan_id"`
		Currency  string `json:"currency"`
		Reference string `json:"reference"`
		Note      string `json:"note"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	userID := parseUUIDField(&fc, "user_id", req.UserID)
	planID := parseUUIDField(&fc, "plan_id", req.PlanID)
	if !money.ValidCurrency(req.Currency) {
		fc = append(fc, httpx.FieldError{Field: "currency", Reason: "must be an ISO 4217 code such as BDT"})
	}
	fc.required("reference", req.Reference, 200)
	fc.optional("note", req.Note, 500)
	if err := fc.err(); err != nil {
		return err
	}
	pay, err := h.Payments.RecordManual(r.Context(), p, userID, planID, req.Currency, req.Reference, req.Note)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/payments/"+pay.ID.String())
	return writeData(w, r, http.StatusCreated, newAdminPaymentView(pay, nil))
}

func (h *handlers) adminApprovePayment(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "paymentID", "payment ID")
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	pay, err := h.Payments.Approve(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminPaymentView(pay, nil))
}

func (h *handlers) adminRefundPayment(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "paymentID", "payment ID")
	if err != nil {
		return err
	}
	var req struct {
		AmountMinor *int64 `json:"amount_minor"`
		Reason      string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.AmountMinor == nil {
		return validation("amount_minor", "is required")
	}
	pay, err := h.Payments.Refund(r.Context(), p, id, *req.AmountMinor, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminPaymentView(pay, nil))
}

func (h *handlers) adminListInvoices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := billing.Filter{UserID: optionalUUID(r, "user_id", &fc), BeforeID: beforeID(r, &fc), Limit: listLimit(r, billing.MaxListed, &fc),
		Status: oneOf(r, "status", &fc, billing.InvoiceOpen, billing.InvoicePaid, billing.InvoiceVoid, billing.InvoiceRefunded)}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.AdminInvoices(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newInvoiceViews(list))
}

func (h *handlers) adminGetInvoice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "invoiceID", "invoice ID")
	if err != nil {
		return err
	}
	inv, err := h.Payments.AdminInvoice(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newInvoiceView(inv))
}

func (h *handlers) adminListTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := billing.Filter{UserID: optionalUUID(r, "user_id", &fc), Before: beforeSeq(r, &fc), Limit: listLimit(r, billing.MaxListed, &fc)}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.AdminTransactions(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newTransactionViews(list, true))
}

func (h *handlers) adminUserUsage(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	from, to, err := usageRange(r, h.Now())
	if err != nil {
		return err
	}
	s, err := h.Usage.AdminForUser(r.Context(), p, id, from, to)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newUsageView(s))
}
