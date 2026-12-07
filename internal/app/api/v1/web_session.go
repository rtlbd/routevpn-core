package v1

import (
	"net/http"
	"strings"
	"time"
)

// Web clients keep the refresh token out of JavaScript (ADR-0029). A request
// that sends TokenTransportHeader: cookie to login, MFA verification or
// refresh receives the refresh token in an HttpOnly cookie scoped to
// /api/v1/auth, and an empty refresh_token in the body. Refresh then reads
// the cookie when the body carries no token. The header is a custom header,
// so a cross-site form cannot send it, and the cookie is SameSite=Strict:
// both stop a cross-site request from minting tokens. Clients that do not
// send the header (the Android app) are unaffected.
const (
	TokenTransportHeader = "X-Token-Transport" //nolint:gosec // a header name, not a credential
	tokenTransportCookie = "cookie"

	// The __Secure- prefix makes browsers refuse the cookie unless it is
	// Secure and set over HTTPS. Development stacks over plain HTTP use the
	// unprefixed name.
	refreshCookieSecure   = "__Secure-routevpn_refresh"
	refreshCookieInsecure = "routevpn_refresh"
	refreshCookiePath     = "/api/v1/auth"
)

func wantsCookieTransport(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(TokenTransportHeader)), tokenTransportCookie)
}

func (h *handlers) refreshCookieName() string {
	if h.WebCookieInsecure {
		return refreshCookieInsecure
	}
	return refreshCookieSecure
}

// setRefreshCookie moves the refresh token from v into a cookie.
func (h *handlers) setRefreshCookie(w http.ResponseWriter, v *tokenView) {
	maxAge := int(time.Until(v.RefreshTokenExpiresAt).Seconds())
	if h.Now != nil {
		maxAge = int(v.RefreshTokenExpiresAt.Sub(h.Now()).Seconds())
	}
	if maxAge < 1 {
		maxAge = 1
	}
	//nolint:gosec // HttpOnly and SameSite=Strict always; Secure except on the plain-HTTP development stack (WebCookieInsecure)
	http.SetCookie(w, &http.Cookie{
		Name:     h.refreshCookieName(),
		Value:    v.RefreshToken,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		Secure:   !h.WebCookieInsecure,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	v.RefreshToken = ""
}

func (h *handlers) clearRefreshCookie(w http.ResponseWriter) {
	//nolint:gosec // clears the cookie set above, with the same attributes
	http.SetCookie(w, &http.Cookie{
		Name:     h.refreshCookieName(),
		Value:    "",
		Path:     refreshCookiePath,
		MaxAge:   -1,
		Secure:   !h.WebCookieInsecure,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (h *handlers) refreshCookieValue(r *http.Request) string {
	c, err := r.Cookie(h.refreshCookieName())
	if err != nil {
		return ""
	}
	return c.Value
}

// writeTokens writes a token pair, moving the refresh token into a cookie
// for web clients.
func (h *handlers) writeTokens(w http.ResponseWriter, r *http.Request, v tokenView) error {
	if wantsCookieTransport(r) {
		h.setRefreshCookie(w, &v)
	}
	return writeData(w, r, http.StatusOK, v)
}
