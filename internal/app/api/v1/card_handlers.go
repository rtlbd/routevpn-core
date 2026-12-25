package v1

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/reseller"
)

// Scratch cards (ADR-0031, ADR-0032) and e-mail sign-in codes (ADR-0031).

// maxCardInput bounds a card number as sent (12 digits and white space).
const maxCardInput = 32

// --- views -----------------------------------------------------------------------------

type cardCountsView struct {
	NotActive int `json:"not_active"`
	Active    int `json:"active"`
	Expired   int `json:"expired"`
	Pending   int `json:"pending"`
	Suspended int `json:"suspended"`
}

type cardBatchView struct {
	ID            uuid.UUID      `json:"id"`
	Name          string         `json:"name"`
	PlanID        uuid.UUID      `json:"plan_id"`
	PlanName      string         `json:"plan_name"`
	PlanDays      int            `json:"plan_duration_days"`
	ResellerID    *uuid.UUID     `json:"reseller_id"`
	ResellerName  *string        `json:"reseller_name"`
	Count         int            `json:"count"`
	Status        string         `json:"status"`
	Counts        cardCountsView `json:"counts"`
	CreatedBy     *uuid.UUID     `json:"created_by"`
	CreatedAt     time.Time      `json:"created_at"`
	ApprovedAt    *time.Time     `json:"approved_at"`
	ApprovedBy    *uuid.UUID     `json:"approved_by"`
	SelfApproved  bool           `json:"self_approved"`
	SuspendedAt   *time.Time     `json:"suspended_at"`
	SuspendReason *string        `json:"suspend_reason"`
	RemovedAt     *time.Time     `json:"removed_at"`
	RemoveReason  *string        `json:"remove_reason"`
}

func newCardBatchView(b *cards.Batch) cardBatchView {
	return cardBatchView{ID: b.ID, Name: b.Name, PlanID: b.PlanID, PlanName: b.PlanName, PlanDays: b.PlanDays, ResellerID: b.ResellerID,
		ResellerName: b.ResellerName, Count: b.Count, Status: string(b.Status),
		Counts: cardCountsView{NotActive: b.Counts.NotActive, Active: b.Counts.Active, Expired: b.Counts.Expired,
			Pending: b.Counts.Pending, Suspended: b.Counts.Suspended},
		CreatedBy: b.CreatedBy, CreatedAt: b.CreatedAt, ApprovedAt: b.ApprovedAt, ApprovedBy: b.ApprovedBy, SelfApproved: b.SelfApproved, SuspendedAt: b.SuspendedAt, SuspendReason: b.SuspendReason,
		RemovedAt: b.RemovedAt, RemoveReason: b.RemoveReason}
}

func newCardBatchViews(list []*cards.Batch) []cardBatchView {
	out := make([]cardBatchView, len(list))
	for i, b := range list {
		out[i] = newCardBatchView(b)
	}
	return out
}

type cardView struct {
	ID                 uuid.UUID  `json:"id"`
	Serial             int        `json:"serial"`
	Hint               string     `json:"hint"`
	BatchID            uuid.UUID  `json:"batch_id"`
	BatchName          string     `json:"batch_name"`
	ResellerID         *uuid.UUID `json:"reseller_id"`
	Status             string     `json:"status"`
	ActivatedAt        *time.Time `json:"activated_at"`
	AccountID          *uuid.UUID `json:"account_id"`
	SubscriptionID     *uuid.UUID `json:"subscription_id"`
	SubscriptionEndsAt *time.Time `json:"subscription_ends_at"`
	ResetCount         int        `json:"reset_count"`
	RebindPending      bool       `json:"rebind_pending"`
	SuspendedAt        *time.Time `json:"suspended_at"`
	SuspendReason      *string    `json:"suspend_reason"`
	NumberKept         bool       `json:"number_kept"`
	RevealedAt         *time.Time `json:"revealed_at"`
	RevealedBy         *uuid.UUID `json:"revealed_by"`
	RevealCount        int        `json:"reveal_count"`
	// Account is the card's owner as the service decided the caller may
	// see it (cards.Viewer); null for a card never used or when hidden.
	Account *cardAccountView `json:"account"`
}

// cardAccountView is a card's owner (CardAccount in the spec).
type cardAccountView struct {
	ID    *uuid.UUID `json:"id"`
	Kind  string     `json:"kind"`
	Email *string    `json:"email"`
}

// newCardView: staff see when a card's number was last shown (ADR-0041);
// a reseller's listing leaves it out (null and 0). The owner (account) is
// whatever the service left in c.Account for the caller.
func newCardView(c *cards.Card, staff bool) cardView {
	v := cardView{ID: c.ID, Serial: c.Serial, Hint: c.Hint, BatchID: c.BatchID, BatchName: c.BatchName, ResellerID: c.ResellerID, Status: string(c.Status),
		ActivatedAt: c.ActivatedAt, AccountID: c.AccountID, SubscriptionID: c.SubscriptionID, SubscriptionEndsAt: c.SubscriptionEndsAt,
		ResetCount: c.ResetCount, RebindPending: c.RebindPending, SuspendedAt: c.SuspendedAt, SuspendReason: c.SuspendReason,
		NumberKept: c.NumberKept}
	if a := c.Account; a != nil {
		v.Account = &cardAccountView{ID: a.ID, Kind: string(a.Kind), Email: a.Email}
	}
	if staff {
		v.RevealedAt, v.RevealedBy, v.RevealCount = c.RevealedAt, c.RevealedBy, c.RevealCount
	}
	return v
}

func newCardViews(list []*cards.Card, staff bool) []cardView {
	out := make([]cardView, len(list))
	for i, c := range list {
		out[i] = newCardView(c, staff)
	}
	return out
}

// newCardExportView answers an export of a batch's unused cards.
func newCardExportView(e *cards.Export) map[string]any {
	list := make([]map[string]any, len(e.Cards))
	for i, c := range e.Cards {
		list[i] = map[string]any{"serial": c.Serial, "number": c.Number}
	}
	return map[string]any{"batch": newCardBatchView(e.Batch), "cards": list, "unavailable": e.Unavailable}
}

func newCardStatsView(s *cards.Stats) map[string]any {
	return map[string]any{"batches": s.Batches, "cards": s.Cards, "not_active": s.NotActive, "active": s.Active,
		"expired": s.Expired, "pending": s.Pending, "suspended": s.Suspended}
}

func newCardResetView(c *cards.Reset) map[string]any {
	return map[string]any{"card_id": c.CardID, "hint": c.Hint, "user_id": c.UserID,
		"reset_count": c.ResetCount, "devices_revoked": c.DevicesRevoked}
}

// newCardPurchaseView answers a batch creation: the numbers (once), and
// for a reseller batch the wallet transaction and the balance before it.
func newCardPurchaseView(b *cards.Batch, numbers []string, buy *reseller.CardPurchase) map[string]any {
	v := map[string]any{"batch": newCardBatchView(b), "numbers": numbers}
	if buy != nil {
		v["transaction"] = newWalletTransactionView(buy.Transaction)
		v["balance_before_minor"] = buy.BalanceBefore
	}
	return v
}

// --- query parsing ---------------------------------------------------------------------

// issuer parses reseller_id: a reseller's UUID, or "staff" for batches no
// reseller bought.
func issuer(r *http.Request, fc *fieldCheck) cards.Issuer {
	if r.URL.Query().Get("reseller_id") == "staff" {
		return cards.Issuer{Staff: true}
	}
	return cards.Issuer{ResellerID: optionalUUID(r, "reseller_id", fc)}
}

func batchFilter(r *http.Request, fc *fieldCheck) cards.BatchFilter {
	q := r.URL.Query().Get("q")
	fc.optional("q", q, 100)
	return cards.BatchFilter{Status: cards.BatchStatus(oneOf(r, "status", fc, "pending", "active", "suspended", "removed")), Query: q,
		Before: beforeID(r, fc), Limit: listLimit(r, cards.MaxListed, fc)}
}

func cardFilter(r *http.Request, fc *fieldCheck) cards.CardFilter {
	q := r.URL.Query().Get("q")
	fc.optional("q", q, maxCardInput)
	return cards.CardFilter{BatchID: optionalUUID(r, "batch_id", fc),
		Status: cards.Status(oneOf(r, "status", fc, "not_active", "active", "expired", "pending", "suspended", "removed")), Query: q,
		Serial: serialParam(r, fc), Before: beforeID(r, fc), Limit: listLimit(r, cards.MaxListed, fc)}
}

// serialParam parses serial: a card's serial in its batch (0: absent).
func serialParam(r *http.Request, fc *fieldCheck) int {
	raw := r.URL.Query().Get("serial")
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > cards.MaxBatch {
		*fc = append(*fc, httpx.FieldError{Field: "serial", Reason: "must be an integer between 1 and " + strconv.Itoa(cards.MaxBatch)})
	}
	return n
}

type cardBatchRequest struct {
	Name       string `json:"name"`
	PlanID     string `json:"plan_id"`
	Count      int    `json:"count"`
	ResellerID string `json:"reseller_id"`
	// Reference makes an order paid from a reseller's wallet safe to repeat.
	Reference *string `json:"reference"`
}

// order is the batch as an order paid from a reseller's wallet.
func (b cardBatchRequest) order(planID uuid.UUID) (reseller.CardOrder, error) {
	o := reseller.CardOrder{Name: b.Name, PlanID: planID, Count: b.Count}
	if b.Reference != nil {
		if o.Reference = *b.Reference; strings.TrimSpace(o.Reference) == "" {
			return o, validation("reference", "must not be empty")
		}
	}
	return o, nil
}

// writeCardOrder answers an order paid from a reseller's wallet: 201, or 200
// when its reference shows that it was made before and nothing was paid now.
func writeCardOrder(w http.ResponseWriter, r *http.Request, buy *reseller.CardPurchase) error {
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusCreated
	if buy.Replayed {
		w.Header().Set(idempotency.HeaderReplayed, "true")
		status = http.StatusOK
	}
	return writeData(w, r, status, newCardPurchaseView(buy.Batch, buy.Numbers, buy))
}

func (b cardBatchRequest) parse(allowReseller bool) (planID, resellerID uuid.UUID, err error) {
	var fc fieldCheck
	fc.required("name", b.Name, 400)
	planID = parseUUIDField(&fc, "plan_id", b.PlanID)
	if b.ResellerID != "" {
		if !allowReseller {
			fc = append(fc, httpx.FieldError{Field: "reseller_id", Reason: "is not allowed here"})
		} else {
			resellerID = parseUUIDField(&fc, "reseller_id", b.ResellerID)
		}
	}
	return planID, resellerID, fc.err()
}

type reasonRequest struct {
	Reason string `json:"reason"`
}

func decodeReason(r *http.Request) (string, error) {
	var req reasonRequest
	if err := decode(r, &req); err != nil {
		return "", err
	}
	var fc fieldCheck
	fc.required("reason", req.Reason, 2000)
	return req.Reason, fc.err()
}

// decodeOptionalReason reads an optional {reason}: no body (Content-Length
// 0), {} or {"reason": "..."}. Unknown fields are still refused; the
// service validates a reason that is given.
func decodeOptionalReason(r *http.Request) (string, error) {
	var req reasonRequest
	if err := decodeOptional(r, &req); err != nil {
		return "", err
	}
	var fc fieldCheck
	fc.optional("reason", req.Reason, 2000)
	return req.Reason, fc.err()
}

// --- customer ----------------------------------------------------------------------------

type cardActivationView struct {
	Tokens tokenView `json:"tokens"`
	// Device is null when no device was sent (a sign-in with the number
	// alone), when the term has ended (Subscription is null too: the
	// account renews before it registers a device), or when the plan's
	// device limit is reached.
	Device       *deviceView       `json:"device"`
	Subscription *subscriptionView `json:"subscription"`
	// Rebound is true when the card signed in an existing card account.
	Rebound bool `json:"rebound"`
}

// activateCard is POST /api/v1/cards/activate: no account is needed. The
// app sends the card number and its device (with the public key it
// generated, or none to have the Core generate the key pair, ADR-0034);
// the dashboard sends the number alone and adds devices afterwards. The
// answer signs the caller in; with X-Token-Transport: cookie the refresh
// token goes in the HttpOnly cookie (ADR-0029).
func (h *handlers) activateCard(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Code string `json:"code"`
		// Device is optional: without it the card signs in only, and the
		// customer adds devices like any account (the dashboard).
		Device *struct {
			Name       string `json:"name"`
			Platform   string `json:"platform"`
			AppVersion string `json:"app_version"`
			PublicKey  string `json:"public_key"`
		} `json:"device"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("code", req.Code, maxCardInput)
	var dev *devices.Input
	if req.Device != nil {
		fc.required("device.name", req.Device.Name, 256)
		fc.required("device.platform", req.Device.Platform, 16)
		// No public key: the Core generates the key pair (ADR-0034).
		fc.optional("device.public_key", req.Device.PublicKey, 64)
		fc.optional("device.app_version", req.Device.AppVersion, 64)
		dev = &devices.Input{Name: req.Device.Name, Platform: devices.Platform(req.Device.Platform),
			AppVersion: req.Device.AppVersion, PublicKey: req.Device.PublicKey}
	}
	if err := fc.err(); err != nil {
		return err
	}
	a, err := h.Cards.Activate(r.Context(), req.Code, dev)
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if a.Rebound {
		status = http.StatusOK
	}
	v := cardActivationView{Tokens: newTokenView(a.Tokens, h.Now()), Rebound: a.Rebound}
	// The dashboard keeps the refresh token in an HttpOnly cookie, as at
	// password sign-in (ADR-0029).
	if wantsCookieTransport(r) {
		h.setRefreshCookie(w, &v.Tokens)
	}
	if a.Device != nil {
		dv := newDeviceView(a.Device)
		v.Device = &dv
	}
	if a.Subscription != nil {
		sv := newSubscriptionView(a.Subscription)
		v.Subscription = &sv
	}
	return writeData(w, r, status, v)
}

// redeemCard is POST /api/v1/cards/redeem: a signed-in account adds a
// card's term (renewal).
func (h *handlers) redeemCard(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("code", req.Code, maxCardInput)
	if err := fc.err(); err != nil {
		return err
	}
	red, err := h.Cards.Redeem(r.Context(), p, req.Code)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, map[string]any{
		"card_id": red.CardID, "created": red.Created, "subscription": newSubscriptionView(red.Subscription),
	})
}

// --- admin ---------------------------------------------------------------------------------

func (h *handlers) adminCardStats(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	iss := issuer(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	st, err := h.Cards.AdminStats(r.Context(), p, iss)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardStatsView(st))
}

func (h *handlers) adminListCardBatches(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := batchFilter(r, &fc)
	f.Issuer = issuer(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Cards.AdminListBatches(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardBatchViews(list))
}

// adminCreateCardBatch is POST /api/v1/admin/card-batches. With
// reseller_id the batch is the reseller's and its wholesale price is
// debited from the reseller's wallet (resellers:write as well).
func (h *handlers) adminCreateCardBatch(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req cardBatchRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	planID, resellerID, err := req.parse(true)
	if err != nil {
		return err
	}
	const location = "/api/v1/admin/card-batches/"
	if resellerID != uuid.Nil {
		o, err := req.order(planID)
		if err != nil {
			return err
		}
		buy, err := h.Reseller.IssueCards(r.Context(), p, resellerID, o)
		if err != nil {
			return err
		}
		w.Header().Set("Location", location+buy.Batch.ID.String())
		return writeCardOrder(w, r, buy)
	}
	if req.Reference != nil {
		return validation("reference", "needs reseller_id: a batch of the staff costs nothing")
	}
	b, numbers, err := h.Cards.CreateBatch(r.Context(), p, cards.NewBatch{Name: req.Name, PlanID: planID, Count: req.Count})
	if err != nil {
		return err
	}
	w.Header().Set("Location", location+b.ID.String())
	return writeData(w, r, http.StatusCreated, newCardPurchaseView(b, numbers, nil))
}

func (h *handlers) adminGetCardBatch(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "batchID", "batch ID")
	if err != nil {
		return err
	}
	b, err := h.Cards.AdminGetBatch(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardBatchView(b))
}

// adminExportCards is POST /api/v1/admin/card-batches/{batchID}/export:
// the numbers of the batch's unused cards (cards:write). POST, because it
// is audited and rate limited; the response holds card numbers, so it is
// not idempotent-cached.
func (h *handlers) adminExportCards(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "batchID", "batch ID")
	if err != nil {
		return err
	}
	e, err := h.Cards.AdminExportUnused(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardExportView(e))
}

// adminCardBatchAction is approve, suspend, reactivate or remove.
func (h *handlers) adminCardBatchAction(action string) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := principal(r)
		if err != nil {
			return err
		}
		id, err := uuidParam(r, "batchID", "batch ID")
		if err != nil {
			return err
		}
		reason, err := decodeReason(r)
		if err != nil {
			return err
		}
		var b *cards.Batch
		switch action {
		case "approve":
			b, err = h.Cards.ApproveBatch(r.Context(), p, id, reason)
		case "suspend":
			b, err = h.Cards.SuspendBatch(r.Context(), p, id, reason)
		case "reactivate":
			b, err = h.Cards.ReactivateBatch(r.Context(), p, id, reason)
		default:
			b, err = h.Cards.RemoveBatch(r.Context(), p, id, reason)
		}
		if err != nil {
			return err
		}
		return writeData(w, r, http.StatusOK, newCardBatchView(b))
	}
}

func (h *handlers) adminListCards(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := cardFilter(r, &fc)
	f.Issuer = issuer(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Cards.AdminListCards(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardViews(list, true))
}

type cardResetRequest struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

func (c *cardResetRequest) decode(r *http.Request, needCode bool) error {
	if err := decode(r, c); err != nil {
		return err
	}
	var fc fieldCheck
	if needCode {
		fc.required("code", c.Code, maxCardInput)
	} else if c.Code != "" {
		fc = append(fc, httpx.FieldError{Field: "code", Reason: "is not allowed here"})
	}
	fc.required("reason", c.Reason, 2000)
	return fc.err()
}

// adminResetCard is POST /api/v1/admin/cards/reset {code, reason}.
func (h *handlers) adminResetCard(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req cardResetRequest
	if err := req.decode(r, true); err != nil {
		return err
	}
	res, err := h.Cards.AdminResetByNumber(r.Context(), p, req.Code, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardResetView(res))
}

// adminResetCardByID is POST /api/v1/admin/cards/{cardID}/reset {reason}.
func (h *handlers) adminResetCardByID(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cardID", "card ID")
	if err != nil {
		return err
	}
	var req cardResetRequest
	if err := req.decode(r, false); err != nil {
		return err
	}
	res, err := h.Cards.AdminResetByID(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardResetView(res))
}

// adminRevealCard is POST /api/v1/admin/cards/{cardID}/reveal, with no
// body, {} or {reason} (cards:reveal, ADR-0041, amended: the reason is
// optional): the card's full number, whatever its state. POST, because it
// is audited and rate limited; the answer holds a card number, so it is
// not idempotent-cached and must not be cached by a client.
func (h *handlers) adminRevealCard(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cardID", "card ID")
	if err != nil {
		return err
	}
	reason, err := decodeOptionalReason(r)
	if err != nil {
		return err
	}
	rev, err := h.Cards.Reveal(r.Context(), p, id, reason)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return writeData(w, r, http.StatusOK, map[string]any{"card": newCardView(rev.Card, true), "number": rev.Number})
}

// adminCardAction is POST /api/v1/admin/cards/{cardID}/suspend or
// /reactivate {reason} (cards:write, ADR-0041).
func (h *handlers) adminCardAction(action string) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := principal(r)
		if err != nil {
			return err
		}
		id, err := uuidParam(r, "cardID", "card ID")
		if err != nil {
			return err
		}
		reason, err := decodeReason(r)
		if err != nil {
			return err
		}
		var c *cards.Card
		if action == "suspend" {
			c, err = h.Cards.SuspendCard(r.Context(), p, id, reason)
		} else {
			c, err = h.Cards.ReactivateCard(r.Context(), p, id, reason)
		}
		if err != nil {
			return err
		}
		return writeData(w, r, http.StatusOK, newCardView(c, true))
	}
}

// --- reseller ------------------------------------------------------------------------------

func (h *handlers) resellerCardStats(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	st, err := h.Reseller.CardStats(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardStatsView(st))
}

func (h *handlers) resellerCardBatches(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := batchFilter(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.CardBatches(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardBatchViews(list))
}

func (h *handlers) resellerBuyCards(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req cardBatchRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	planID, _, err := req.parse(false)
	if err != nil {
		return err
	}
	o, err := req.order(planID)
	if err != nil {
		return err
	}
	buy, err := h.Reseller.OrderCards(r.Context(), p, o)
	if err != nil {
		return err
	}
	return writeCardOrder(w, r, buy)
}

func (h *handlers) resellerCardBatch(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "batchID", "batch ID")
	if err != nil {
		return err
	}
	b, err := h.Reseller.CardBatch(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardBatchView(b))
}

// resellerExportCards is POST /api/v1/reseller/card-batches/{batchID}/export.
func (h *handlers) resellerExportCards(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "batchID", "batch ID")
	if err != nil {
		return err
	}
	e, err := h.Reseller.ExportCards(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardExportView(e))
}

func (h *handlers) resellerCards(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := cardFilter(r, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Reseller.Cards(r.Context(), p, f)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardViews(list, false))
}

// resellerResetCard is POST /api/v1/reseller/cards/reset {code, reason}.
func (h *handlers) resellerResetCard(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req cardResetRequest
	if err := req.decode(r, true); err != nil {
		return err
	}
	res, err := h.Reseller.ResetCard(r.Context(), p, req.Code, uuid.Nil, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardResetView(res))
}

// resellerResetCardByID is POST /api/v1/reseller/cards/{cardID}/reset.
func (h *handlers) resellerResetCardByID(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cardID", "card ID")
	if err != nil {
		return err
	}
	var req cardResetRequest
	if err := req.decode(r, false); err != nil {
		return err
	}
	res, err := h.Reseller.ResetCard(r.Context(), p, "", id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCardResetView(res))
}

// resellerRevealCard is POST /api/v1/reseller/cards/{cardID}/reveal (no
// body): the number of one unused card of the caller's batches (ADR-0041,
// amended). Like the administrators' reveal, the answer is not
// idempotent-cached and must not be cached by a client.
func (h *handlers) resellerRevealCard(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cardID", "card ID")
	if err != nil {
		return err
	}
	rev, err := h.Reseller.RevealCard(r.Context(), p, id)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return writeData(w, r, http.StatusOK, map[string]any{"card": newCardView(rev.Card, false), "number": rev.Number})
}

// --- e-mail sign-in codes --------------------------------------------------------------------

// requestLoginCode is POST /api/v1/auth/email-code: 202 for every valid
// address, registered or not.
func (h *handlers) requestLoginCode(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email string `json:"email"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, 320)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.RequestLoginCode(r.Context(), req.Email); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, map[string]any{
		"message": "if this address can sign in with a code, a code is on its way",
	})
}

// verifyLoginCode is POST /api/v1/auth/email-code/verify.
func (h *handlers) verifyLoginCode(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, 320)
	fc.required("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	pair, err := h.Auth.VerifyLoginCode(r.Context(), req.Email, req.Code)
	if err != nil {
		return err
	}
	return h.writeTokens(w, r, newTokenView(pair, h.Now()))
}

// --- account codes (mobile app) --------------------------------------------------------------

// verifyEmailCode is POST /api/v1/auth/verify-email/code: confirms the
// address with the code from the verification e-mail and makes the caller
// the account's owner (auth.Service.VerifyEmailCode). password is optional:
// when sent it becomes the account's password, when left out the account
// has none. 200 with tokens when the account may sign in with a code,
// otherwise 204 (sign in with the password).
func (h *handlers) verifyEmailCode(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
		// json.RawMessage tells a missing member (nil) from null. Leaving
		// the password out removes the account's password, so a null, which
		// a client sends by mistake more easily than nothing, is refused
		// instead of being read as "no password".
		Password json.RawMessage `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	fc.required("code", req.Code, maxCodeLength)
	var password *string
	if req.Password != nil {
		var pw string
		if string(req.Password) == "null" || json.Unmarshal(req.Password, &pw) != nil {
			fc = append(fc, httpx.FieldError{Field: "password", Reason: "must be a string; leave it out to set no password"})
		} else {
			fc.optional("password", pw, maxPasswordBytes)
			password = &pw
		}
	}
	if err := fc.err(); err != nil {
		return err
	}
	pair, err := h.Auth.VerifyEmailCode(r.Context(), req.Email, req.Code, password)
	if err != nil {
		return err
	}
	if pair == nil {
		return noContent(w)
	}
	return h.writeTokens(w, r, newTokenView(pair, h.Now()))
}

// resetPasswordCode is POST /api/v1/auth/reset-password/code.
func (h *handlers) resetPasswordCode(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email       string `json:"email"`
		Code        string `json:"code"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	fc.required("code", req.Code, maxCodeLength)
	fc.required("new_password", req.NewPassword, maxPasswordBytes)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.ResetPasswordCode(r.Context(), req.Email, req.Code, req.NewPassword); err != nil {
		return err
	}
	return noContent(w)
}

// resendCode is POST /api/v1/auth/resend-code: 202 for every valid
// address.
func (h *handlers) resendCode(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email   string `json:"email"`
		Purpose string `json:"purpose"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	fc.required("purpose", req.Purpose, 32)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.ResendCode(r.Context(), req.Email, req.Purpose); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, acceptedView{Message: acceptedMessage})
}
