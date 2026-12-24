package v1

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

// --- wallet (customer, ADR-0054) -------------------------------------------------------

func (h *handlers) getWallet(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := h.Wallet.Get(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletView(out))
}

func (h *handlers) listWalletTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeSeq(r, &fc), listLimit(r, wallet.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Wallet.Transactions(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, viewsOf(list, newCustomerWalletTransactionView))
}

func topupStatus(r *http.Request, fc *fieldCheck) string {
	return oneOf(r, "status", fc, wallet.StatusPending, wallet.StatusApproved, wallet.StatusRejected, wallet.StatusCancelled)
}

func (h *handlers) listWalletTopups(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	status, before, limit := topupStatus(r, &fc), beforeID(r, &fc), listLimit(r, wallet.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Wallet.Topups(r.Context(), p, status, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, viewsOf(list, newWalletTopupView))
}

// topupInput is the body of a top-up; the wallet service checks its values.
type topupInput struct {
	Method      string `json:"method"`
	AmountMinor *int64 `json:"amount_minor"`
	Reference   string `json:"reference"`
}

func decodeTopup(r *http.Request) (topupInput, error) {
	var in topupInput
	if err := decode(r, &in); err != nil {
		return in, err
	}
	var fc fieldCheck
	fc.required("method", in.Method, 32)
	if in.AmountMinor == nil {
		fc = append(fc, httpx.FieldError{Field: "amount_minor", Reason: "is required"})
	}
	fc.required("reference", in.Reference, 200)
	return in, fc.err()
}

func (h *handlers) submitWalletTopup(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	in, err := decodeTopup(r)
	if err != nil {
		return err
	}
	t, err := h.Wallet.Submit(r.Context(), p, in.Method, *in.AmountMinor, in.Reference)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newWalletTopupView(t))
}

func (h *handlers) cancelWalletTopup(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "topupID", "top-up ID")
	if err != nil {
		return err
	}
	t, err := h.Wallet.Cancel(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletTopupView(t))
}

func (h *handlers) buyWithWallet(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		PlanID         string          `json:"plan_id"`
		AmountMinor    *int64          `json:"amount_minor"`
		ExpectedEndsAt json.RawMessage `json:"expected_ends_at"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	planID := parseUUIDField(&fc, "plan_id", req.PlanID)
	if req.AmountMinor == nil || *req.AmountMinor < 1 {
		fc = append(fc, httpx.FieldError{Field: "amount_minor", Reason: "is required: the price in paisa, at least 1"})
	}
	// null is refused, not taken as left out: the client meant to be
	// protected from buying twice.
	var endsAt *time.Time
	if req.ExpectedEndsAt != nil && (json.Unmarshal(req.ExpectedEndsAt, &endsAt) != nil || endsAt == nil) {
		fc = append(fc, httpx.FieldError{Field: "expected_ends_at", Reason: "must be the ends_at of the subscription, or left out"})
	}
	if err := fc.err(); err != nil {
		return err
	}
	out, err := h.Payments.PayWithWallet(r.Context(), p, planID, *req.AmountMinor, endsAt)
	if errors.Is(err, payments.ErrPlanUnavailable) {
		return conflict("the plan is not on sale")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newWalletPurchaseView(out))
}

// --- automatic renewal (ADR-0055) ------------------------------------------------------

func (h *handlers) getAutoRenew(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	a, err := h.Payments.AutoRenew(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAutoRenewView(a))
}

func (h *handlers) setAutoRenew(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	// json.RawMessage tells a member that was sent from one that was not.
	var req struct {
		Enabled      *bool           `json:"enabled"`
		PlanID       json.RawMessage `json:"plan_id"`
		AmountMinor  json.RawMessage `json:"amount_minor"`
		DurationDays json.RawMessage `json:"duration_days"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Enabled == nil {
		return validation("enabled", "is required")
	}
	var fc fieldCheck
	var planID uuid.UUID
	var amount int64
	var days int
	if *req.Enabled {
		var id string
		if json.Unmarshal(req.PlanID, &id) != nil {
			id = "" // refused below
		}
		planID = parseUUIDField(&fc, "plan_id", id)
		if json.Unmarshal(req.AmountMinor, &amount) != nil || amount < 1 {
			fc = append(fc, httpx.FieldError{Field: "amount_minor", Reason: "is required: the price in paisa, at least 1"})
		}
		if json.Unmarshal(req.DurationDays, &days) != nil || days < 1 {
			fc = append(fc, httpx.FieldError{Field: "duration_days", Reason: "is required: the length of the term in days, at least 1"})
		}
	} else {
		const reason = "is only for turning it on"
		if req.PlanID != nil {
			fc = append(fc, httpx.FieldError{Field: "plan_id", Reason: reason})
		}
		if req.AmountMinor != nil {
			fc = append(fc, httpx.FieldError{Field: "amount_minor", Reason: reason})
		}
		if req.DurationDays != nil {
			fc = append(fc, httpx.FieldError{Field: "duration_days", Reason: reason})
		}
	}
	if err := fc.err(); err != nil {
		return err
	}
	a, err := h.Payments.SetAutoRenew(r.Context(), p, *req.Enabled, planID, amount, days)
	if errors.Is(err, payments.ErrPriceChanged) {
		return httpx.NewError(http.StatusConflict, httpx.CodePriceChanged, "the price or the term of the plan has changed; read them again")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAutoRenewView(a))
}

// --- changing the plan (ADR-0056) ------------------------------------------------------

func (h *handlers) listPlanChanges(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Payments.PlanChanges(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, viewsOf(list, newPlanChangeView))
}

func (h *handlers) changePlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		PlanID         string     `json:"plan_id"`
		Starts         string     `json:"starts"`
		AmountMinor    *int64     `json:"amount_minor"`
		PriceMinor     *int64     `json:"price_minor"`
		DurationDays   *int       `json:"duration_days"`
		ExpectedEndsAt *time.Time `json:"expected_ends_at"`
		Renews         *bool      `json:"renews"`
		ExtraBytes     optInt64   `json:"extra_bytes"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	add := func(bad bool, field, reason string) {
		if bad {
			fc = append(fc, httpx.FieldError{Field: field, Reason: reason})
		}
	}
	planID := parseUUIDField(&fc, "plan_id", req.PlanID)
	add(req.Starts != payments.ChangeStartsNow && req.Starts != payments.ChangeStartsNextTerm, "starts", "must be now or next_term")
	add(req.AmountMinor == nil || *req.AmountMinor < 0, "amount_minor", "is required: what is paid now in paisa, at least 0")
	add(req.PriceMinor == nil || *req.PriceMinor < 1, "price_minor", "is required: the price of one term in paisa, at least 1")
	add(req.DurationDays == nil || *req.DurationDays < 1, "duration_days", "is required: the length of the term in days, at least 1")
	add(req.ExpectedEndsAt == nil, "expected_ends_at", "is required: the ends_at of the subscription")
	add(req.Renews == nil, "renews", "is required: whether renews_at was set")
	add(!req.ExtraBytes.Set, "extra_bytes", "is required: the extra_bytes of the change, or null")
	if err := fc.err(); err != nil {
		return err
	}
	out, err := h.Payments.ChangePlan(r.Context(), p, payments.PlanChangeRequest{PlanID: planID, Starts: req.Starts, AmountMinor: *req.AmountMinor,
		PriceMinor: *req.PriceMinor, DurationDays: *req.DurationDays, EndsAt: *req.ExpectedEndsAt, Renews: *req.Renews,
		ExtraBytes: req.ExtraBytes.ptr()})
	if errors.Is(err, payments.ErrPriceChanged) {
		return httpx.NewError(http.StatusConflict, httpx.CodePriceChanged, "the change now costs something else or starts at another time; read it again")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newPlanChangedView(out))
}

func (h *handlers) cancelPlanChange(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	a, err := h.Payments.CancelPlanChange(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAutoRenewView(a))
}

func (h *handlers) adminGetUserAutoRenew(w http.ResponseWriter, r *http.Request) error {
	p, id, err := walletUser(r)
	if err != nil {
		return err
	}
	a, err := h.Payments.UserAutoRenew(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAutoRenewView(a))
}

// --- wallets (admin) -------------------------------------------------------------------

func (h *handlers) adminWalletSummary(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := h.Wallet.Summary(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, walletSummaryView{PendingTopups: s.PendingTopups, PendingMinor: s.PendingMinor,
		BalanceMinor: s.BalanceMinor, ToppedUpTodayMinor: s.ToppedUpToday, ToppedUpMonthMinor: s.ToppedUpThisMonth, Currency: wallet.Currency})
}

func (h *handlers) adminGetWalletSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := h.Wallet.Settings(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletSettingsView(s))
}

func (h *handlers) adminSetWalletSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	// The settings are replaced as they were read, so a missing member is an
	// error, not null: json.RawMessage tells the two apart. The password and
	// the code are only passed to the service; they are never logged.
	var req struct {
		Bkash     json.RawMessage `json:"bkash_number"`
		Nagad     json.RawMessage `json:"nagad_number"`
		UpdatedAt json.RawMessage `json:"updated_at"`
		Password  string          `json:"password"`
		Code      string          `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	var n wallet.NewSettings
	member := func(field string, raw json.RawMessage, dst any, what string) {
		if raw == nil || json.Unmarshal(raw, dst) != nil {
			fc = append(fc, httpx.FieldError{Field: field, Reason: "is required: " + what})
		}
	}
	member("bkash_number", req.Bkash, &n.BkashNumber, "a mobile number of 11 digits, or null for none")
	member("nagad_number", req.Nagad, &n.NagadNumber, "a mobile number of 11 digits, or null for none")
	member("updated_at", req.UpdatedAt, &n.UpdatedAt, "the one of the settings that were read, or null")
	fc.required("password", req.Password, maxPasswordBytes)
	fc.optional("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	s, err := h.Wallet.SetSettings(r.Context(), p, n, auth.Reauth{Password: req.Password, Code: req.Code})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletSettingsView(s))
}

func (h *handlers) adminListWalletTopups(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := wallet.Filter{UserID: optionalUUID(r, "user_id", &fc), Status: topupStatus(r, &fc), BeforeID: beforeID(r, &fc),
		Limit: listLimit(r, wallet.MaxListed, &fc)}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Wallet.AdminTopups(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, viewsOf(list, newAdminWalletTopupView))
}

func (h *handlers) adminApproveWalletTopup(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "topupID", "top-up ID")
	if err != nil {
		return err
	}
	t, err := h.Wallet.Approve(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminWalletTopupView(t))
}

func (h *handlers) adminRejectWalletTopup(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "topupID", "top-up ID")
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	t, err := h.Wallet.Reject(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminWalletTopupView(t))
}

func walletUser(r *http.Request) (*authctx.Principal, uuid.UUID, error) {
	p, err := principal(r)
	if err != nil {
		return nil, uuid.Nil, err
	}
	id, err := uuidParam(r, "userID", "user ID")
	return p, id, err
}

func (h *handlers) adminGetUserWallet(w http.ResponseWriter, r *http.Request) error {
	p, id, err := walletUser(r)
	if err != nil {
		return err
	}
	balance, err := h.Wallet.UserWallet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, walletBalanceView{BalanceMinor: balance, Currency: wallet.Currency})
}

func (h *handlers) adminUserWalletTransactions(w http.ResponseWriter, r *http.Request) error {
	p, id, err := walletUser(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeSeq(r, &fc), listLimit(r, wallet.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Wallet.UserTransactions(r.Context(), p, id, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, viewsOf(list, newAdminCustomerWalletTransactionView))
}

func (h *handlers) adminTopUpUserWallet(w http.ResponseWriter, r *http.Request) error {
	p, id, err := walletUser(r)
	if err != nil {
		return err
	}
	in, err := decodeTopup(r)
	if err != nil {
		return err
	}
	t, err := h.Wallet.TopUp(r.Context(), p, id, in.Method, *in.AmountMinor, in.Reference)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newAdminWalletTopupView(t))
}

func (h *handlers) adminAdjustUserWallet(w http.ResponseWriter, r *http.Request) error {
	p, id, err := walletUser(r)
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
	t, err := h.Wallet.Adjust(r.Context(), p, id, *req.AmountMinor, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newAdminCustomerWalletTransactionView(t))
}
