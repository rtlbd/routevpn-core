package v1

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/reseller"
)

// Authenticator turns an access token into a principal.
type Authenticator interface {
	Authenticate(ctx context.Context, accessToken string) (*authctx.Principal, error)
}

// KeyAuthenticator turns a reseller API key into a principal (ADR-0052).
type KeyAuthenticator interface {
	AuthenticateKey(ctx context.Context, key string) (*authctx.Principal, error)
}

// bearerToken extracts the token of an "Authorization: Bearer" header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	scheme, tok, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok = strings.TrimSpace(tok)
	return tok, tok != ""
}

// RequireAuth authenticates the request or answers 401. The token is checked
// against the database on every request (session, account status and
// permissions), so revocation and suspension take effect immediately.
func RequireAuth(a Authenticator, log *slog.Logger) func(http.Handler) http.Handler {
	return requireBearer(a.Authenticate, log)
}

// RequireAuthOrKey is RequireAuth for the reseller endpoints, which also
// accept a reseller API key. What a key may do there is decided per route
// (requireKeyScope), by default nothing. Everywhere else a key is just a
// malformed access token.
func RequireAuthOrKey(a Authenticator, k KeyAuthenticator, log *slog.Logger) func(http.Handler) http.Handler {
	return requireBearer(func(ctx context.Context, tok string) (*authctx.Principal, error) {
		if reseller.IsAPIKey(tok) {
			return k.AuthenticateKey(ctx, tok)
		}
		return a.Authenticate(ctx, tok)
	}, log)
}

func requireBearer(authenticate func(context.Context, string) (*authctx.Principal, error), log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, ok := bearerToken(r)
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer realm="routevpn"`)
				httpx.WriteError(w, r, log, errUnauthenticated())
				return
			}
			p, err := authenticate(r.Context(), tok)
			if err != nil {
				mapped := apiError(err)
				var he *httpx.Error
				if errors.As(mapped, &he) && he.Code == httpx.CodeUnauthenticated {
					w.Header().Set("WWW-Authenticate", `Bearer realm="routevpn", error="invalid_token"`)
				}
				httpx.WriteError(w, r, log, mapped)
				return
			}
			next.ServeHTTP(w, r.WithContext(authctx.With(r.Context(), p)))
		})
	}
}

// requireKeyScope admits a session, and an API key that has scope. With no
// scope the endpoint is for sessions only. The reseller service checks the
// scope again.
func requireKeyScope(scope string, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := authctx.From(r.Context())
			switch {
			case !ok:
				httpx.WriteError(w, r, log, errUnauthenticated())
			case p.APIKey != nil && scope == "":
				httpx.WriteError(w, r, log, forbidden("API keys cannot use this endpoint; sign in to the dashboard"))
			case !p.KeyAllows(scope):
				httpx.WriteError(w, r, log, forbidden("the API key may not do this; it needs the permission "+scope))
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

// RequireMFA admits only principals with a two-factor session (the staff
// endpoints under /admin; not the reseller endpoints, ADR-0046): an account
// with two-factor authentication enabled (every session of it passed the
// second factor at login or is the session that enrolled it), or a session
// started with a passkey, whose user verification is the second factor
// (ADR-0043). A password session of an
// account without an authenticator app is refused.
func RequireMFA(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := authctx.From(r.Context())
			if !ok {
				httpx.WriteError(w, r, log, errUnauthenticated())
				return
			}
			if !p.StrongSession() {
				httpx.WriteError(w, r, log, httpx.NewError(http.StatusForbidden, httpx.CodeMFAEnrollmentRequired,
					"enable two-factor authentication to use administrative endpoints"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequirePermission admits only principals holding perm. Services check
// permissions again (defence in depth); this check makes every admin route
// declare its permission explicitly.
func RequirePermission(perm authctx.Permission, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := authctx.From(r.Context())
			if !ok {
				httpx.WriteError(w, r, log, errUnauthenticated())
				return
			}
			if !p.Has(perm) {
				httpx.WriteError(w, r, log, httpx.ErrForbidden())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
