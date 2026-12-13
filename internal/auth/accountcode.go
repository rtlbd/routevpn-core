package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Account codes (ADR-0031, amendment of 2026-12-12): six-digit codes that
// verify an e-mail address or reset a password, for the mobile app, where
// a link in an e-mail cannot reach the screen that asked for it. They are
// sent with the links in the same e-mails (the dashboard keeps using the
// links), are valid for ten minutes, allow five attempts and work once. A
// new e-mail replaces the account's previous code for the same purpose.
//
// As with the links, the worker generates the code when it sends the
// e-mail and only a hash is stored. A wrong code, an unknown address and an
// account that cannot use the code all give the same answer.

// Purposes of account codes (account_email_codes.purpose).
const (
	CodePurposeVerifyEmail   = "verify_email"
	CodePurposeResetPassword = "reset_password"
)

const (
	accountCodeTTL         = 10 * time.Minute
	accountCodeMaxAttempts = 5
)

// ErrInvalidEmailCode is returned for every verification or reset code
// that cannot be used (unknown address, wrong, expired, used up or
// replaced).
var ErrInvalidEmailCode = errors.New("auth: invalid or expired code")

var (
	ruleAccountCodeIP = ratelimit.Rule{Name: "auth.account_code.ip", Limit: 20, Window: time.Minute}
	// ruleAccountCodeFailures caps guesses per address across codes and
	// purposes, whatever the number of client addresses.
	ruleAccountCodeFailures = ratelimit.Rule{Name: "auth.account_code.failures", Limit: 10, Window: time.Hour}
	ruleResendCodeIP        = ratelimit.Rule{Name: "auth.resend_code.ip", Limit: 10, Window: time.Hour}
	ruleResendCodeEmail     = ratelimit.Rule{Name: "auth.resend_code.email", Limit: 3, Window: 10 * time.Minute}
)

func accountCodeHash(userID uuid.UUID, purpose, code string) []byte {
	h := sha256.Sum256([]byte(userID.String() + "\x00" + purpose + "\x00" + code))
	return h[:]
}

// newAccountCode stores a new code for an account and purpose, replacing
// the previous one, and returns it (worker side).
func newAccountCode(ctx context.Context, tx pgx.Tx, userID uuid.UUID, purpose string) (string, error) {
	code, err := newLoginCode()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE account_email_codes SET consumed_at = now()
		WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL`, userID, purpose); err != nil {
		return "", fmt.Errorf("auth: replace account code: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO account_email_codes (user_id, purpose, code_hash, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4::float8))`,
		userID, purpose, accountCodeHash(userID, purpose, code), accountCodeTTL.Seconds()); err != nil {
		return "", fmt.Errorf("auth: insert account code: %w", err)
	}
	return code, nil
}

// useAccountCode checks a code and consumes it when it is right. A wrong
// code counts an attempt; the fifth wrong attempt, or an expired code,
// ends the code. It reports whether the code was right; the caller commits
// tx either way.
func useAccountCode(ctx context.Context, tx pgx.Tx, userID uuid.UUID, purpose, code string) (bool, error) {
	var (
		id       uuid.UUID
		stored   []byte
		attempts int
		live     bool
	)
	err := tx.QueryRow(ctx, `SELECT id, code_hash, attempts, expires_at > now() FROM account_email_codes
		WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL FOR UPDATE`, userID, purpose).
		Scan(&id, &stored, &attempts, &live)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("auth: load account code: %w", err)
	}
	if !live || attempts >= accountCodeMaxAttempts {
		_, err := tx.Exec(ctx, `UPDATE account_email_codes SET consumed_at = now() WHERE id = $1`, id)
		return false, err
	}
	if subtle.ConstantTimeCompare(stored, accountCodeHash(userID, purpose, code)) != 1 {
		_, err := tx.Exec(ctx, `UPDATE account_email_codes SET attempts = attempts + 1,
			consumed_at = CASE WHEN attempts + 1 >= $2 THEN now() END WHERE id = $1`, id, accountCodeMaxAttempts)
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE account_email_codes SET consumed_at = now() WHERE id = $1`, id)
	return err == nil, err
}

// codeCheck applies the limits shared by the code endpoints and returns
// the normalised address and the failure-counter key. A malformed address
// or code is a wrong code, so the answer never depends on the address.
func (s *Service) codeCheck(ctx context.Context, op, email, code string) (string, string, error) {
	if err := s.hit(ctx, ruleAccountCodeIP, ipKey(ctx)); err != nil {
		s.observe(op, "rate_limited")
		return "", "", err
	}
	norm, normErr := users.NormalizeEmail(email)
	key := emailKey(norm, email)
	// Counted before the check, atomically; a right code resets it.
	if err := s.hit(ctx, ruleAccountCodeFailures, key); err != nil {
		s.observe(op, "rate_limited")
		return "", "", err
	}
	if normErr != nil || len(code) != loginCodeDigits || !allDigits(code) {
		s.observe(op, "failed")
		return "", "", ErrInvalidEmailCode
	}
	return norm, key, nil
}

// codeAccountFor returns the e-mail account an address belongs to, locked,
// when it may use a code (active or pending verification), or nil.
func codeAccountFor(ctx context.Context, tx pgx.Tx, email string) (*users.User, error) {
	u, err := users.GetByEmail(ctx, tx, email)
	if errors.Is(err, users.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if u, err = users.GetByIDForUpdate(ctx, tx, u.ID); err != nil {
		return nil, err
	}
	if u.Kind != users.KindEmail || (u.Status != users.StatusActive && u.Status != users.StatusPendingVerification) {
		return nil, nil
	}
	return u, nil
}

// VerifyEmailCode confirms an address with the code from the verification
// e-mail. It also signs in, as a code sign-in does, when the account may
// sign in with a code (no permission, no second factor); otherwise it
// returns nil tokens and the account signs in with its password.
func (s *Service) VerifyEmailCode(ctx context.Context, email, code string) (*TokenPair, error) {
	const op = "verify_email_code"
	norm, key, err := s.codeCheck(ctx, op, email, code)
	if err != nil {
		return nil, err
	}
	var (
		pair    *TokenPair
		userID  uuid.UUID
		outcome error
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := codeAccountFor(ctx, tx, norm)
		if err != nil {
			return err
		}
		if u == nil {
			outcome = ErrInvalidEmailCode
			return nil
		}
		ok, err := useAccountCode(ctx, tx, u.ID, CodePurposeVerifyEmail, code)
		if err != nil {
			return err
		}
		if !ok {
			outcome = ErrInvalidEmailCode
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.email_code_failed"}.
				Target("user", u.ID.String()).With("purpose", CodePurposeVerifyEmail))
		}
		if !u.EmailVerified() {
			if err := users.MarkEmailVerified(ctx, tx, u.ID); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.User(u.ID, "auth.email_verified").Target("user", u.ID.String()).
				With("method", "code")); err != nil {
				return err
			}
		}
		eligible, err := codeEligible(ctx, tx, u)
		if err != nil || !eligible {
			return err
		}
		userID = u.ID
		pair, err = s.startSession(ctx, tx, u.ID, SignInMethodEmailCode)
		return err
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		s.observe(op, "failed")
		return nil, outcome
	}
	s.resetCodeFailures(ctx, key)
	if pair == nil {
		s.observe(op, "verified")
		return nil, nil
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	s.observe(op, "signed_in")
	return pair, nil
}

// ResetPasswordCode sets a new password with the code from the reset
// e-mail. Like ResetPassword with a link, it confirms the address and
// signs out every session.
func (s *Service) ResetPasswordCode(ctx context.Context, email, code, newPassword string) error {
	const op = "reset_password_code"
	norm, key, err := s.codeCheck(ctx, op, email, code)
	if err != nil {
		return err
	}
	// The policy needs no account, so checking it first reveals nothing.
	if err := validateNewPassword(newPassword, norm, "new_password"); err != nil {
		return err
	}
	// The code first, then the (expensive) hash: wrong codes cost nothing.
	var (
		uid     uuid.UUID
		outcome error
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := codeAccountFor(ctx, tx, norm)
		if err != nil {
			return err
		}
		if u == nil {
			outcome = ErrInvalidEmailCode
			return nil
		}
		ok, err := useAccountCode(ctx, tx, u.ID, CodePurposeResetPassword, code)
		if err != nil {
			return err
		}
		if !ok {
			outcome = ErrInvalidEmailCode
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.email_code_failed"}.
				Target("user", u.ID.String()).With("purpose", CodePurposeResetPassword))
		}
		uid = u.ID
		return nil
	})
	if err != nil {
		return err
	}
	if outcome != nil {
		s.observe(op, "failed")
		return outcome
	}
	s.resetCodeFailures(ctx, key)
	newHash, err := s.hasher.Hash(ctx, newPassword)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := users.GetByIDForUpdate(ctx, tx, uid)
		if err != nil {
			return err
		}
		// Suspended or deleted since the code was checked.
		if locked.Status != users.StatusActive && locked.Status != users.StatusPendingVerification {
			outcome = ErrInvalidEmailCode
			return nil
		}
		return s.applyPasswordReset(ctx, tx, locked, newHash, PurposeReset, "code")
	})
	if err != nil {
		return err
	}
	if outcome != nil {
		s.observe(op, "failed")
		return outcome
	}
	if err := s.limiter.Reset(ctx, ruleLoginFailures, emailKey(norm, norm)); err != nil {
		s.log.WarnContext(ctx, "could not reset login failure counter", slog.String("error", err.Error()))
	}
	s.observe(op, "succeeded")
	return nil
}

func (s *Service) resetCodeFailures(ctx context.Context, key string) {
	if err := s.limiter.Reset(ctx, ruleAccountCodeFailures, key); err != nil {
		s.log.WarnContext(ctx, "could not reset code failure counter", slog.String("error", err.Error()))
	}
}

// ResendCode e-mails a new code (with a new link): for verify_email, to an
// account that is not verified yet; for reset_password, as ForgotPassword.
// It answers the same for every valid address.
func (s *Service) ResendCode(ctx context.Context, email, purpose string) error {
	switch purpose {
	case CodePurposeResetPassword:
		return s.ForgotPassword(ctx, email)
	case CodePurposeVerifyEmail:
	default:
		return &users.ValidationError{Fields: []users.FieldError{{Field: "purpose", Reason: "must be verify_email or reset_password"}}}
	}
	if err := s.hit(ctx, ruleResendCodeIP, ipKey(ctx)); err != nil {
		return err
	}
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	if err := s.hit(ctx, ruleResendCodeEmail, "email:"+norm); err != nil {
		return err
	}
	u, err := users.GetByEmail(ctx, s.pool, norm)
	if errors.Is(err, users.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if u.Kind != users.KindEmail || u.Status != users.StatusPendingVerification || u.EmailVerified() {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return enqueueEmail(ctx, tx, KindSendVerificationEmail, userPayload{UserID: u.ID}, "")
	})
}
