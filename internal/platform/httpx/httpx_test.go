package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

func reqWithID() *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	return r.WithContext(reqctx.WithRequestID(r.Context(), "req-123"))
}

func TestWriteData(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := WriteData(rec, reqWithID(), http.StatusCreated, map[string]string{"id": "1"}, nil); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 201 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var env struct {
		Data map[string]string `json:"data"`
		Meta Meta              `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data["id"] != "1" || env.Meta.RequestID != "req-123" {
		t.Fatalf("envelope = %+v", env)
	}
}

func TestWriteErrorAPIError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, reqWithID(), logger.Discard(), ErrValidation(FieldError{Field: "email", Reason: "is required"}))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("code=%d", rec.Code)
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != CodeValidationFailed || env.Error.RequestID != "req-123" || len(env.Error.Details) != 1 {
		t.Fatalf("envelope = %+v", env)
	}
}

func TestWriteErrorHidesInternalDetails(t *testing.T) {
	var logs bytes.Buffer
	log := logger.New(&logs, logger.Options{})
	rec := httptest.NewRecorder()
	WriteError(rec, reqWithID(), log, errors.New("pq: relation users_secret_table does not exist"))
	if rec.Code != 500 {
		t.Fatalf("code=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "users_secret_table") {
		t.Fatalf("internal error leaked to client: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), string(CodeInternal)) {
		t.Fatalf("expected internal_error code: %s", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "users_secret_table") || !strings.Contains(logs.String(), "req-123") {
		t.Fatalf("internal error must be logged with request id: %s", logs.String())
	}
}

func TestWithCauseIsLoggedNotReturned(t *testing.T) {
	var logs bytes.Buffer
	cause := errors.New("node nl-1 unreachable")
	err := ErrInternal().WithCause(cause)
	if !errors.Is(err, cause) {
		t.Fatal("cause must be reachable via errors.Is")
	}
	rec := httptest.NewRecorder()
	WriteError(rec, reqWithID(), logger.New(&logs, logger.Options{}), err)
	if strings.Contains(rec.Body.String(), "nl-1") || !strings.Contains(logs.String(), "nl-1") {
		t.Fatalf("body=%s logs=%s", rec.Body.String(), logs.String())
	}
}

func TestDecodeJSON(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
		Age  int    `json:"age"`
	}
	tests := []struct {
		name     string
		ct       string
		body     string
		limit    int64
		wantCode ErrorCode
	}{
		{name: "ok", ct: "application/json", body: `{"name":"a","age":3}`},
		{name: "ok with charset", ct: "application/json; charset=utf-8", body: `{"name":"a"}`},
		{name: "missing content type", body: `{}`, wantCode: CodeUnsupportedMediaType},
		{name: "wrong content type", ct: "text/plain", body: `{}`, wantCode: CodeUnsupportedMediaType},
		{name: "syntax", ct: "application/json", body: `{"name":`, wantCode: CodeInvalidRequest},
		{name: "unknown field", ct: "application/json", body: `{"nme":"a"}`, wantCode: CodeValidationFailed},
		{name: "wrong type", ct: "application/json", body: `{"age":"x"}`, wantCode: CodeValidationFailed},
		{name: "empty", ct: "application/json", body: ``, wantCode: CodeInvalidRequest},
		{name: "trailing data", ct: "application/json", body: `{"name":"a"}{"name":"b"}`, wantCode: CodeInvalidRequest},
		{name: "too large", ct: "application/json", body: `{"name":"` + strings.Repeat("a", 200) + `"}`, limit: 64, wantCode: CodePayloadTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			if tt.ct != "" {
				r.Header.Set("Content-Type", tt.ct)
			}
			if tt.limit > 0 {
				r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, tt.limit)
			}
			var p payload
			err := DecodeJSON(r, &p)
			if tt.wantCode == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || err.Code != tt.wantCode {
				t.Fatalf("want %s, got %v", tt.wantCode, err)
			}
		})
	}
}
