package httpx

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
)

// MaxCursorLength bounds the opaque pagination cursor accepted from clients.
const MaxCursorLength = 512

// EncodeCursor serialises a pagination position as an opaque string.
// Cursors are not secret and not signed: tampering only changes which page
// the caller sees, and every query still applies authorization.
func EncodeCursor(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeCursor parses a cursor produced by EncodeCursor into v.
func DecodeCursor(s string, v any) *Error {
	if len(s) > MaxCursorLength {
		return ErrValidation(FieldError{Field: "cursor", Reason: "is too long"})
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, v) != nil {
		return ErrValidation(FieldError{Field: "cursor", Reason: "is not a valid cursor"})
	}
	return nil
}

// ParseLimit reads the "limit" query parameter (default def, range 1..maxLimit).
func ParseLimit(r *http.Request, def, maxLimit int) (int, *Error) {
	s := r.URL.Query().Get("limit")
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxLimit {
		return 0, ErrValidation(FieldError{Field: "limit", Reason: "must be an integer between 1 and " + strconv.Itoa(maxLimit)})
	}
	return n, nil
}
