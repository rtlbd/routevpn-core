package v1

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

// optInt64 is a JSON field that distinguishes "absent", null and a number.
type optInt64 struct {
	Set   bool
	Null  bool
	Value int64
}

func (o *optInt64) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

// ptr is the value, or nil when it is null or missing.
func (o optInt64) ptr() *int64 {
	if !o.Set || o.Null {
		return nil
	}
	return &o.Value
}

// --- plans -------------------------------------------------------------------

func (h *handlers) catalogue(w http.ResponseWriter, r *http.Request) error {
	list, err := h.Plans.Catalogue(r.Context())
	if err != nil {
		return err
	}
	out := make([]catalogueView, len(list))
	for i, p := range list {
		out[i] = newCatalogueView(p)
	}
	return writeData(w, r, http.StatusOK, out)
}

type priceInput struct {
	Currency    string `json:"currency"`
	AmountMinor int64  `json:"amount_minor"`
}

type resellerPriceInput struct {
	Currency       string `json:"currency"`
	WholesaleMinor int64  `json:"wholesale_minor"`
	RetailMinor    *int64 `json:"retail_minor"`
}

type planRequest struct {
	Name                *string       `json:"name"`
	Description         *string       `json:"description"`
	Public              *bool         `json:"public"`
	DurationDays        *int          `json:"duration_days"`
	DeviceLimit         *int          `json:"device_limit"`
	BandwidthLimitBytes optInt64      `json:"bandwidth_limit_bytes"`
	Tier                *string       `json:"tier"`
	AllowedRegions      *[]string     `json:"allowed_regions"`
	SortOrder           *int          `json:"sort_order"`
	Prices              *[]priceInput `json:"prices"`
	// ResellerPrices are the default prices for resellers (00027).
	ResellerPrices *[]resellerPriceInput `json:"reseller_prices"`
}

func (req planRequest) fields() plans.Fields {
	f := plans.Fields{Name: req.Name, Description: req.Description, Public: req.Public, DurationDays: req.DurationDays,
		DeviceLimit: req.DeviceLimit, Tier: req.Tier, AllowedRegions: req.AllowedRegions, SortOrder: req.SortOrder}
	if req.BandwidthLimitBytes.Set {
		if req.BandwidthLimitBytes.Null {
			f.ClearBandwidthLimit = true
		} else {
			v := req.BandwidthLimitBytes.Value
			f.BandwidthLimitBytes = &v
		}
	}
	if req.Prices != nil {
		ps := make([]plans.Price, len(*req.Prices))
		for i, p := range *req.Prices {
			ps[i] = plans.Price{Currency: p.Currency, AmountMinor: p.AmountMinor}
		}
		f.Prices = &ps
	}
	if req.ResellerPrices != nil {
		ps := make([]plans.ResellerPrice, len(*req.ResellerPrices))
		for i, p := range *req.ResellerPrices {
			ps[i] = plans.ResellerPrice{Currency: p.Currency, WholesaleMinor: p.WholesaleMinor, RetailMinor: p.RetailMinor}
		}
		f.ResellerPrices = &ps
	}
	return f
}

func (h *handlers) adminListPlans(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Plans.AdminList(r.Context(), p)
	if err != nil {
		return err
	}
	out := make([]planView, len(list))
	for i, pl := range list {
		out[i] = newPlanView(pl)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminCreatePlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Code string `json:"code"`
		planRequest
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("code", req.Code, 50)
	if err := fc.err(); err != nil {
		return err
	}
	pl, err := h.Plans.Create(r.Context(), p, req.Code, req.fields())
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/plans/"+pl.ID.String())
	return writeData(w, r, http.StatusCreated, newPlanView(pl))
}

func (h *handlers) adminGetPlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	pl, err := h.Plans.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPlanView(pl))
}

func (h *handlers) adminUpdatePlan(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "planID", "plan ID")
	if err != nil {
		return err
	}
	var req struct {
		planRequest
		Status *plans.Status `json:"status"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	f := req.fields()
	f.Status = req.Status
	if f == (plans.Fields{}) {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	pl, err := h.Plans.Update(r.Context(), p, id, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPlanView(pl))
}

// --- subscriptions -------------------------------------------------------------

func (h *handlers) currentSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := h.Subscriptions.Current(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if s == nil {
		return writeData(w, r, http.StatusOK, nil)
	}
	n, err := h.Devices.CountActive(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, currentSubscriptionView{subscriptionView: newSubscriptionView(s), DevicesUsed: n})
}

func subscriptionCursor(r *http.Request) (*subscriptions.Cursor, error) {
	c := r.URL.Query().Get("cursor")
	if c == "" {
		return nil, nil
	}
	var cur subscriptions.Cursor
	if herr := httpx.DecodeCursor(c, &cur); herr != nil {
		return nil, herr
	}
	return &cur, nil
}

func paginationMeta(limit int, next any) (*httpx.Meta, error) {
	meta := &httpx.Meta{Pagination: &httpx.Pagination{Limit: limit}}
	if next != nil {
		c, err := httpx.EncodeCursor(next)
		if err != nil {
			return nil, err
		}
		meta.Pagination.NextCursor = c
	}
	return meta, nil
}

func (h *handlers) listSubscriptions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	limit, herr := httpx.ParseLimit(r, 20, 100)
	if herr != nil {
		return herr
	}
	cur, err := subscriptionCursor(r)
	if err != nil {
		return err
	}
	list, next, err := h.Subscriptions.ListOwn(r.Context(), p, cur, limit)
	if err != nil {
		return err
	}
	out := make([]subscriptionView, len(list))
	for i, s := range list {
		out[i] = newSubscriptionView(s)
	}
	var nextAny any
	if next != nil {
		nextAny = next
	}
	meta, err := paginationMeta(limit, nextAny)
	if err != nil {
		return err
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

func (h *handlers) adminListSubscriptions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	limit, herr := httpx.ParseLimit(r, 20, 100)
	if herr != nil {
		return herr
	}
	q := r.URL.Query()
	f := subscriptions.Filter{Status: subscriptions.Status(q.Get("status")), Limit: limit}
	var fc fieldCheck
	switch f.Status {
	case "", subscriptions.StatusActive, subscriptions.StatusSuspended, subscriptions.StatusExpired, subscriptions.StatusCancelled:
	default:
		fc = append(fc, httpxField("status", "must be one of active, suspended, expired, cancelled"))
	}
	if v := q.Get("user_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			fc = append(fc, httpxField("user_id", "must be a UUID"))
		} else {
			f.UserID = &id
		}
	}
	if err := fc.err(); err != nil {
		return err
	}
	if f.After, err = subscriptionCursor(r); err != nil {
		return err
	}
	list, next, err := h.Subscriptions.AdminList(r.Context(), p, f)
	if err != nil {
		return err
	}
	out := make([]adminSubscriptionView, len(list))
	for i, s := range list {
		out[i] = newAdminSubscriptionView(s)
	}
	var nextAny any
	if next != nil {
		nextAny = next
	}
	meta, err := paginationMeta(limit, nextAny)
	if err != nil {
		return err
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

func (h *handlers) adminGrantSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		UserID string `json:"user_id"`
		PlanID string `json:"plan_id"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	userID, uerr := uuid.Parse(req.UserID)
	if uerr != nil {
		fc = append(fc, httpxField("user_id", "must be a UUID"))
	}
	planID, perr := uuid.Parse(req.PlanID)
	if perr != nil {
		fc = append(fc, httpxField("plan_id", "must be a UUID"))
	}
	fc.optional("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	s, err := h.Subscriptions.Grant(r.Context(), p, userID, planID, req.Reason)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/subscriptions/"+s.ID.String())
	return writeData(w, r, http.StatusCreated, newAdminSubscriptionView(s))
}

func (h *handlers) adminGetSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	s, err := h.Subscriptions.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminSubscriptionView(s))
}

func (h *handlers) adminSubscriptionHistory(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	hist, err := h.Subscriptions.History(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newHistoryViews(hist))
}

// subscriptionAction decodes the optional reason of a state change and runs it.
func (h *handlers) subscriptionAction(w http.ResponseWriter, r *http.Request, withBody bool,
	run func(id uuid.UUID, body map[string]json.RawMessage) (*subscriptions.Subscription, error)) error {
	if _, err := principal(r); err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	var body map[string]json.RawMessage
	if withBody {
		if err := decode(r, &body); err != nil {
			return err
		}
	}
	s, err := run(id, body)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminSubscriptionView(s))
}

func (h *handlers) adminExtendSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	var req struct {
		Days   *int   `json:"days"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Days == nil {
		return validation("days", "is required")
	}
	var fc fieldCheck
	fc.optional("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	s, err := h.Subscriptions.Extend(r.Context(), p, id, *req.Days, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminSubscriptionView(s))
}

func (h *handlers) adminSuspendSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	s, err := h.Subscriptions.Suspend(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminSubscriptionView(s))
}

func (h *handlers) adminReactivateSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	return h.subscriptionAction(w, r, false, func(id uuid.UUID, _ map[string]json.RawMessage) (*subscriptions.Subscription, error) {
		return h.Subscriptions.Reactivate(r.Context(), p, id)
	})
}

func (h *handlers) adminCancelSubscription(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "subscriptionID", "subscription ID")
	if err != nil {
		return err
	}
	var req struct {
		AtPeriodEnd *bool  `json:"at_period_end"`
		Reason      string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.AtPeriodEnd == nil {
		return validation("at_period_end", "is required (true: at the end of the period, false: now)")
	}
	var fc fieldCheck
	fc.optional("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	s, err := h.Subscriptions.Cancel(r.Context(), p, id, *req.AtPeriodEnd, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminSubscriptionView(s))
}

func (h *handlers) adminWithdrawCancellation(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	return h.subscriptionAction(w, r, false, func(id uuid.UUID, _ map[string]json.RawMessage) (*subscriptions.Subscription, error) {
		return h.Subscriptions.WithdrawCancellation(r.Context(), p, id)
	})
}

// --- devices -------------------------------------------------------------------

func deviceStatusFilter(r *http.Request, def devices.Status) (devices.Status, error) {
	switch v := r.URL.Query().Get("status"); v {
	case "":
		return def, nil
	case "all":
		return "", nil
	case string(devices.StatusActive), string(devices.StatusRevoked):
		return devices.Status(v), nil
	}
	return "", validation("status", "must be active, revoked or all")
}

func (h *handlers) listDevices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	status, err := deviceStatusFilter(r, devices.StatusActive)
	if err != nil {
		return err
	}
	list, err := h.Devices.List(r.Context(), p, status)
	if err != nil {
		return err
	}
	out := make([]deviceView, len(list))
	for i, d := range list {
		out[i] = newDeviceView(d)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) registerDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Name       string `json:"name"`
		Platform   string `json:"platform"`
		AppVersion string `json:"app_version"`
		PublicKey  string `json:"public_key"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("name", req.Name, 256)
	fc.required("platform", req.Platform, 16)
	// No public key: the Core generates the key pair (ADR-0034).
	fc.optional("public_key", req.PublicKey, 64)
	fc.optional("app_version", req.AppVersion, 64)
	if err := fc.err(); err != nil {
		return err
	}
	d, err := h.Devices.Register(r.Context(), p, devices.Input{Name: req.Name, Platform: devices.Platform(req.Platform),
		AppVersion: req.AppVersion, PublicKey: req.PublicKey})
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/devices/"+d.ID.String())
	return writeData(w, r, http.StatusCreated, newDeviceView(d))
}

func (h *handlers) getDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	d, err := h.Devices.Get(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newDeviceView(d))
}

func (h *handlers) updateDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	var req struct {
		Name       *string   `json:"name"`
		AppVersion optString `json:"app_version"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	patch := devices.Patch{Name: req.Name}
	if req.AppVersion.Set {
		if req.AppVersion.Null {
			patch.ClearAppVersion = true
		} else {
			v := req.AppVersion.Value
			patch.AppVersion = &v
		}
	}
	if patch.Name == nil && patch.AppVersion == nil && !patch.ClearAppVersion {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	d, err := h.Devices.Update(r.Context(), p, id, patch)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newDeviceView(d))
}

func (h *handlers) revokeDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	if err := h.Devices.Revoke(r.Context(), p, id); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) rotateDeviceKey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	var req struct {
		PublicKey string `json:"public_key"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	// No public key: the Core generates the new key pair (ADR-0034).
	fc.optional("public_key", req.PublicKey, 64)
	if err := fc.err(); err != nil {
		return err
	}
	d, err := h.Devices.RotateKey(r.Context(), p, id, req.PublicKey)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newDeviceView(d))
}

// getDeviceConfig returns the device's complete configuration file, private
// key included, for a key the Core generated (ADR-0034).
func (h *handlers) getDeviceConfig(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	c, err := h.VPN.DeviceConfig(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, deviceConfigView{DeviceID: id, ConnectionID: c.Connection.Peer.ID, Text: c.Text})
}

// connectionCursor is the cursor of a device's connect history.
type connectionCursor struct {
	BeforeID int64 `json:"before_id"`
}

// connectionPage reads the cursor and limit of a connect history request.
func connectionPage(r *http.Request) (devices.ConnectionPage, error) {
	limit, herr := httpx.ParseLimit(r, 20, 100)
	if herr != nil {
		return devices.ConnectionPage{}, herr
	}
	page := devices.ConnectionPage{Limit: limit}
	if c := r.URL.Query().Get("cursor"); c != "" {
		var cur connectionCursor
		if herr := httpx.DecodeCursor(c, &cur); herr != nil {
			return page, herr
		}
		if cur.BeforeID <= 0 {
			return page, validation("cursor", "is not a valid cursor")
		}
		page.BeforeID = cur.BeforeID
	}
	return page, nil
}

func connectionMeta(limit int, next int64) (*httpx.Meta, error) {
	if next == 0 {
		return paginationMeta(limit, nil)
	}
	return paginationMeta(limit, connectionCursor{BeforeID: next})
}

// listDeviceConnections is GET /devices/{deviceID}/connections: the
// caller's own device's connects, newest first (ADR-0049). Another user's
// device is 404.
func (h *handlers) listDeviceConnections(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	page, err := connectionPage(r)
	if err != nil {
		return err
	}
	list, next, err := h.Devices.Connections(r.Context(), p, id, page)
	if err != nil {
		return err
	}
	out := make([]deviceConnectionView, len(list))
	for i, c := range list {
		out[i] = newDeviceConnectionView(c)
	}
	meta, err := connectionMeta(page.Limit, next)
	if err != nil {
		return err
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

// adminListDeviceConnections is GET /admin/devices/{deviceID}/connections
// (devices:read): any device's connects with the node that answered.
func (h *handlers) adminListDeviceConnections(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	page, err := connectionPage(r)
	if err != nil {
		return err
	}
	list, next, err := h.Devices.AdminConnections(r.Context(), p, id, page)
	if err != nil {
		return err
	}
	out := make([]adminDeviceConnectionView, len(list))
	for i, c := range list {
		out[i] = adminDeviceConnectionView{deviceConnectionView: newDeviceConnectionView(c), NodeID: c.NodeID, NodeName: c.NodeName}
	}
	meta, err := connectionMeta(page.Limit, next)
	if err != nil {
		return err
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

func (h *handlers) adminListUserDevices(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	userID, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	status, err := deviceStatusFilter(r, "")
	if err != nil {
		return err
	}
	list, err := h.Devices.AdminList(r.Context(), p, userID, status)
	if err != nil {
		return err
	}
	out := make([]adminDeviceView, len(list))
	for i, d := range list {
		out[i] = newAdminDeviceView(d)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminGetDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	d, err := h.Devices.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminDeviceView(d))
}

func (h *handlers) adminRevokeDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	d, err := h.Devices.AdminRevoke(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminDeviceView(d))
}
