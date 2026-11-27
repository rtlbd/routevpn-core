// Package httpx defines the REST response envelope, the error code catalogue
// and helpers for writing responses. Conventions are documented in
// docs/api/api-conventions.md and docs/api/error-codes.md; keep them in sync.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// Envelope is the success response body: {"data": ..., "meta": {...}}.
type Envelope struct {
	Data any   `json:"data"`
	Meta *Meta `json:"meta,omitempty"`
}

// Meta carries response metadata such as pagination.
type Meta struct {
	RequestID  string      `json:"request_id,omitempty"`
	Pagination *Pagination `json:"pagination,omitempty"`
}

// Pagination describes a cursor-paginated collection.
type Pagination struct {
	NextCursor string `json:"next_cursor,omitempty"`
	Limit      int    `json:"limit"`
}

// ErrorEnvelope is the error response body: {"error": {...}}.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody is the machine-readable error payload.
type ErrorBody struct {
	Code      ErrorCode    `json:"code"`
	Message   string       `json:"message"`
	RequestID string       `json:"request_id,omitempty"`
	Details   []FieldError `json:"details,omitempty"`
}

// FieldError describes a validation failure on one input field.
type FieldError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// WriteJSON writes v as JSON with the given status. Encoding errors are
// returned for the caller to log; headers are already sent at that point.
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// WriteData writes a success envelope.
func WriteData(w http.ResponseWriter, r *http.Request, status int, data any, meta *Meta) error {
	if meta == nil {
		meta = &Meta{}
	}
	meta.RequestID = reqctx.RequestID(r.Context())
	return WriteJSON(w, status, Envelope{Data: data, Meta: meta})
}

// WriteError writes an error envelope. *Error values are rendered as given;
// any other error becomes a generic internal_error so that internal details
// never reach the client, and is logged with full detail.
func WriteError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		log.ErrorContext(r.Context(), "unhandled error",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.String("error", err.Error()))
		apiErr = ErrInternal()
	} else if apiErr.Status >= 500 {
		attrs := []any{slog.String("code", string(apiErr.Code)), slog.String("path", r.URL.Path)}
		if apiErr.cause != nil {
			attrs = append(attrs, slog.String("error", apiErr.cause.Error()))
		}
		if apiErr.Expected() {
			// A deliberate refusal (no capacity, feature not configured),
			// not a fault: logged as a warning, here and in the access log.
			if h, ok := r.Context().Value(logHintKey{}).(*LogHint); ok {
				h.Expected = true
			}
			log.WarnContext(r.Context(), "service unavailable", attrs...)
		} else {
			log.ErrorContext(r.Context(), "server error", attrs...)
		}
	}
	if apiErr.Status == http.StatusServiceUnavailable || apiErr.Status == http.StatusTooManyRequests {
		if apiErr.RetryAfter != "" {
			w.Header().Set("Retry-After", apiErr.RetryAfter)
		}
	}
	body := ErrorEnvelope{Error: ErrorBody{
		Code:      apiErr.Code,
		Message:   apiErr.Message,
		RequestID: reqctx.RequestID(r.Context()),
		Details:   apiErr.Details,
	}}
	if encErr := WriteJSON(w, apiErr.Status, body); encErr != nil {
		log.WarnContext(r.Context(), "failed to write error response", slog.String("error", encErr.Error()))
	}
}

// LogHint lets WriteError tell the access log that a 5xx response was an
// expected refusal (see Error.Expected).
type LogHint struct{ Expected bool }

type logHintKey struct{}

// WithLogHint returns a context carrying a fresh LogHint.
func WithLogHint(ctx context.Context) (context.Context, *LogHint) {
	h := &LogHint{}
	return context.WithValue(ctx, logHintKey{}, h), h
}
