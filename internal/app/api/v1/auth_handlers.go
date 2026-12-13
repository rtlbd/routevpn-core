package v1

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Input limits applied before any service call. Passwords are bounded again
// by the password policy; these limits only stop absurd inputs early.
const (
	maxEmailLength    = 320
	maxPasswordBytes  = 1024
	maxTokenLength    = 128
	maxCodeLength     = 32
	maxReasonLength   = 500
	maxRoleListLength = 50
)

// fieldCheck accumulates validation failures.
type fieldCheck []httpx.FieldError

func (c *fieldCheck) required(field, v string, maxBytes int) {
	switch {
	case strings.TrimSpace(v) == "":
		*c = append(*c, httpx.FieldError{Field: field, Reason: "is required"})
	case len(v) > maxBytes || !utf8.ValidString(v):
		*c = append(*c, httpx.FieldError{Field: field, Reason: "is too long or not valid UTF-8"})
	}
}

func (c *fieldCheck) optional(field, v string, maxBytes int) {
	if len(v) > maxBytes || !utf8.ValidString(v) {
		*c = append(*c, httpx.FieldError{Field: field, Reason: "is too long or not valid UTF-8"})
	}
}

func (c fieldCheck) err() error {
	if len(c) == 0 {
		return nil
	}
	return httpx.ErrValidation(c...)
}

func decode(r *http.Request, dst any) error {
	if e := httpx.DecodeJSON(r, dst); e != nil {
		return e
	}
	return nil
}

func principal(r *http.Request) (*authctx.Principal, error) {
	p, ok := authctx.From(r.Context())
	if !ok {
		return nil, errUnauthenticated()
	}
	return p, nil
}

func writeData(w http.ResponseWriter, r *http.Request, status int, v any) error {
	return httpx.WriteData(w, r, status, v, nil)
}

func noContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func uuidParam(r *http.Request, name, field string) (uuid.UUID, error) {
	raw := chiURLParam(r, name)
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		return uuid.Nil, httpx.ErrInvalidRequest(field + " must be a UUID")
	}
	return id, nil
}

const acceptedMessage = "If the request can be processed, an e-mail is on its way. Check your inbox."

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (c credentialsRequest) validate() error {
	var fc fieldCheck
	fc.required("email", c.Email, maxEmailLength)
	fc.required("password", c.Password, maxPasswordBytes)
	return fc.err()
}

func (h *handlers) register(w http.ResponseWriter, r *http.Request) error {
	var req credentialsRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := req.validate(); err != nil {
		return err
	}
	if _, err := users.NormalizeEmail(req.Email); err != nil {
		return validation("email", "must be a valid e-mail address")
	}
	if err := h.Auth.Register(r.Context(), req.Email, req.Password); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, acceptedView{Message: acceptedMessage})
}

func (h *handlers) login(w http.ResponseWriter, r *http.Request) error {
	var req credentialsRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := req.validate(); err != nil {
		return err
	}
	res, err := h.Auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		return err
	}
	v := loginView{MFARequired: res.MFARequired}
	if res.MFARequired {
		v.MFA = &mfaChallengeView{Token: res.MFAToken, ExpiresAt: res.MFAExpiresAt.UTC()}
	} else {
		t := newTokenView(res.Tokens, h.Now())
		if wantsCookieTransport(r) {
			h.setRefreshCookie(w, &t)
		}
		v.Tokens = &t
	}
	return writeData(w, r, http.StatusOK, v)
}

func (h *handlers) verifyMFA(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("mfa_token", req.MFAToken, maxTokenLength)
	fc.required("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	pair, err := h.Auth.VerifyMFA(r.Context(), req.MFAToken, req.Code)
	if err != nil {
		return err
	}
	return h.writeTokens(w, r, newTokenView(pair, h.Now()))
}

func (h *handlers) refresh(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	web := wantsCookieTransport(r)
	// A web client may send no body at all: its token is in the cookie.
	if !web || (r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0) {
		if err := decode(r, &req); err != nil {
			return err
		}
	}
	if web && req.RefreshToken == "" {
		req.RefreshToken = h.refreshCookieValue(r)
	}
	var fc fieldCheck
	fc.required("refresh_token", req.RefreshToken, maxTokenLength)
	if err := fc.err(); err != nil {
		return err
	}
	refresh := h.Auth.Refresh
	if web {
		refresh = h.Auth.RefreshCookie
	}
	pair, err := refresh(r.Context(), req.RefreshToken)
	if err != nil {
		if web {
			h.clearRefreshCookie(w)
		}
		return err
	}
	return h.writeTokens(w, r, newTokenView(pair, h.Now()))
}

func (h *handlers) logout(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	if err := h.Auth.Logout(r.Context(), p); err != nil {
		return err
	}
	if wantsCookieTransport(r) {
		h.clearRefreshCookie(w)
	}
	return noContent(w)
}

type tokenRequest struct {
	Token string `json:"token"`
}

func (h *handlers) verifyEmail(w http.ResponseWriter, r *http.Request) error {
	var req tokenRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("token", req.Token, maxTokenLength)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.VerifyEmail(r.Context(), req.Token); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) resendVerification(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	if err := h.Auth.ResendVerification(r.Context(), p); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, acceptedView{Message: acceptedMessage})
}

func (h *handlers) forgotPassword(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email string `json:"email"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.ForgotPassword(r.Context(), req.Email); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, acceptedView{Message: acceptedMessage})
}

// identify is POST /api/v1/auth/identify: whether an address has an
// account, for the mobile app's two-step sign-in.
func (h *handlers) identify(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email string `json:"email"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	if err := fc.err(); err != nil {
		return err
	}
	id, err := h.Auth.Identify(r.Context(), req.Email)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, identityView{Exists: id.Exists, EmailVerified: id.EmailVerified})
}

type identityView struct {
	Exists        bool `json:"exists"`
	EmailVerified bool `json:"email_verified"`
}

func (h *handlers) resetPassword(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("token", req.Token, maxTokenLength)
	fc.required("new_password", req.NewPassword, maxPasswordBytes)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.ResetPassword(r.Context(), req.Token, req.NewPassword); err != nil {
		return err
	}
	return noContent(w)
}
