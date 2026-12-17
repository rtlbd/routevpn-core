package auth

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// MFASetup is returned when two-factor setup starts. The secret is shown to
// the user once (as text and as an otpauth:// URI for a QR code).
type MFASetup struct {
	Secret string
	URI    string
}

// MFAStatus describes the caller's two-factor state.
type MFAStatus struct {
	Enabled                bool
	Pending                bool
	RecoveryCodesRemaining int
}

// GetMFAStatus reports the caller's two-factor state.
func (s *Service) GetMFAStatus(ctx context.Context, p *authctx.Principal) (*MFAStatus, error) {
	var st MFAStatus
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(bool_or(enabled_at IS NOT NULL), false), COALESCE(bool_or(enabled_at IS NULL), false)
		FROM user_totp WHERE user_id = $1`, p.UserID).Scan(&st.Enabled, &st.Pending)
	if err != nil {
		return nil, err
	}
	if st.Enabled {
		if st.RecoveryCodesRemaining, err = s.repo.remainingRecoveryCodes(ctx, s.pool, p.UserID); err != nil {
			return nil, err
		}
	}
	return &st, nil
}

// SetupMFA generates a new TOTP secret for the caller. It replaces any
// previous unfinished setup; it fails if two-factor is already enabled.
func (s *Service) SetupMFA(ctx context.Context, p *authctx.Principal) (*MFASetup, error) {
	if err := s.hit(ctx, ruleMFAManageUser, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	secret, err := NewTOTPSecret()
	if err != nil {
		return nil, err
	}
	sealed, err := s.box.Seal(p.UserID, secret)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		// Not for a request whose session a claim or a reset has just ended:
		// it would leave its secret on an account that is someone else's
		// now.
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		if !u.EmailVerified() {
			return ErrEmailNotVerified
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t != nil && t.Enabled {
			return ErrMFAAlreadyEnabled
		}
		if err := s.repo.upsertPendingTOTP(ctx, tx, p.UserID, sealed); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.mfa_setup_started").Target("user", p.UserID.String()))
	})
	if err != nil {
		return nil, err
	}
	return &MFASetup{Secret: EncodeTOTPSecret(secret), URI: TOTPURI(s.totpIssuer, p.Email, secret)}, nil
}

// EnableMFA confirms setup with a code from the authenticator app and
// returns ten single-use recovery codes, shown to the user once. Every other
// session is signed out: from now on each session of the account has either
// passed the second factor at login or is the one that enrolled it, which is
// what the staff MFA requirement relies on.
//
// The current password is required: a stolen session alone must not be able
// to bind the attacker's authenticator to the account. Only an account with
// a verified e-mail address can enrol.
func (s *Service) EnableMFA(ctx context.Context, p *authctx.Principal, password, code string) ([]string, error) {
	if err := s.hit(ctx, ruleMFAManageUser, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	if err := s.checkPassword(ctx, p, password); err != nil {
		return nil, err
	}
	codes, hashes, err := NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		if !u.EmailVerified() {
			return ErrEmailNotVerified
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t == nil {
			return ErrMFANotPending
		}
		if t.Enabled {
			return ErrMFAAlreadyEnabled
		}
		secret, err := s.box.Open(p.UserID, t.Sealed)
		if err != nil {
			return err
		}
		step, ok := ValidateTOTP(secret, code, s.now(), t.LastUsedStep)
		if !ok {
			return ErrInvalidMFACode
		}
		if err := s.repo.useTOTPStep(ctx, tx, p.UserID, step, true); err != nil {
			return err
		}
		if err := s.repo.replaceRecoveryCodes(ctx, tx, p.UserID, hashes); err != nil {
			return err
		}
		n, err := s.repo.RevokeOtherSessions(ctx, tx, p.UserID, p.SessionID, ReasonMFAEnabled)
		if err != nil {
			return err
		}
		if err := securityNotice(ctx, tx, p.UserID, notifications.MFAEnabled); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.mfa_enabled").Target("user", p.UserID.String()).
			With("sessions_revoked", n))
	})
	if err != nil {
		return nil, err
	}
	s.observe("mfa_enable", "succeeded")
	return codes, nil
}

// DisableMFA turns two-factor off after re-checking the password and a
// current second factor, and signs out every other session.
func (s *Service) DisableMFA(ctx context.Context, p *authctx.Principal, password, code string) error {
	if err := s.hit(ctx, ruleMFAManageUser, "user:"+p.UserID.String()); err != nil {
		return err
	}
	if err := s.checkPassword(ctx, p, password); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first (the lock order of claim.go).
		if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t == nil || !t.Enabled {
			return ErrMFANotEnabled
		}
		method, ok, err := s.checkSecondFactor(ctx, tx, p.UserID, t, code)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidMFACode
		}
		if err := s.repo.deleteTOTP(ctx, tx, p.UserID); err != nil {
			return err
		}
		n, err := s.repo.RevokeOtherSessions(ctx, tx, p.UserID, p.SessionID, ReasonMFADisabled)
		if err != nil {
			return err
		}
		if err := securityNotice(ctx, tx, p.UserID, notifications.MFADisabled); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.mfa_disabled").Target("user", p.UserID.String()).
			With("method", method).With("sessions_revoked", n))
	})
}

// RegenerateRecoveryCodes replaces all recovery codes after checking a
// current authenticator code.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, p *authctx.Principal, code string) ([]string, error) {
	if err := s.hit(ctx, ruleMFAManageUser, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	codes, hashes, err := NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first (the lock order of claim.go).
		if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t == nil || !t.Enabled {
			return ErrMFANotEnabled
		}
		// Only an authenticator code: a recovery code must not be able to
		// mint ten fresh ones.
		secret, err := s.box.Open(p.UserID, t.Sealed)
		if err != nil {
			return err
		}
		step, ok := ValidateTOTP(secret, code, s.now(), t.LastUsedStep)
		if !ok {
			return ErrInvalidMFACode
		}
		if err := s.repo.useTOTPStep(ctx, tx, p.UserID, step, false); err != nil {
			return err
		}
		if err := s.repo.replaceRecoveryCodes(ctx, tx, p.UserID, hashes); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.recovery_codes_regenerated").Target("user", p.UserID.String()))
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// ConfirmStaffAction re-checks the caller's password and a current
// authenticator code before an action that is hard to undo, such as a
// database restore (ADR-0042). Only an authenticator code counts, not a
// recovery code, and its time step is consumed, so the same code cannot
// confirm a second action. Two-factor must be enabled (ErrMFANotEnabled).
func (s *Service) ConfirmStaffAction(ctx context.Context, p *authctx.Principal, password, code string) error {
	if err := s.hit(ctx, ruleMFAManageUser, "user:"+p.UserID.String()); err != nil {
		return err
	}
	if err := s.checkPassword(ctx, p, password); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first (the lock order of claim.go).
		if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t == nil || !t.Enabled {
			return ErrMFANotEnabled
		}
		secret, err := s.box.Open(p.UserID, t.Sealed)
		if err != nil {
			return err
		}
		step, ok := ValidateTOTP(secret, code, s.now(), t.LastUsedStep)
		clear(secret)
		if !ok {
			return ErrInvalidMFACode
		}
		return s.repo.useTOTPStep(ctx, tx, p.UserID, step, false)
	})
}

// checkPassword re-verifies the caller's password for a sensitive action.
func (s *Service) checkPassword(ctx context.Context, p *authctx.Principal, password string) error {
	_, err := s.verifyPassword(ctx, p, password)
	return err
}

// verifyPassword is checkPassword for a caller that goes on to replace the
// password: it also returns the stored hash the password was verified
// against, so that the replacement can require, under the users row lock,
// that it is still the account's hash.
func (s *Service) verifyPassword(ctx context.Context, p *authctx.Principal, password string) (string, error) {
	u, err := users.GetByID(ctx, s.pool, p.UserID)
	if err != nil {
		return "", err
	}
	ok, _, err := s.hasher.Verify(ctx, u.PasswordHash, password)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !ok {
		return "", ErrInvalidCredentials
	}
	return u.PasswordHash, nil
}
