package v1

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/reseller"
)

// Reseller API keys (ADR-0052). The reseller's own endpoints need a
// session: no API key can read, make or revoke keys (resellerRoutes).

type resellerKeyView struct {
	ID              uuid.UUID      `json:"id"`
	Name            string         `json:"name"`
	Hint            string         `json:"hint"`
	Scopes          []string       `json:"scopes"`
	DailyLimitMinor *int64         `json:"daily_limit_minor"`
	Spent24hMinor   int64          `json:"spent_24h_minor"`
	AllowedIPs      []netip.Prefix `json:"allowed_ips"`
	CreatedAt       time.Time      `json:"created_at"`
	LastUsedAt      *time.Time     `json:"last_used_at"`
	LastUsedIP      *netip.Addr    `json:"last_used_ip"`
	RevokedAt       *time.Time     `json:"revoked_at"`
}

func newResellerKeyView(k *reseller.APIKey) resellerKeyView {
	v := resellerKeyView{ID: k.ID, Name: k.Name, Hint: k.Hint, Scopes: k.Scopes, DailyLimitMinor: k.LimitMinor, Spent24hMinor: k.SpentMinor,
		AllowedIPs: k.AllowedIPs, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt, LastUsedIP: k.LastUsedIP, RevokedAt: k.RevokedAt}
	if v.Scopes == nil {
		v.Scopes = []string{}
	}
	if v.AllowedIPs == nil {
		v.AllowedIPs = []netip.Prefix{}
	}
	return v
}

type resellerAPIView struct {
	Enabled bool `json:"enabled"`
	// BaseURL is what a program puts before a path of the reference. Null
	// without PUBLIC_URL: the dashboard then shows its own address.
	BaseURL         *string           `json:"base_url"`
	DailyLimitMinor *int64            `json:"daily_limit_minor"`
	Spent24hMinor   int64             `json:"spent_24h_minor"`
	Currency        string            `json:"currency"`
	MaxKeys         int               `json:"max_keys"`
	Keys            []resellerKeyView `json:"keys"`
}

func (h *handlers) resellerAPIView(a *reseller.APIAccess) resellerAPIView {
	v := resellerAPIView{Enabled: a.Enabled, DailyLimitMinor: a.LimitMinor, Spent24hMinor: a.SpentMinor, Currency: a.Currency,
		MaxKeys: reseller.MaxAPIKeys, Keys: make([]resellerKeyView, len(a.Keys))}
	if u := h.NodeSetup.PublicURL; u != "" {
		u += "/api/v1"
		v.BaseURL = &u
	}
	for i, k := range a.Keys {
		v.Keys[i] = newResellerKeyView(k)
	}
	return v
}

// resellerAPIAccess is GET /api/v1/reseller/api-keys.
func (h *handlers) resellerAPIAccess(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	a, err := h.Reseller.APIAccess(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, h.resellerAPIView(a))
}

// resellerCreateKey is POST /api/v1/reseller/api-keys. The answer holds the
// key, so it is not idempotent-cached and must not be cached by a client.
func (h *handlers) resellerCreateKey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	// The password and the codes are only passed to the service; they are
	// never logged or returned.
	var req struct {
		Name            string   `json:"name"`
		Scopes          []string `json:"scopes"`
		DailyLimitMinor *int64   `json:"daily_limit_minor"`
		AllowedIPs      []string `json:"allowed_ips"`
		Password        string   `json:"password"`
		Code            string   `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	re, err := passkeyReauthRequest{Password: req.Password, Code: req.Code}.validate()
	if err != nil {
		return err
	}
	key, k, err := h.Reseller.CreateAPIKey(r.Context(), p, reseller.NewAPIKey{Name: req.Name, Scopes: req.Scopes,
		LimitMinor: req.DailyLimitMinor, AllowedIPs: req.AllowedIPs}, re)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return writeData(w, r, http.StatusCreated, map[string]any{"key": key, "api_key": newResellerKeyView(k)})
}

// resellerRevokeKey is POST /api/v1/reseller/api-keys/{keyID}/revoke.
func (h *handlers) resellerRevokeKey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "keyID", "key ID")
	if err != nil {
		return err
	}
	k, err := h.Reseller.RevokeAPIKey(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerKeyView(k))
}

// adminResellerAPI is GET /api/v1/admin/resellers/{resellerID}/api.
func (h *handlers) adminResellerAPI(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	a, err := h.Reseller.AdminAPIAccess(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, h.resellerAPIView(a))
}

// adminSetResellerAPI is PUT /api/v1/admin/resellers/{resellerID}/api.
func (h *handlers) adminSetResellerAPI(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	var req struct {
		Enabled         *bool  `json:"enabled"`
		DailyLimitMinor *int64 `json:"daily_limit_minor"`
		Reason          string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Enabled == nil {
		return validation("enabled", "is required")
	}
	a, err := h.Reseller.SetAPIAccess(r.Context(), p, id, *req.Enabled, req.DailyLimitMinor, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, h.resellerAPIView(a))
}

// adminRevokeResellerKey is POST
// /api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke.
func (h *handlers) adminRevokeResellerKey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "resellerID", "reseller ID")
	if err != nil {
		return err
	}
	keyID, err := uuidParam(r, "keyID", "key ID")
	if err != nil {
		return err
	}
	k, err := h.Reseller.AdminRevokeAPIKey(r.Context(), p, id, keyID)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newResellerKeyView(k))
}

// requireIdempotencyKey refuses a request made with an API key without an
// Idempotency-Key: a program retries on its own, and a repeated sale would
// be paid twice.
func requireIdempotencyKey(fc *fieldCheck, r *http.Request, viaKey bool) {
	if viaKey && r.Header.Get(idempotency.HeaderKey) == "" {
		*fc = append(*fc, httpxField(idempotency.HeaderKey, "is required with an API key"))
	}
}
