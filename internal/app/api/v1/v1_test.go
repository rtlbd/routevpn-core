package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

func TestAPIErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   httpx.ErrorCode
	}{
		{auth.ErrInvalidCredentials, 401, httpx.CodeInvalidLogin},
		{auth.ErrInvalidAccessToken, 401, httpx.CodeUnauthenticated},
		{auth.ErrAccountSuspended, 403, httpx.CodeAccountSuspended},
		{auth.ErrInvalidToken, 400, httpx.CodeInvalidToken},
		{auth.ErrInvalidRefreshToken, 400, httpx.CodeInvalidToken},
		{auth.ErrInvalidMFAToken, 400, httpx.CodeInvalidToken},
		{auth.ErrInvalidMFACode, 401, httpx.CodeInvalidMFACode},
		{auth.ErrMFAAlreadyEnabled, 409, httpx.CodeConflict},
		{auth.ErrMFANotEnabled, 409, httpx.CodeConflict},
		{auth.ErrMFANotPending, 409, httpx.CodeConflict},
		{auth.ErrSamePassword, 422, httpx.CodeValidationFailed},
		{auth.ErrSessionNotFound, 404, httpx.CodeNotFound},
		{auth.ErrPasskeySignIn, 401, httpx.CodeInvalidLogin},
		{auth.ErrInvalidCardCode, 401, httpx.CodeInvalidLogin},
		{auth.ErrInvalidCeremony, 400, httpx.CodeInvalidToken},
		{auth.ErrInvalidPasskey, 422, httpx.CodeValidationFailed},
		{auth.ErrPasskeyNotFound, 404, httpx.CodeNotFound},
		{auth.ErrPasskeyExists, 409, httpx.CodeConflict},
		{auth.ErrPasskeyLimit, 409, httpx.CodeConflict},
		{auth.ErrPasswordNotSet, 409, httpx.CodeConflict},
		{auth.ErrPasskeyEmailNotVerified, 409, httpx.CodeConflict},
		{auth.ErrUnavailable, 503, httpx.CodeServiceUnavailable},
		{&auth.RateLimitError{RetryAfter: 1500 * time.Millisecond}, 429, httpx.CodeRateLimited},
		{auth.ErrForbidden, 403, httpx.CodeForbidden},
		{auth.ErrSelfAction, 403, httpx.CodeForbidden},
		{users.ErrForbidden, 403, httpx.CodeForbidden},
		{users.ErrSelfAction, 403, httpx.CodeForbidden},
		{admin.ErrForbidden, 403, httpx.CodeForbidden},
		{admin.ErrEscalation, 403, httpx.CodeForbidden},
		{admin.ErrSelfAction, 403, httpx.CodeForbidden},
		{users.ErrNotFound, 404, httpx.CodeNotFound},
		{admin.ErrRoleNotFound, 404, httpx.CodeNotFound},
		{users.ErrEmailTaken, 409, httpx.CodeConflict},
		{users.ErrInvalidState, 409, httpx.CodeConflict},
		{users.ErrInvalidEmail, 422, httpx.CodeValidationFailed},
		{admin.ErrRoleExists, 409, httpx.CodeConflict},
		{admin.ErrSystemRole, 409, httpx.CodeConflict},
		{admin.ErrRoleInUse, 409, httpx.CodeConflict},
		{fmt.Errorf("%w: %q", admin.ErrUnknownPermission, "x:y"), 422, httpx.CodeValidationFailed},
		{admin.ErrUnknownRole, 422, httpx.CodeValidationFailed},
		{admin.ErrInvalidRole, 422, httpx.CodeValidationFailed},
		{&users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "bad"}}}, 422, httpx.CodeValidationFailed},
		{fmt.Errorf("wrapped: %w", users.ErrNotFound), 404, httpx.CodeNotFound},
		{plans.ErrNotFound, 404, httpx.CodeNotFound},
		{plans.ErrCodeTaken, 409, httpx.CodeConflict},
		{plans.ErrForbidden, 403, httpx.CodeForbidden},
		{subscriptions.ErrNotFound, 404, httpx.CodeNotFound},
		{subscriptions.ErrHasCurrent, 409, httpx.CodeConflict},
		{subscriptions.ErrInvalidState, 409, httpx.CodeConflict},
		{subscriptions.ErrPlanArchived, 409, httpx.CodeConflict},
		{subscriptions.ErrAccountNotEligible, 409, httpx.CodeConflict},
		{subscriptions.ErrForbidden, 403, httpx.CodeForbidden},
		{devices.ErrNotFound, 404, httpx.CodeNotFound},
		{devices.ErrSubscriptionRequired, 403, httpx.CodeSubscriptionRequired},
		{&devices.LimitError{Limit: 3}, 409, httpx.CodeDeviceLimitReached},
		{devices.ErrKeyInUse, 409, httpx.CodeConflict},
		{devices.ErrRevoked, 409, httpx.CodeConflict},
		{devices.ErrForbidden, 403, httpx.CodeForbidden},
		{nodes.ErrDecommissioned, 409, httpx.CodeConflict},
		{nodes.ErrStillEnabled, 409, httpx.CodeConflict},
		{fmt.Errorf("tx: %w", nodes.ErrDecommissioned), 409, httpx.CodeConflict},
		{fmt.Errorf("%w: valkey down", ratelimit.ErrUnavailable), 503, httpx.CodeServiceUnavailable},
		{&ratelimit.ExceededError{}, 429, httpx.CodeRateLimited},
		{fmt.Errorf("vpn: profile limit per device: %w", &ratelimit.ExceededError{}), 429, httpx.CodeRateLimited},
		// A device without a fleet profile answers like an unknown one.
		{vpn.ErrProfileUnavailable, 404, httpx.CodeNotFound},
		{vpn.ErrFleetFull, 404, httpx.CodeNotFound},
		{vpn.ErrInvalidScope, 422, httpx.CodeValidationFailed},
	}
	for _, tc := range cases {
		var he *httpx.Error
		if !errors.As(apiError(tc.err), &he) || he.Status != tc.status || he.Code != tc.code {
			t.Errorf("%v → %+v, want %d %s", tc.err, he, tc.status, tc.code)
		}
	}
	var he *httpx.Error
	errors.As(apiError(&auth.RateLimitError{RetryAfter: 1500 * time.Millisecond}), &he)
	if he.RetryAfter != "2" {
		t.Errorf("Retry-After must round up: %q", he.RetryAfter)
	}
	errors.As(apiError(&auth.RateLimitError{}), &he)
	if he.RetryAfter != "1" {
		t.Errorf("Retry-After must be at least 1: %q", he.RetryAfter)
	}
	// Role validation names the offending field without internal detail.
	errors.As(apiError(admin.ValidateRole("Bad Name", "", nil)), &he)
	if he.Status != 422 || len(he.Details) != 1 || he.Details[0].Field != "name" || strings.Contains(he.Details[0].Reason, "admin:") {
		t.Errorf("role name error: %+v", he)
	}
	if !errors.Is(admin.ValidateRole("Bad Name", "", nil), admin.ErrInvalidRole) {
		t.Error("role validation errors must still match ErrInvalidRole")
	}
	// The database cannot be reached (a failover): 503 with Retry-After. An
	// error on an open connection is not: the outcome of a write is unknown.
	_, connErr := pgconn.Connect(context.Background(), "postgres://u@127.0.0.1:1/x?connect_timeout=2")
	if he = nil; !errors.As(apiError(fmt.Errorf("auth: load principal: %w", connErr)), &he) ||
		he.Status != 503 || he.Code != httpx.CodeServiceUnavailable || he.RetryAfter != "5" {
		t.Errorf("unreachable database → %+v", he)
	}
	if he = nil; !errors.As(apiError(&pgconn.PgError{Code: "57P03"}), &he) || he.Status != 503 {
		t.Errorf("cannot_connect_now → %+v", he)
	}
	if he = nil; errors.As(apiError(fmt.Errorf("query: %w", io.ErrUnexpectedEOF)), &he) {
		t.Errorf("a broken open connection must stay an internal error: %+v", he)
	}
	// Unknown errors are left for WriteError to turn into internal_error.
	plain := errors.New("db exploded")
	if got := apiError(plain); !errors.Is(got, plain) || got.Error() != plain.Error() {
		t.Error("unknown errors must pass through unchanged")
	}
}

func TestBearerToken(t *testing.T) {
	for h, want := range map[string]string{"Bearer abc": "abc", "bearer abc": "abc", "BEARER  abc ": "abc"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", h)
		if got, ok := bearerToken(r); !ok || got != want {
			t.Errorf("%q → %q %v", h, got, ok)
		}
	}
	for _, h := range []string{"", "Bearer", "Bearer ", "Basic abc", "abc"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", h)
		if _, ok := bearerToken(r); ok {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestOptString(t *testing.T) {
	var v struct {
		A optString `json:"a"`
		B optString `json:"b"`
		C optString `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"a":null,"b":"x"}`), &v); err != nil {
		t.Fatal(err)
	}
	if !v.A.Set || !v.A.Null || !v.B.Set || v.B.Null || v.B.Value != "x" || v.C.Set {
		t.Fatalf("%+v", v)
	}
	if err := json.Unmarshal([]byte(`{"a":1}`), &v); err == nil {
		t.Fatal("number accepted as string")
	}
}

// RequireMFA admits a two-factor account and a passkey session (ADR-0043),
// and refuses a password session of an account without two-factor
// authentication.
func TestRequireMFAAdmitsPasskeySessions(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	h := RequireMFA(logger.Discard())(ok)
	for _, tc := range []struct {
		p    authctx.Principal
		want int
	}{
		{authctx.Principal{}, 403},
		{authctx.Principal{MFAEnabled: true}, 204},
		{authctx.Principal{PasskeySession: true}, 204},
		{authctx.Principal{MFAEnabled: true, PasskeySession: true}, 204},
	} {
		p := tc.p
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil).WithContext(authctx.With(context.Background(), &p)))
		if rec.Code != tc.want {
			t.Fatalf("%+v: %d, want %d", tc.p, rec.Code, tc.want)
		}
		if tc.want == 403 && !strings.Contains(rec.Body.String(), "mfa_enrollment_required") {
			t.Fatalf("refusal: %s", rec.Body.String())
		}
	}
}

func TestRequireMFAAndPermissionWithoutPrincipal(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	for _, h := range []http.Handler{RequireMFA(logger.Discard())(ok), RequirePermission(admin.PermUsersRead, logger.Discard())(ok)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != 401 {
			t.Fatalf("no principal: %d", rec.Code)
		}
	}
}
