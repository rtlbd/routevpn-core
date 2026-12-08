package v1

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// Per-customer prices (migration 00027; docs/modules/pricing.md).

type customerPriceView struct {
	PlanID       uuid.UUID  `json:"plan_id"`
	PlanCode     string     `json:"plan_code"`
	PlanName     string     `json:"plan_name"`
	Currency     string     `json:"currency"`
	AmountMinor  int64      `json:"amount_minor"`
	DefaultMinor *int64     `json:"default_minor"`
	UpdatedAt    time.Time  `json:"updated_at"`
	UpdatedBy    *uuid.UUID `json:"updated_by"`
}

func newCustomerPriceViews(ps []billing.CustomerPrice) []customerPriceView {
	out := make([]customerPriceView, len(ps))
	for i, p := range ps {
		out[i] = customerPriceView{PlanID: p.PlanID, PlanCode: p.PlanCode, PlanName: p.PlanName, Currency: p.Currency,
			AmountMinor: p.AmountMinor, DefaultMinor: p.DefaultMinor, UpdatedAt: p.UpdatedAt.UTC(), UpdatedBy: p.UpdatedBy}
	}
	return out
}

func (h *handlers) adminCustomerPrices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	uid, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	list, err := h.Payments.CustomerPrices(r.Context(), p, uid)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCustomerPriceViews(list))
}

func (h *handlers) adminSetCustomerPrice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	uid, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	planID, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	var req struct {
		Currency    string `json:"currency"`
		AmountMinor *int64 `json:"amount_minor"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("currency", req.Currency, 3)
	if req.AmountMinor == nil {
		fc = append(fc, httpx.FieldError{Field: "amount_minor", Reason: "is required"})
	}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Payments.SetCustomerPrice(r.Context(), p, uid, planID, req.Currency, *req.AmountMinor)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCustomerPriceViews(list))
}

func (h *handlers) adminDeleteCustomerPrice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	uid, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	planID, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	currency := r.URL.Query().Get("currency")
	if currency == "" {
		return httpx.ErrValidation(httpx.FieldError{Field: "currency", Reason: "is required (query parameter)"})
	}
	if err := h.Payments.DeleteCustomerPrice(r.Context(), p, uid, planID, currency); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handlers) myPrices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Payments.MyPrices(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCustomerPriceViews(list))
}
