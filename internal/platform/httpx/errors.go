package httpx

import (
	"fmt"
	"net/http"
)

// ErrorCode is a stable, machine-readable error identifier. Codes are part of
// the public API contract: never rename or repurpose one. Add new codes to
// docs/api/error-codes.md and api/openapi/openapi.yaml at the same time.
type ErrorCode string

// Error codes defined in Phase 1. Domain modules add their own codes in later
// phases following the same rules.
const (
	CodeInvalidRequest       ErrorCode = "invalid_request"
	CodeValidationFailed     ErrorCode = "validation_failed"
	CodeUnauthenticated      ErrorCode = "unauthenticated"
	CodeForbidden            ErrorCode = "forbidden"
	CodeNotFound             ErrorCode = "not_found"
	CodeMethodNotAllowed     ErrorCode = "method_not_allowed"
	CodeConflict             ErrorCode = "conflict"
	CodePayloadTooLarge      ErrorCode = "payload_too_large"
	CodeUnsupportedMediaType ErrorCode = "unsupported_media_type"
	CodeRateLimited          ErrorCode = "rate_limited"
	CodeInternal             ErrorCode = "internal_error"
	CodeServiceUnavailable   ErrorCode = "service_unavailable"
	CodeTimeout              ErrorCode = "timeout"
)

// Error codes added in Phase 2 (identity). A client must branch on the code,
// not only on the status: 401 invalid_credentials (a wrong password) does not
// mean the access token is invalid (401 unauthenticated).
const (
	CodeInvalidLogin          ErrorCode = "invalid_credentials"
	CodeAccountSuspended      ErrorCode = "account_suspended"
	CodeInvalidToken          ErrorCode = "invalid_token"
	CodeInvalidMFACode        ErrorCode = "invalid_mfa_code"
	CodeMFAEnrollmentRequired ErrorCode = "mfa_enrollment_required"
)

// Error codes added in Phase 3 (subscriptions and devices).
const (
	CodeSubscriptionRequired ErrorCode = "subscription_required"
	CodeDeviceLimitReached   ErrorCode = "device_limit_reached"
	CodeNoServerAvailable    ErrorCode = "no_server_available"

	// Phase 6 (payments, resellers, usage), and scratch cards (ADR-0032).
	CodePaymentProviderUnavailable ErrorCode = "payment_provider_unavailable"
	CodeInvalidCard                ErrorCode = "invalid_card"
	CodeInsufficientBalance        ErrorCode = "insufficient_balance"
	// CodeSpendLimitReached: a reseller API key, or all of the reseller's
	// keys, would spend more than allowed in 24 hours (ADR-0052).
	CodeSpendLimitReached     ErrorCode = "spend_limit_reached"
	CodeBandwidthLimitReached ErrorCode = "bandwidth_limit_reached"

	// Customer wallets (ADR-0054). CodePriceChanged: the price is no longer
	// the one the customer agreed to. CodeReferenceAlreadyUsed: a TrxID or
	// other payment reference is accepted once.
	CodeWalletLimitReached ErrorCode = "wallet_limit_reached"
	CodePriceChanged       ErrorCode = "price_changed"
	// CodeAlreadyDone: a request with an Idempotency-Key was carried out, but
	// its response was lost (ADR-0057).
	CodeAlreadyDone          ErrorCode = "already_done"
	CodeReferenceAlreadyUsed ErrorCode = "reference_already_used"

	// Scratch cards and e-mail sign-in codes (ADR-0031).
	CodeCardInUse        ErrorCode = "card_in_use"
	CodeInvalidLoginCode ErrorCode = "invalid_login_code"

	// Core-held device keys (ADR-0034): a device's complete configuration
	// cannot be shown (no active connection, or the device holds its own
	// key).
	CodeConfigUnavailable ErrorCode = "config_unavailable"
)

// Error is an API error with an HTTP status and a client-safe message. The
// optional cause is logged server-side and never serialised.
type Error struct {
	Status     int
	Code       ErrorCode
	Message    string
	Details    []FieldError
	RetryAfter string
	cause      error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap exposes the internal cause to errors.Is/As.
func (e *Error) Unwrap() error { return e.cause }

// WithCause attaches an internal cause (logged, never returned to clients).
func (e *Error) WithCause(err error) *Error {
	c := *e
	c.cause = err
	return &c
}

// NewError constructs an API error.
func NewError(status int, code ErrorCode, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// ErrInvalidRequest reports a malformed request (bad JSON, bad parameter).
func ErrInvalidRequest(message string) *Error {
	return NewError(http.StatusBadRequest, CodeInvalidRequest, message)
}

// ErrValidation reports semantically invalid input with per-field details.
func ErrValidation(details ...FieldError) *Error {
	e := NewError(http.StatusUnprocessableEntity, CodeValidationFailed, "request validation failed")
	e.Details = details
	return e
}

// ErrNotFound reports a missing resource or route.
func ErrNotFound() *Error {
	return NewError(http.StatusNotFound, CodeNotFound, "resource not found")
}

// ErrMethodNotAllowed reports an unsupported method on an existing route.
func ErrMethodNotAllowed() *Error {
	return NewError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method not allowed")
}

// ErrPayloadTooLarge reports a request body above the configured limit.
func ErrPayloadTooLarge() *Error {
	return NewError(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body too large")
}

// ErrForbidden reports an authenticated caller without permission.
func ErrForbidden() *Error {
	return NewError(http.StatusForbidden, CodeForbidden, "forbidden")
}

// ErrInternal reports an unexpected server-side failure.
func ErrInternal() *Error {
	return NewError(http.StatusInternalServerError, CodeInternal, "internal server error")
}

// ErrTimeout reports that the server did not finish within its deadline.
func ErrTimeout() *Error {
	return NewError(http.StatusServiceUnavailable, CodeTimeout, "request timed out")
}

// Expected reports whether a 5xx error is a deliberate, expected refusal
// rather than a fault: no VPN server has capacity, or online payment is
// not configured. Such responses are logged as warnings; they still count
// as 5xx in the HTTP metrics.
func (e *Error) Expected() bool {
	return e.Code == CodeNoServerAvailable || e.Code == CodePaymentProviderUnavailable
}
