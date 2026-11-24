package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

// DecodeJSON strictly decodes a single JSON object from the request body into
// dst: the Content-Type must be application/json, unknown fields are
// rejected, trailing data is rejected and the body size limit (enforced by
// the BodyLimit middleware) is reported as payload_too_large.
func DecodeJSON(r *http.Request, dst any) *Error {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "Content-Type must be application/json")
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || mt != "application/json" {
		return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "Content-Type must be application/json")
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return ErrPayloadTooLarge()
		}
		return ErrInvalidRequest("request body must contain a single JSON object")
	}
	return nil
}

func decodeError(err error) *Error {
	var (
		syntaxErr *json.SyntaxError
		typeErr   *json.UnmarshalTypeError
		tooLarge  *http.MaxBytesError
	)
	switch {
	case errors.As(err, &tooLarge):
		return ErrPayloadTooLarge()
	case errors.As(err, &syntaxErr):
		return ErrInvalidRequest(fmt.Sprintf("malformed JSON at offset %d", syntaxErr.Offset))
	case errors.Is(err, io.ErrUnexpectedEOF):
		return ErrInvalidRequest("malformed JSON")
	case errors.As(err, &typeErr):
		field := typeErr.Field
		if field == "" {
			field = "(root)"
		}
		return ErrValidation(FieldError{Field: field, Reason: "has the wrong type"})
	case errors.Is(err, io.EOF):
		return ErrInvalidRequest("request body must not be empty")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
		return ErrValidation(FieldError{Field: name, Reason: "is not a recognised field"})
	default:
		return ErrInvalidRequest("invalid request body")
	}
}
