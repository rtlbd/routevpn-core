package payments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"

	"github.com/google/uuid"
)

// Provider is a payment provider adapter. No real provider is integrated
// yet (ADR-0020): the Registry is empty in production, customer checkout
// answers payment_provider_unavailable, and administrators record payments
// received by other means (manual payments). Tests use a test double.
//
// An adapter must:
//   - verify webhook authenticity (signature, timestamp tolerance) in
//     VerifyWebhook and return ErrInvalidSignature otherwise;
//   - report the payment's state from the provider's API in FetchPayment
//     (the Core never trusts a webhook body alone, and never the client);
//   - be safe to call concurrently.
type Provider interface {
	// Name is the provider's identifier in URLs and records
	// (^[a-z][a-z0-9_]{1,31}$, not "manual" or "wallet").
	Name() string
	// CreateCheckout starts a payment and returns where the customer pays.
	CreateCheckout(ctx context.Context, r CheckoutRequest) (*Checkout, error)
	// VerifyWebhook authenticates a webhook request and returns its events.
	VerifyWebhook(ctx context.Context, header http.Header, body []byte) ([]WebhookEvent, error)
	// FetchPayment reads the payment's current state from the provider.
	FetchPayment(ctx context.Context, providerRef string) (*ProviderPayment, error)
	// Refund returns money received for a payment to the customer. It must
	// honour IdempotencyKey: a repeated request with the same key refunds
	// once.
	Refund(ctx context.Context, r RefundRequest) error
}

// RefundRequest describes a refund.
type RefundRequest struct {
	ProviderRef string
	AmountMinor int64
	Currency    string
	// IdempotencyKey identifies the refund (the provider's idempotency key).
	IdempotencyKey string
}

// CheckoutRequest describes the payment to start.
type CheckoutRequest struct {
	// PaymentID is the Core's payment ID (the provider's metadata/idempotency key).
	PaymentID   uuid.UUID
	AmountMinor int64
	Currency    string
	Description string
}

// Checkout is a started payment.
type Checkout struct {
	// ProviderRef identifies the payment at the provider.
	ProviderRef string
	// URL is where the customer completes the payment.
	URL string
}

// EventType is a normalised webhook event type.
type EventType string

// Event types.
const (
	EventSucceeded EventType = "payment.succeeded"
	EventFailed    EventType = "payment.failed"
)

// WebhookEvent is one verified provider event.
type WebhookEvent struct {
	// ID is the provider's event ID (deduplication).
	ID          string
	Type        EventType
	ProviderRef string
}

// State of a payment at the provider.
type State string

// States.
const (
	StatePending   State = "pending"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
)

// ProviderPayment is a payment as the provider reports it.
type ProviderPayment struct {
	ProviderRef string
	State       State
	AmountMinor int64
	Currency    string
}

// ErrInvalidSignature rejects a webhook that is not authentic.
var ErrInvalidSignature = errors.New("payments: invalid webhook signature")

// Provider names of payments that no adapter takes; the Registry refuses
// them.
const (
	// ProviderManual: recorded by administrators.
	ProviderManual = "manual"
	// ProviderWallet: paid with the customer's prepaid balance (ADR-0054).
	ProviderWallet = "wallet"
)

var providerName = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

// Registry holds the configured providers (read-only after start).
type Registry struct {
	providers map[string]Provider
}

// NewRegistry returns a registry of the given providers.
func NewRegistry(ps ...Provider) (*Registry, error) {
	r := &Registry{providers: map[string]Provider{}}
	for _, p := range ps {
		n := p.Name()
		if !providerName.MatchString(n) || n == ProviderManual || n == ProviderWallet {
			return nil, fmt.Errorf("payments: invalid provider name %q", n)
		}
		if _, dup := r.providers[n]; dup {
			return nil, fmt.Errorf("payments: duplicate provider %q", n)
		}
		r.providers[n] = p
	}
	return r, nil
}

// Get returns the named provider.
func (r *Registry) Get(name string) (Provider, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.providers[name]
	return p, ok
}

// Names lists the configured providers, sorted.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.providers))
	for n := range r.providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
