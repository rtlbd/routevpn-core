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
//
// A verification code confirms an address that nobody has confirmed yet,
// and whoever enters it becomes the account's owner (claim.go, amendment of
// 2026-12-13). For a confirmed address it is refused like a wrong code.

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

// consumeAccountCodes ends an account's unused code for a purpose (there is
// at most one) and reports how many it ended.
func consumeAccountCodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID, purpose string) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE account_email_codes SET consumed_at = now()
		WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL`, userID, purpose)
	if err != nil {
		return 0, fmt.Errorf("auth: consume account codes: %w", err)
	}
	return tag.RowsAffected(), nil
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
// e-mail and makes the caller the account's owner (claim.go): the code shows
// who reads the mailbox, not who registered the account. password, when not
// nil, becomes the account's password; without it the account has none. A
// code is accepted only for an account whose address is not confirmed yet.
//
// It also signs in, as a code sign-in does, when the account may then sign
// in with a code (it holds no permission); otherwise it returns nil tokens
// and the account signs in with its password.
func (s *Service) VerifyEmailCode(ctx context.Context, email, code string, password *string) (*TokenPair, error) {
	const op = "verify_email_code"
	norm, key, err := s.codeCheck(ctx, op, email, code)
	if err != nil {
		return nil, err
	}
	// The policy needs no account, so checking it first reveals nothing. A
	// rejected password uses none of the code's attempts and leaves the code
	// valid, but the request was counted for the address by codeCheck, like
	// every request to the code endpoints.
	if password != nil {
		if err := validateNewPassword(*password, norm, "password"); err != nil {
			return nil, err
		}
	}
	// The code first, then the (expensive) hashes: wrong codes cost nothing.
	var (
		uid     uuid.UUID
		had     string // the account's password hash when the code was checked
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
		failed := audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.email_code_failed"}.
			Target("user", u.ID.String()).With("purpose", CodePurposeVerifyEmail)
		if !claimable(u) {
			// Confirmed already (by the link, a reset or an earlier code):
			// the owner is known, and a verification code has nothing left
			// to prove. One that is still live is used up.
			outcome = ErrInvalidEmailCode
			if _, err := consumeAccountCodes(ctx, tx, u.ID, CodePurposeVerifyEmail); err != nil {
				return err
			}
			return audit.Record(ctx, tx, failed.With("reason", "already_verified"))
		}
		ok, err := useAccountCode(ctx, tx, u.ID, CodePurposeVerifyEmail, code)
		if err != nil {
			return err
		}
		if !ok {
			outcome = ErrInvalidEmailCode
			return audit.Record(ctx, tx, failed)
		}
		uid, had = u.ID, u.PasswordHash
		return nil
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		s.observe(op, "failed")
		return nil, outcome
	}
	s.resetCodeFailures(ctx, key)
	next := newPassword{hash: users.NoPassword}
	if password != nil {
		// Is it the password the account has? Then the claim replaces nothing
		// and the address needs no notice (claim). A check that fails, also
		// because the stored hash is unusable, means a different password.
		if had != users.NoPassword {
			if ok, _, verr := s.hasher.Verify(ctx, had, *password); verr == nil && ok {
				next.sameAs = had
			}
		}
		if next.hash, err = s.hasher.Hash(ctx, *password); err != nil {
			return nil, err
		}
	}
	pair, err := s.claimByCode(ctx, uid, next)
	if errors.Is(err, ErrInvalidEmailCode) {
		s.observe(op, "failed")
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if pair == nil {
		s.observe(op, "verified")
		return nil, nil
	}
	if err := s.issueAccess(pair, uid); err != nil {
		return nil, err
	}
	s.observe(op, "signed_in")
	return pair, nil
}

// claimByCode is the second transaction of VerifyEmailCode, for the account
// whose code was found right in the first: it claims the account and, when
// the account may sign in with a code, starts a session (the caller signs
// the access token). next is the password the account gets.
//
// The account is locked again and must still be claimable: it may have been
// confirmed, suspended or deleted since the code was checked, and then the
// answer is the one for a wrong code and nothing changes.
func (s *Service) claimByCode(ctx context.Context, uid uuid.UUID, next newPassword) (*TokenPair, error) {
	var (
		pair    *TokenPair
		outcome error
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := users.GetByIDForUpdate(ctx, tx, uid)
		if errors.Is(err, users.ErrNotFound) {
			outcome = ErrInvalidEmailCode
			return nil
		}
		if err != nil {
			return err
		}
		if !claimable(locked) {
			outcome = ErrInvalidEmailCode
			return nil
		}
		if err := s.claim(ctx, tx, locked, next, "code"); err != nil {
			return err
		}
		// After the claim: a second factor is gone, a permission is not.
		eligible, err := codeEligible(ctx, tx, locked)
		if err != nil || !eligible {
			return err
		}
		pair, err = s.startSession(ctx, tx, uid, SignInMethodEmailCode)
		return err
	})
	if err != nil {
		return nil, err
	}
	return pair, outcome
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
