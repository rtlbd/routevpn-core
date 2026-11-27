package v1

import (
	"net/http"

	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/vouchers"
)

// --- the reseller's own endpoints (/api/v1/reseller) --------------------------------

func (h *handlers) resellerMe(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	me, err := h.Reseller.Me(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerView(me))
}

func (h *handlers) resellerTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeSeq(r, &fc), listLimit(r, reseller.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.Transactions(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletTransactionViews(list))
}

func (h *handlers) resellerPlans(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Reseller.Plans(r.Context(), p)
	if err != nil {
		return err
	}
	out := make([]resellerPlanView, len(list))
	for i, pl := range list {
		out[i] = newResellerPlanView(pl)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) resellerCustomers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	limit := listLimit(r, reseller.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.Customers(r.Context(), p, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCustomerViews(list))
}

func (h *handlers) resellerInviteCustomer(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, 254)
	if err := fc.err(); err != nil {
		return err
	}
	c, err := h.Reseller.InviteCustomer(r.Context(), p, req.Email)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/reseller/customers/"+c.UserID.String())
	return writeData(w, r, http.StatusCreated, newCustomerViews([]*reseller.Customer{c})[0])
}

func (h *handlers) resellerGetCustomer(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	c, sub, err := h.Reseller.Customer(r.Context(), p, id)
	if err != nil {
		return err
	}
	out := map[string]any{"customer": newCustomerViews([]*reseller.Customer{c})[0], "subscription": nil}
	if sub != nil {
		out["subscription"] = newSubscriptionView(sub)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) resellerSellTerm(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	var req struct {
		PlanID string `json:"plan_id"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	planID := parseUUIDField(&fc, "plan_id", req.PlanID)
	if err := fc.err(); err != nil {
		return err
	}
	sale, err := h.Reseller.SellTerm(r.Context(), p, id, planID)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if sale.Created {
		status = http.StatusCreated
	}
	return writeData(w, r, status, map[string]any{"subscription": newSubscriptionView(sale.Subscription), "created": sale.Created,
		"transaction": newWalletTransactionView(sale.Transaction)})
}

func (h *handlers) resellerBuyVouchers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req batchRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	planID, at, err := req.parse()
	if err != nil {
		return err
	}
	buy, err := h.Reseller.BuyVouchers(r.Context(), p, planID, req.Count, at, req.Note)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, map[string]any{"batch": newBatchView(buy.Batch, buy.Codes),
		"transaction": newWalletTransactionView(buy.Transaction)})
}

func (h *handlers) resellerBatches(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeID(r, &fc), listLimit(r, vouchers.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.Batches(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBatchViews(list))
}

// --- resellers (admin) ---------------------------------------------------------------

func (h *handlers) adminListResellers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	limit := listLimit(r, reseller.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.AdminList(r.Context(), p, limit)
	if err != nil {
		return err
	}
	out := make([]resellerView, len(list))
	for i, x := range list {
		out[i] = newResellerView(x)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminCreateReseller(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		UserID   string `json:"user_id"`
		Name     string `json:"name"`
		Currency string `json:"currency"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	userID := parseUUIDField(&fc, "user_id", req.UserID)
	fc.required("name", req.Name, 400)
	if err := fc.err(); err != nil {
		return err
	}
	x, err := h.Reseller.Create(r.Context(), p, userID, req.Name, req.Currency)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/resellers/"+x.ID.String())
	return writeData(w, r, http.StatusCreated, newResellerView(x))
}

func (h *handlers) adminGetReseller(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	x, err := h.Reseller.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerView(x))
}

func (h *handlers) adminUpdateReseller(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	var req struct {
		Name *string `json:"name"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Name == nil {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	x, err := h.Reseller.Rename(r.Context(), p, id, *req.Name)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerView(x))
}

func (h *handlers) adminResellerStatus(suspend bool) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := principal(r)
		if err != nil {
			return err
		}
		id, err := uuidParam(r, "resellerID", "reseller ID")
		if err != nil {
			return err
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if suspend {
			if err := decode(r, &req); err != nil {
				return err
			}
		}
		x, err := h.Reseller.SetStatus(r.Context(), p, id, suspend, req.Reason)
		if err != nil {
			return err
		}
		return writeData(w, r, http.StatusOK, newResellerView(x))
	}
}

func (h *handlers) adminResellerWallet(adjust bool) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := principal(r)
		if err != nil {
			return err
		}
		id, err := uuidParam(r, "resellerID", "reseller ID")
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
		var t *reseller.Transaction
		if adjust {
			t, err = h.Reseller.Adjust(r.Context(), p, id, *req.AmountMinor, req.Reason)
		} else {
			t, err = h.Reseller.Credit(r.Context(), p, id, *req.AmountMinor, req.Reason)
		}
		if err != nil {
			return err
		}
		return writeData(w, r, http.StatusCreated, newWalletTransactionView(t))
	}
}

func (h *handlers) adminResellerTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeSeq(r, &fc), listLimit(r, reseller.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.AdminTransactions(r.Context(), p, id, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newWalletTransactionViews(list))
}

func (h *handlers) adminResellerPlans(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	list, err := h.Reseller.AdminPlans(r.Context(), p, id)
	if err != nil {
		return err
	}
	out := make([]resellerPlanView, len(list))
	for i, pl := range list {
		out[i] = newResellerPlanView(pl)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminSetResellerPlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	planID, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	var req struct {
		WholesaleMinor *int64 `json:"wholesale_minor"`
		RetailMinor    *int64 `json:"retail_minor"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.WholesaleMinor == nil {
		return validation("wholesale_minor", "is required")
	}
	pl, err := h.Reseller.SetPlan(r.Context(), p, id, planID, *req.WholesaleMinor, req.RetailMinor)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerPlanView(pl))
}

func (h *handlers) adminRemoveResellerPlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	planID, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	if err := h.Reseller.RemovePlan(r.Context(), p, id, planID); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) adminResellerCustomers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	var fc fieldCheck
	limit := listLimit(r, reseller.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.AdminCustomers(r.Context(), p, id, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCustomerViews(list))
}
