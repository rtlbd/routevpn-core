package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// E-mail sign-in codes (ADR-0031). A customer enters an address, receives a
// six-digit code and enters it: no password. An address without an
// account gets one when its code is verified, so the same two steps sign
// up and sign in. An account that someone registered with a password and
// nobody confirmed belongs, from then on, to whoever enters the code
// (claim.go): the code shows who reads the mailbox, not who registered.
//
// Accounts that hold any permission, or that use two-factor
// authentication, keep signing in with their password: a code sent to
// their mailbox must not bypass the second factor. They receive no code.
//
// As with the other e-mails (ADR-0012), the API only queues a job with the
// address: the worker generates the code when it sends it, so the answer
// is the same whether or not the address is registered, and no plaintext
// code is ever stored.

// KindSendLoginCode is the job that generates and e-mails a sign-in code.
const KindSendLoginCode = "auth.send_login_code"

// Sign-in code parameters.
const (
	loginCodeDigits      = 6
	loginCodeTTL         = 10 * time.Minute
	loginCodeMaxAttempts = 5
)

// SignInMethodEmailCode is the audited method of a code sign-in.
const SignInMethodEmailCode = "email_code"

// ErrInvalidLoginCode is returned for every code that cannot be used
// (unknown address, wrong, expired, used up or replaced).
var ErrInvalidLoginCode = errors.New("auth: invalid or expired sign-in code")

var (
	ruleLoginCodeIP    = ratelimit.Rule{Name: "auth.login_code.ip", Limit: 10, Window: time.Hour}
	ruleLoginCodeEmail = ratelimit.Rule{Name: "auth.login_code.email", Limit: 5, Window: time.Hour}
	ruleCodeVerifyIP   = ratelimit.Rule{Name: "auth.login_code_verify.ip", Limit: 20, Window: time.Minute}
	// ruleCodeFailures caps guesses per address across codes: with five
	// attempts per code and five codes an hour, at most 25 guesses an hour
	// reach the check, whatever the number of client addresses.
	ruleCodeFailures = ratelimit.Rule{Name: "auth.login_code.failures", Limit: 10, Window: time.Hour}
)

type loginCodePayload struct {
	Email string `json:"email"`
}

// RequestLoginCode queues a sign-in code for an address. It answers the
// same for every valid address.
func (s *Service) RequestLoginCode(ctx context.Context, email string) error {
	if err := s.hit(ctx, ruleLoginCodeIP, ipKey(ctx)); err != nil {
		s.observe("login_code_request", "rate_limited")
		return err
	}
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	if err := s.hit(ctx, ruleLoginCodeEmail, "email:"+norm); err != nil {
		s.observe("login_code_request", "rate_limited")
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := queue.Enqueue(ctx, tx, queue.EnqueueParams{Kind: KindSendLoginCode, Payload: loginCodePayload{Email: norm},
			MaxAttempts: 3, Timeout: time.Minute})
		return err
	})
	if err != nil {
		return err
	}
	s.observe("login_code_request", "queued")
	return nil
}

// codeEligible reports whether an account may sign in with an e-mail code:
// it must be usable and hold no permission and no second factor.
func codeEligible(ctx context.Context, db database.DBTX, u *users.User) (bool, error) {
	if u.Kind != users.KindEmail || (u.Status != users.StatusActive && u.Status != users.StatusPendingVerification) {
		return false, nil
	}
	var privileged bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = $1 AND enabled_at IS NOT NULL)
		OR EXISTS (SELECT 1 FROM user_roles ur JOIN role_permissions rp ON rp.role_id = ur.role_id WHERE ur.user_id = $1)`,
		u.ID).Scan(&privileged)
	return !privileged, err
}

func loginCodeHash(email, code string) []byte {
	h := sha256.Sum256([]byte(email + "\x00" + code))
	return h[:]
}

func newLoginCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", loginCodeDigits, n.Int64()), nil
}

// sendLoginCode generates a code, stores its hash (replacing the address's
// previous code) and e-mails it (worker side).
func (m *Mailer) sendLoginCode(ctx context.Context, job *queue.Job) error {
	var p loginCodePayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	norm, err := users.NormalizeEmail(p.Email)
	if err != nil {
		return queue.Permanent(err)
	}
	u, err := users.GetByEmail(ctx, m.pool, norm)
	if err != nil && !errors.Is(err, users.ErrNotFound) {
		return err
	}
	if u != nil {
		ok, err := codeEligible(ctx, m.pool, u)
		if err != nil {
			return err
		}
		if !ok {
			m.log.InfoContext(ctx, "no sign-in code for an account that signs in with its password",
				slog.String("user_id", u.ID.String()))
			return nil
		}
	}
	code, err := newLoginCode()
	if err != nil {
		return err
	}
	if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE email_login_codes SET consumed_at = now() WHERE email = $1 AND consumed_at IS NULL`, norm); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO email_login_codes (email, code_hash, expires_at) VALUES ($1, $2, now() + $3::interval)`,
			norm, loginCodeHash(norm, code), fmt.Sprintf("%d seconds", int(loginCodeTTL/time.Second)))
		return err
	}); err != nil {
		return err
	}
	return m.send(ctx, mail.Message{
		To:      norm,
		Subject: "Your RouteVPN sign-in code: " + code,
		Text: "Your RouteVPN sign-in code is:\n\n    " + code + "\n\n" +
			"Enter it in the app within " + humanDuration(loginCodeTTL) + ". It works once.\n\n" +
			"If you did not ask for this, ignore this message: nobody can sign in without the code.\n",
	})
}

// VerifyLoginCode signs in with an e-mail code. An address without an
// account gets a new customer account, verified by the code itself; an
// account that was registered and never confirmed is claimed (claim.go).
//
// The code row is locked before the users row, unlike the other credential
// transactions: a sign-in code belongs to an address, which may have no
// account yet. No transaction takes a users row and then an
// email_login_codes row, so the two orders cannot wait for each other.
func (s *Service) VerifyLoginCode(ctx context.Context, email, code string) (*TokenPair, error) {
	if err := s.hit(ctx, ruleCodeVerifyIP, ipKey(ctx)); err != nil {
		s.observe("login_code_verify", "rate_limited")
		return nil, err
	}
	norm, normErr := users.NormalizeEmail(email)
	key := emailKey(norm, email)
	// Counted before the check, atomically; a correct code resets it.
	if err := s.hit(ctx, ruleCodeFailures, key); err != nil {
		s.observe("login_code_verify", "rate_limited")
		return nil, err
	}
	if normErr != nil || len(code) != loginCodeDigits || !allDigits(code) {
		s.observe("login_code_verify", "failed")
		return nil, ErrInvalidLoginCode
	}
	var pair *TokenPair
	var userID uuid.UUID
	var outcome error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		var stored []byte
		var attempts int
		var live bool
		err := tx.QueryRow(ctx, `SELECT id, code_hash, attempts, expires_at > now() FROM email_login_codes
			WHERE email = $1 AND consumed_at IS NULL FOR UPDATE`, norm).Scan(&id, &stored, &attempts, &live)
		if errors.Is(err, pgx.ErrNoRows) {
			outcome = ErrInvalidLoginCode
			return nil
		}
		if err != nil {
			return err
		}
		if !live || attempts >= loginCodeMaxAttempts {
			outcome = ErrInvalidLoginCode
			_, err := tx.Exec(ctx, `UPDATE email_login_codes SET consumed_at = now() WHERE id = $1`, id)
			return err
		}
		if subtle.ConstantTimeCompare(stored, loginCodeHash(norm, code)) != 1 {
			outcome = ErrInvalidLoginCode
			// The failed attempt is committed.
			if _, err := tx.Exec(ctx, `UPDATE email_login_codes SET attempts = attempts + 1,
				consumed_at = CASE WHEN attempts + 1 >= $2 THEN now() END WHERE id = $1`, id, loginCodeMaxAttempts); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.login_failed"}.
				With("reason", "wrong_code").With("email", norm))
		}
		if _, err := tx.Exec(ctx, `UPDATE email_login_codes SET consumed_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		u, err := s.codeAccount(ctx, tx, norm)
		if err != nil {
			return err
		}
		if u == nil {
			outcome = ErrInvalidLoginCode
			return nil
		}
		userID = u.ID
		pair, err = s.startSession(ctx, tx, u.ID, SignInMethodEmailCode)
		return err
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		s.observe("login_code_verify", "failed")
		return nil, outcome
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	if err := s.limiter.Reset(ctx, ruleCodeFailures, key); err != nil {
		s.log.WarnContext(ctx, "could not reset sign-in code failure counter", slog.String("error", err.Error()))
	}
	s.observe("login_code_verify", "succeeded")
	return pair, nil
}

// createInSavepoint creates the account for a new address inside a
// savepoint. A concurrent sign-in can create the same address first; the
// unique violation then aborts only the savepoint, and tx (which has
// already used up the code) can still commit.
func createInSavepoint(ctx context.Context, tx pgx.Tx, email string) (*users.User, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	u, err := users.Create(ctx, sp, email, users.NoPassword)
	if err != nil {
		if rerr := sp.Rollback(ctx); rerr != nil {
			return nil, rerr
		}
		return nil, err
	}
	return u, sp.Commit(ctx)
}

// codeAccount returns the account a verified code signs in to, creating
// it for a new address, or nil when the account may not use codes (it
// became privileged or was suspended after the code was sent). An account
// whose address nobody had confirmed is claimed for the caller.
func (s *Service) codeAccount(ctx context.Context, tx pgx.Tx, email string) (*users.User, error) {
	u, err := users.GetByEmail(ctx, tx, email)
	if errors.Is(err, users.ErrNotFound) {
		u, err = createInSavepoint(ctx, tx, email)
		if errors.Is(err, users.ErrEmailTaken) {
			return nil, nil // created concurrently; the user asks for a new code
		}
		if err != nil {
			return nil, err
		}
		if err := s.roles.GrantRole(ctx, tx, u.ID, s.defaultRole, nil); err != nil {
			return nil, err
		}
		if err := audit.Record(ctx, tx, audit.User(u.ID, "auth.registered").Target("user", u.ID.String()).
			With("method", SignInMethodEmailCode)); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if u, err = users.GetByIDForUpdate(ctx, tx, u.ID); err != nil {
		return nil, err
	}
	ok, err := codeEligible(ctx, tx, u)
	if err != nil || !ok {
		return nil, err
	}
	// The code proves the address, and nothing about who set the account
	// up: an account that nobody has confirmed yet now belongs to the
	// caller (claim.go). Its password, if someone registered it with one,
	// is removed. A confirmed account is only signed in.
	if claimable(u) {
		if err := s.claim(ctx, tx, u, newPassword{hash: users.NoPassword}, SignInMethodEmailCode); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
