package v1

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/reseller"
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

// transactionFilter reads the query of a wallet ledger.
func transactionFilter(r *http.Request, fc *fieldCheck) reseller.TransactionFilter {
	return reseller.TransactionFilter{APIKeyID: optionalUUID(r, "api_key_id", fc), Before: beforeSeq(r, fc),
		Limit: listLimit(r, reseller.MaxListed, fc)}
}

func (h *handlers) resellerTransactions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := transactionFilter(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.Transactions(r.Context(), p, f)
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
	f, err := customerFilter(r)
	if err != nil {
		return err
	}
	list, next, err := h.Reseller.Customers(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeCustomers(w, r, f, list, next)
}

// customerFilter reads the query of a listing of a reseller's customers.
func customerFilter(r *http.Request) (reseller.CustomerFilter, error) {
	q := r.URL.Query()
	var fc fieldCheck
	f := reseller.CustomerFilter{
		Query: q.Get("q"),
		Term:  oneOf(r, "term", &fc, reseller.TermAny, reseller.TermEnding, reseller.TermNone),
		Limit: listLimit(r, reseller.MaxListed, &fc),
	}
	fc.optional("q", f.Query, reseller.MaxQueryLength*4)
	if err := fc.err(); err != nil {
		return f, err
	}
	if c := q.Get("cursor"); c != "" {
		var cur reseller.CustomerCursor
		if herr := httpx.DecodeCursor(c, &cur); herr != nil {
			return f, herr
		}
		f.After = &cur
	}
	return f, nil
}

func writeCustomers(w http.ResponseWriter, r *http.Request, f reseller.CustomerFilter, list []*reseller.ListedCustomer, next *reseller.CustomerCursor) error {
	out := make([]listedCustomerView, len(list))
	for i, c := range list {
		out[i] = newListedCustomerView(c)
	}
	meta := &httpx.Meta{Pagination: &httpx.Pagination{Limit: f.Limit}}
	if next != nil {
		var err error
		if meta.Pagination.NextCursor, err = httpx.EncodeCursor(next); err != nil {
			return err
		}
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

func (h *handlers) resellerBusiness(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	b, err := h.Reseller.Business(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerBusinessView(b))
}

func (h *handlers) resellerInviteCustomer(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	// The password is only passed to the service; it is never logged or
	// returned (ADR-0045).
	var req struct {
		Email    string  `json:"email"`
		Name     *string `json:"name"`
		Password *string `json:"password"`
		PlanID   *string `json:"plan_id"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, 254)
	c := reseller.NewCustomer{Email: req.Email}
	c.Name = checkNewName(&fc, req.Name)
	c.Password = checkNewPassword(&fc, req.Password)
	if req.PlanID != nil {
		id := parseUUIDField(&fc, "plan_id", *req.PlanID)
		c.PlanID = &id
		if req.Password == nil {
			fc = append(fc, httpxField("plan_id", "needs a password: an invited customer starts without a plan"))
		}
	}
	if err := fc.err(); err != nil {
		return err
	}
	out, err := h.Reseller.CreateCustomer(r.Context(), p, c)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/reseller/customers/"+out.UserID.String())
	return writeData(w, r, http.StatusCreated, newCustomerView(out))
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
	out := map[string]any{"customer": newCustomerView(c), "subscription": nil}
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
	requireIdempotencyKey(&fc, r, p.APIKey != nil)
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

func (h *handlers) adminListResellers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	var fc fieldCheck
	f := reseller.ListFilter{
		Query:    q.Get("q"),
		Status:   oneOf(r, "status", &fc, reseller.StatusActive, reseller.StatusSuspended),
		Currency: q.Get("currency"),
		Sort:     oneOf(r, "sort", &fc, reseller.SortName, reseller.SortBalance, reseller.SortNewest),
		Limit:    listLimit(r, reseller.MaxListed, &fc),
	}
	fc.optional("q", f.Query, reseller.MaxQueryLength*4)
	switch q.Get("balance") {
	case "":
	case "zero":
		f.ZeroBalance = true
	default:
		fc = append(fc, httpxField("balance", "must be zero"))
	}
	if err := fc.err(); err != nil {
		return err
	}
	if c := q.Get("cursor"); c != "" {
		var cur reseller.ListCursor
		if herr := httpx.DecodeCursor(c, &cur); herr != nil {
			return herr
		}
		f.After = &cur
	}
	list, next, err := h.Reseller.AdminList(r.Context(), p, f)
	if err != nil {
		return err
	}
	out := make([]resellerView, len(list))
	for i, x := range list {
		out[i] = newResellerView(x)
	}
	meta := &httpx.Meta{Pagination: &httpx.Pagination{Limit: f.Limit}}
	if next != nil {
		if meta.Pagination.NextCursor, err = httpx.EncodeCursor(next); err != nil {
			return err
		}
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

func (h *handlers) adminResellerSummary(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	sum, err := h.Reseller.AdminSummary(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, resellerSummaryView{Total: sum.Total, Active: sum.Active, Suspended: sum.Suspended,
		ZeroBalance: sum.ZeroBalance})
}

func (h *handlers) adminResellerDefaultPlans(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	currency := r.URL.Query().Get("currency")
	if currency == "" {
		return validation("currency", "is required")
	}
	list, err := h.Reseller.DefaultPlans(r.Context(), p, currency)
	if err != nil {
		return err
	}
	out := make([]resellerPlanView, len(list))
	for i, pl := range list {
		out[i] = newResellerPlanView(pl)
	}
	return writeData(w, r, http.StatusOK, out)
}

// adminCreateResellerRequest is the body of POST /admin/resellers
// (ADR-0046). The password is only passed to the service; it is never
// logged or returned.
type adminCreateResellerRequest struct {
	UserID  *string `json:"user_id"`
	Account *struct {
		Email    string  `json:"email"`
		Password *string `json:"password"`
		Name     *string `json:"name"`
	} `json:"account"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	Deposit  *struct {
		AmountMinor *int64 `json:"amount_minor"`
		Reason      string `json:"reason"`
	} `json:"deposit"`
}

func (h *handlers) adminCreateReseller(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req adminCreateResellerRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	// A new account also needs users:create (the service checks again),
	// before anything about it is validated.
	if req.Account != nil && !p.Has(admin.PermUsersCreate) {
		return httpx.ErrForbidden()
	}
	var fc fieldCheck
	n := reseller.NewReseller{Name: req.Name, Currency: req.Currency}
	if (req.UserID == nil) == (req.Account == nil) {
		fc = append(fc, httpxField("user_id", "give exactly one of user_id and account"))
	}
	if req.UserID != nil {
		n.UserID = parseUUIDField(&fc, "user_id", *req.UserID)
	}
	if a := req.Account; a != nil {
		fc.required("account.email", a.Email, maxEmailLength)
		acc := &reseller.NewAccount{Email: a.Email}
		switch {
		case a.Password == nil || *a.Password == "":
			fc = append(fc, httpxField("account.password", fmt.Sprintf("must be at least %d characters", auth.MinPasswordLength)))
		default:
			fc.optional("account.password", *a.Password, maxPasswordBytes)
			acc.Password = *a.Password
		}
		if a.Name != nil {
			if strings.TrimSpace(*a.Name) == "" {
				fc = append(fc, httpxField("account.name", "must not be empty"))
			} else {
				fc.optional("account.name", *a.Name, 400)
				acc.Name = *a.Name
			}
		}
		n.Account = acc
	}
	fc.required("name", req.Name, 400)
	if d := req.Deposit; d != nil {
		if d.AmountMinor == nil {
			fc = append(fc, httpxField("deposit.amount_minor", "is required"))
		}
		fc.required("deposit.reason", d.Reason, 2000)
		n.Deposit = &reseller.Deposit{Reason: d.Reason}
		if d.AmountMinor != nil {
			n.Deposit.AmountMinor = *d.AmountMinor
		}
	}
	if err := fc.err(); err != nil {
		return err
	}
	x, err := h.Reseller.CreateReseller(r.Context(), p, n)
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
	f := transactionFilter(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.AdminTransactions(r.Context(), p, id, f)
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
	f, err := customerFilter(r)
	if err != nil {
		return err
	}
	list, next, err := h.Reseller.AdminCustomers(r.Context(), p, id, f)
	if err != nil {
		return err
	}
	return writeCustomers(w, r, f, list, next)
}

func (h *handlers) adminResellerBusiness(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	b, err := h.Reseller.AdminBusiness(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerBusinessView(b))
}
