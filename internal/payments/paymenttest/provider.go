// Package paymenttest is a payment provider test double. It is not a real
// integration and is only imported by tests: webhooks are signed with
// HMAC-SHA256 over "timestamp.body" with a shared secret, payments live in
// memory, and tests decide what the "provider" reports.
package paymenttest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/payments"
)

// Provider is the test double.
type Provider struct {
	name   string
	secret []byte

	mu         sync.Mutex
	payments   map[string]*payments.ProviderPayment
	refunds    map[string]int64
	refundKeys map[string]bool
	// FailCheckout, FailRefund and FailFetch make the next calls fail.
	FailCheckout bool
	FailRefund   bool
	FailFetch    bool
}

// New returns a provider named name.
func New(name string, secret []byte) *Provider {
	return &Provider{name: name, secret: secret, payments: map[string]*payments.ProviderPayment{}, refunds: map[string]int64{},
		refundKeys: map[string]bool{}}
}

// Name implements payments.Provider.
func (p *Provider) Name() string { return p.name }

// CreateCheckout implements payments.Provider.
func (p *Provider) CreateCheckout(_ context.Context, r payments.CheckoutRequest) (*payments.Checkout, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.FailCheckout {
		return nil, errors.New("paymenttest: checkout refused")
	}
	ref := "pay_" + uuid.NewString()
	p.payments[ref] = &payments.ProviderPayment{ProviderRef: ref, State: payments.StatePending, AmountMinor: r.AmountMinor, Currency: r.Currency}
	return &payments.Checkout{ProviderRef: ref, URL: "https://pay.example.test/checkout/" + ref}, nil
}

// Set changes what the provider reports for ref.
func (p *Provider) Set(ref string, state payments.State, amount int64, currency string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.payments[ref] = &payments.ProviderPayment{ProviderRef: ref, State: state, AmountMinor: amount, Currency: currency}
}

// Refunded returns the total refunded for ref.
func (p *Provider) Refunded(ref string) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refunds[ref]
}

// FetchPayment implements payments.Provider.
func (p *Provider) FetchPayment(_ context.Context, ref string) (*payments.ProviderPayment, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.FailFetch {
		return nil, errors.New("paymenttest: provider unavailable")
	}
	pp, ok := p.payments[ref]
	if !ok {
		return nil, fmt.Errorf("paymenttest: no payment %s", ref)
	}
	c := *pp
	return &c, nil
}

// Refund implements payments.Provider. A repeated idempotency key refunds
// once.
func (p *Provider) Refund(_ context.Context, r payments.RefundRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.FailRefund {
		return errors.New("paymenttest: refund refused")
	}
	if r.IdempotencyKey == "" {
		return errors.New("paymenttest: refund without an idempotency key")
	}
	if p.refundKeys[r.IdempotencyKey] {
		return nil
	}
	p.refundKeys[r.IdempotencyKey] = true
	p.refunds[r.ProviderRef] += r.AmountMinor
	return nil
}

type event struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Ref  string `json:"payment"`
}

// Tolerance is how old a signed webhook may be.
const Tolerance = 5 * time.Minute

// Webhook builds a signed webhook request body and headers.
func (p *Provider) Webhook(eventID string, typ payments.EventType, ref string, at time.Time) (http.Header, []byte) {
	body, _ := json.Marshal([]event{{ID: eventID, Type: string(typ), Ref: ref}})
	return p.Sign(body, at), body
}

// Sign returns the headers that authenticate body.
func (p *Provider) Sign(body []byte, at time.Time) http.Header {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(ts + "." + string(body)))
	h := http.Header{}
	h.Set("X-Test-Timestamp", ts)
	h.Set("X-Test-Signature", hex.EncodeToString(mac.Sum(nil)))
	return h
}

// VerifyWebhook implements payments.Provider.
func (p *Provider) VerifyWebhook(_ context.Context, h http.Header, body []byte) ([]payments.WebhookEvent, error) {
	ts, err := strconv.ParseInt(h.Get("X-Test-Timestamp"), 10, 64)
	if err != nil {
		return nil, payments.ErrInvalidSignature
	}
	if d := time.Since(time.Unix(ts, 0)); d > Tolerance || d < -Tolerance {
		return nil, payments.ErrInvalidSignature
	}
	sig, err := hex.DecodeString(h.Get("X-Test-Signature"))
	if err != nil {
		return nil, payments.ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(h.Get("X-Test-Timestamp") + "." + string(body)))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, payments.ErrInvalidSignature
	}
	var evs []event
	if err := json.Unmarshal(body, &evs); err != nil {
		return nil, payments.ErrInvalidEvent
	}
	out := make([]payments.WebhookEvent, len(evs))
	for i, e := range evs {
		out[i] = payments.WebhookEvent{ID: e.ID, Type: payments.EventType(e.Type), ProviderRef: e.Ref}
	}
	return out, nil
}
