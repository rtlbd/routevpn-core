package auth

import (
	"context"
	"errors"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Identify supports the mobile app's two-step sign-in (ADR-0031,
// amendment of 2026-12-12): the app asks for an address, then shows the
// password step for a known address, registration for an unknown one, and
// the e-mail code step for an address that is not verified yet.
//
// Unlike registration and the reset flow, it tells whether an address has
// an account. That is an accepted product trade-off, bounded by tight rate
// limits per client address and per e-mail address; both answers take one
// indexed lookup, so timing tells no more than the answer does.

var (
	ruleIdentifyIP    = ratelimit.Rule{Name: "auth.identify.ip", Limit: 10, Window: time.Minute}
	ruleIdentifyEmail = ratelimit.Rule{Name: "auth.identify.email", Limit: 5, Window: time.Minute}
)

// Identity is the answer of Identify.
type Identity struct {
	Exists        bool
	EmailVerified bool
}

// Identify reports whether an e-mail address belongs to an account that can
// sign in or verify (active, pending verification or suspended), and
// whether the address is verified. Card accounts and deleted accounts never
// exist here: their placeholder addresses are not addresses.
func (s *Service) Identify(ctx context.Context, email string) (*Identity, error) {
	if err := s.hit(ctx, ruleIdentifyIP, ipKey(ctx)); err != nil {
		return nil, err
	}
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	if err := s.hit(ctx, ruleIdentifyEmail, "email:"+norm); err != nil {
		return nil, err
	}
	u, err := users.GetByEmail(ctx, s.pool, norm)
	if errors.Is(err, users.ErrNotFound) {
		s.observe("identify", "unknown")
		return &Identity{}, nil
	}
	if err != nil {
		return nil, err
	}
	if u.Kind != users.KindEmail || u.Status == users.StatusDeleted {
		s.observe("identify", "unknown")
		return &Identity{}, nil
	}
	s.observe("identify", "known")
	return &Identity{Exists: true, EmailVerified: u.EmailVerified()}, nil
}
