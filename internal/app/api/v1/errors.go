// Package v1 implements the /api/v1 REST endpoints of the identity modules
// (auth, profile, admin). It translates HTTP to service calls and domain
// errors to the public error catalogue; business rules live in the modules.
package v1

import (
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/routetechnologies/routevpn-core/internal/admin"
	"github.com/routetechnologies/routevpn-core/internal/auth"
	"github.com/routetechnologies/routevpn-core/internal/platform/httpx"
	"github.com/routetechnologies/routevpn-core/internal/users"
)

func errInvalidCredentials() *httpx.Error {
	return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLogin, "invalid e-mail address or password")
}

func errUnauthenticated() *httpx.Error {
	return httpx.NewError(http.StatusUnauthorized, httpx.CodeUnauthenticated, "missing, invalid or expired access token")
}

func conflict(msg string) *httpx.Error {
	return httpx.NewError(http.StatusConflict, httpx.CodeConflict, msg)
}

func forbidden(msg string) *httpx.Error {
	return httpx.NewError(http.StatusForbidden, httpx.CodeForbidden, msg)
}

func validation(field, reason string) *httpx.Error {
	return httpx.ErrValidation(httpx.FieldError{Field: field, Reason: reason})
}

// apiError maps a domain error to the public error catalogue
// (docs/api/error-codes.md). Unknown errors stay as they are and are
// rendered as internal_error by httpx.WriteError, which logs them.
func apiError(err error) error {
	var (
		he *httpx.Error
		ve *users.ValidationError
		rl *auth.RateLimitError
	)
	switch {
	case errors.As(err, &he):
		return he
	case errors.As(err, &ve):
		details := make([]httpx.FieldError, len(ve.Fields))
		for i, f := range ve.Fields {
			details[i] = httpx.FieldError{Field: f.Field, Reason: f.Reason}
		}
		return httpx.ErrValidation(details...)
	case errors.As(err, &rl):
		e := httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited, "too many requests; retry later")
		e.RetryAfter = strconv.Itoa(int(math.Max(1, math.Ceil(rl.RetryAfter.Seconds()))))
		return e
	case errors.Is(err, auth.ErrUnavailable):
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "temporarily unavailable; retry later").WithCause(err)
		e.RetryAfter = "5"
		return e

	case errors.Is(err, auth.ErrInvalidCredentials):
		return errInvalidCredentials()
	case errors.Is(err, auth.ErrInvalidAccessToken):
		return errUnauthenticated()
	case errors.Is(err, auth.ErrAccountSuspended):
		return httpx.NewError(http.StatusForbidden, httpx.CodeAccountSuspended, "this account is suspended")
	case errors.Is(err, auth.ErrInvalidToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the link is invalid, expired or already used")
	case errors.Is(err, auth.ErrInvalidRefreshToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the refresh token is invalid, expired or revoked")
	case errors.Is(err, auth.ErrInvalidMFAToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the sign-in challenge is invalid or expired; sign in again")
	case errors.Is(err, auth.ErrInvalidMFACode):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidMFACode, "invalid authentication code")
	case errors.Is(err, auth.ErrMFAAlreadyEnabled):
		return conflict("two-factor authentication is already enabled")
	case errors.Is(err, auth.ErrMFANotEnabled):
		return conflict("two-factor authentication is not enabled")
	case errors.Is(err, auth.ErrMFANotPending):
		return conflict("start two-factor setup first")
	case errors.Is(err, auth.ErrSamePassword):
		return validation("new_password", "must differ from the current password")
	case errors.Is(err, auth.ErrSessionNotFound):
		return httpx.ErrNotFound()

	case errors.Is(err, auth.ErrSelfAction), errors.Is(err, users.ErrSelfAction), errors.Is(err, admin.ErrSelfAction):
		return forbidden("administrative actions on your own account are not allowed")
	case errors.Is(err, admin.ErrEscalation):
		return forbidden("you cannot grant or manage permissions you do not hold")
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, users.ErrForbidden), errors.Is(err, admin.ErrForbidden):
		return httpx.ErrForbidden()

	case errors.Is(err, users.ErrNotFound), errors.Is(err, admin.ErrRoleNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, users.ErrEmailTaken):
		return conflict("an account with this e-mail address already exists")
	case errors.Is(err, users.ErrInvalidState):
		return conflict("the operation is not allowed in the account's current state")
	case errors.Is(err, users.ErrInvalidEmail):
		return validation("email", "must be a valid e-mail address")
	case errors.Is(err, admin.ErrRoleExists):
		return conflict("a role with this name already exists")
	case errors.Is(err, admin.ErrSystemRole):
		return conflict("system roles cannot be modified or deleted")
	case errors.Is(err, admin.ErrRoleInUse):
		return conflict("the role is still assigned to users")
	case errors.Is(err, admin.ErrUnknownPermission):
		return validation("permissions", "contains an unknown permission")
	case errors.Is(err, admin.ErrUnknownRole):
		return validation("roles", "contains an unknown role")
	case errors.Is(err, admin.ErrInvalidRole):
		// Field-level role errors are *users.ValidationError and are mapped
		// above; this is only the bare "missing name" case.
		return validation("name", "is required")
	}
	return err
}
