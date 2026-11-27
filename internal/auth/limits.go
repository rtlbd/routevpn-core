package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// Rate-limit rules for authentication endpoints. All fail closed: when
// Valkey is unavailable these operations are refused (503) rather than left
// unprotected against brute force. Documented in docs/modules/auth.md.
var (
	ruleRegisterIP    = ratelimit.Rule{Name: "auth.register.ip", Limit: 10, Window: time.Hour}
	ruleLoginIP       = ratelimit.Rule{Name: "auth.login.ip", Limit: 20, Window: time.Minute}
	ruleLoginFailures = ratelimit.Rule{Name: "auth.login.failures", Limit: 5, Window: 15 * time.Minute}
	ruleMFAVerifyIP   = ratelimit.Rule{Name: "auth.mfa_verify.ip", Limit: 10, Window: time.Minute}
	// ruleMFAFailuresUser caps second-factor guesses per account, whatever
	// the number of challenges or client addresses: a known password must
	// not allow brute-forcing the TOTP code.
	ruleMFAFailuresUser  = ratelimit.Rule{Name: "auth.mfa_failures.user", Limit: 10, Window: time.Hour}
	ruleRefreshIP        = ratelimit.Rule{Name: "auth.refresh.ip", Limit: 60, Window: time.Minute}
	ruleTokenIP          = ratelimit.Rule{Name: "auth.token.ip", Limit: 10, Window: time.Minute}
	ruleForgotIP         = ratelimit.Rule{Name: "auth.forgot.ip", Limit: 5, Window: time.Hour}
	ruleForgotEmail      = ratelimit.Rule{Name: "auth.forgot.email", Limit: 3, Window: time.Hour}
	ruleResendUser       = ratelimit.Rule{Name: "auth.resend.user", Limit: 3, Window: time.Hour}
	rulePasswordUser     = ratelimit.Rule{Name: "auth.password_change.user", Limit: 5, Window: 15 * time.Minute}
	ruleMFAManageUser    = ratelimit.Rule{Name: "auth.mfa_manage.user", Limit: 10, Window: 15 * time.Minute}
	ruleAccountDeleteUsr = ratelimit.Rule{Name: "auth.account_delete.user", Limit: 5, Window: 15 * time.Minute}
)

// Limiter is the subset of ratelimit.Limiter the service uses.
type Limiter interface {
	Hit(ctx context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error)
	Exceeded(ctx context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error)
	Reset(ctx context.Context, r ratelimit.Rule, key string) error
}

// RateLimitError reports a rejected request and when to retry. It is the
// shared ratelimit.ExceededError, so every module reports limits the same way.
type RateLimitError = ratelimit.ExceededError

// ErrUnavailable reports that a dependency needed for a security control
// (the rate limiter) is unavailable.
var ErrUnavailable = errors.New("auth: temporarily unavailable")

func (s *Service) hit(ctx context.Context, r ratelimit.Rule, key string) error {
	d, err := s.limiter.Hit(ctx, r, key)
	if err != nil {
		return ErrUnavailable
	}
	if !d.Allowed {
		return &RateLimitError{RetryAfter: d.RetryAfter}
	}
	return nil
}

func ipKey(ctx context.Context) string {
	ip, _ := reqctx.ClientIP(ctx)
	return ratelimit.IPKey(ip)
}

// emailKey derives the failure-counter key for a login identifier. It is
// computed for any input (registered or not), so counting failures reveals
// nothing about which addresses exist.
func emailKey(normalized, raw string) string {
	if normalized != "" {
		return "email:" + normalized
	}
	k := strings.ToLower(strings.TrimSpace(raw))
	if len(k) > 254 {
		k = k[:254]
	}
	return "email:" + k
}
