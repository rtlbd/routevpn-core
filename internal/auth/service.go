package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Errors returned to the HTTP layer. Messages never reveal which check
// failed beyond what the caller is entitled to know.
var (
	ErrInvalidCredentials  = errors.New("auth: invalid e-mail or password")
	ErrAccountSuspended    = errors.New("auth: account suspended")
	ErrInvalidToken        = errors.New("auth: invalid or expired token")
	ErrInvalidRefreshToken = errors.New("auth: invalid refresh token")
	ErrInvalidMFAToken     = errors.New("auth: invalid or expired MFA challenge")
	ErrInvalidMFACode      = errors.New("auth: invalid authentication code")
	ErrMFAAlreadyEnabled   = errors.New("auth: two-factor authentication is already enabled")
	ErrMFANotEnabled       = errors.New("auth: two-factor authentication is not enabled")
	ErrMFANotPending       = errors.New("auth: start two-factor setup first")
	ErrSessionNotFound     = errors.New("auth: session not found")
	ErrForbidden           = errors.New("auth: forbidden")
	ErrSelfAction          = errors.New("auth: use the profile endpoints for your own account")
	ErrSamePassword        = errors.New("auth: new password must differ from the current one")
	ErrEmailNotVerified    = errors.New("auth: verify the e-mail address first")
)

// Lifetimes of single-use tokens.
const (
	verificationTTL = 24 * time.Hour
	resetTTL        = 30 * time.Minute
	inviteTTL       = 72 * time.Hour
	challengeTTL    = 5 * time.Minute
)

// Permissions used by this module (members of the admin catalogue).
const (
	permUsersCreate    authctx.Permission = "users:create"
	permSessionsRead   authctx.Permission = "sessions:read"
	permSessionsRevoke authctx.Permission = "sessions:revoke"
)

// PermissionSource returns a user's effective permissions (internal/admin).
type PermissionSource interface {
	UserPermissions(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]authctx.Permission, error)
}

// RoleGranter grants a role by name (internal/admin).
type RoleGranter interface {
	GrantRole(ctx context.Context, db database.DBTX, userID uuid.UUID, role string, grantedBy *uuid.UUID) error
}

// AccountDeleter anonymises an account inside a transaction (internal/users).
type AccountDeleter interface {
	DeleteAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, event audit.Event) error
}

// Config wires the service.
type Config struct {
	Pool          *pgxpool.Pool
	Hasher        *Hasher
	Tokens        *TokenIssuer
	SecretBox     *SecretBox
	Limiter       Limiter
	Permissions   PermissionSource
	Roles         RoleGranter
	Accounts      AccountDeleter
	RefreshTTL    time.Duration
	SessionMaxAge time.Duration
	TOTPIssuer    string
	Log           *slog.Logger
	Registerer    prometheus.Registerer
	// DefaultRole is granted at registration ("customer").
	DefaultRole string
	// Plans starts accounts an administrator creates on a plan
	// (CreateUser). Optional: without it, CreateUser refuses plans.
	Plans PlanSales
}

// Service implements authentication use cases.
type Service struct {
	pool          *pgxpool.Pool
	hasher        *Hasher
	tokens        *TokenIssuer
	box           *SecretBox
	limiter       Limiter
	perms         PermissionSource
	roles         RoleGranter
	accounts      AccountDeleter
	plans         PlanSales
	repo          Repository
	refreshTTL    time.Duration
	sessionMaxAge time.Duration
	totpIssuer    string
	defaultRole   string
	log           *slog.Logger
	now           func() time.Time
	ops           *prometheus.CounterVec
	resetHooks    []PasswordResetHook
}

// PasswordResetHook removes, in the reset's transaction and under the users
// row lock, credentials another module holds for the account: whoever knew
// the old password may have made one.
type PasswordResetHook interface {
	PasswordReset(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error
}

// AddPasswordResetHook registers h. Call it while wiring, before serving.
func (s *Service) AddPasswordResetHook(h PasswordResetHook) {
	s.resetHooks = append(s.resetHooks, h)
}

// NewService validates cfg and returns the service.
func NewService(c Config) (*Service, error) {
	if c.Pool == nil || c.Hasher == nil || c.Tokens == nil || c.SecretBox == nil || c.Limiter == nil ||
		c.Permissions == nil || c.Roles == nil || c.Accounts == nil || c.Log == nil ||
		c.RefreshTTL <= 0 || c.SessionMaxAge < c.RefreshTTL || c.TOTPIssuer == "" || c.DefaultRole == "" {
		return nil, errors.New("auth: incomplete service configuration")
	}
	s := &Service{pool: c.Pool, hasher: c.Hasher, tokens: c.Tokens, box: c.SecretBox, limiter: c.Limiter,
		perms: c.Permissions, roles: c.Roles, accounts: c.Accounts, plans: c.Plans, refreshTTL: c.RefreshTTL,
		sessionMaxAge: c.SessionMaxAge, totpIssuer: c.TOTPIssuer, defaultRole: c.DefaultRole, log: c.Log, now: time.Now}
	s.ops = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "auth", Name: "operations_total",
		Help: "Authentication operations by operation and result.",
	}, []string{"operation", "result"})
	if c.Registerer != nil {
		c.Registerer.MustRegister(s.ops)
	}
	return s, nil
}

// Repo exposes the repository (implements users.AccountRevoker).
func (s *Service) Repo() Repository { return s.repo }

func (s *Service) observe(op, result string) { s.ops.WithLabelValues(op, result).Inc() }

// TokenPair is the result of a successful login or refresh.
type TokenPair struct {
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
	SessionID        uuid.UUID
}

// LoginResult is either a token pair or a second-factor challenge.
type LoginResult struct {
	Tokens       *TokenPair
	MFARequired  bool
	MFAToken     string
	MFAExpiresAt time.Time
}

func enqueueEmail(ctx context.Context, tx pgx.Tx, kind string, payload any, idemKey string) error {
	_, err := queue.Enqueue(ctx, tx, queue.EnqueueParams{
		Kind: kind, Payload: payload, MaxAttempts: 8, Timeout: time.Minute, IdempotencyKey: idemKey,
	})
	return err
}

// Register creates an account and sends a verification e-mail. It reports
// success even when the address is already registered (the existing owner
// is notified instead), so registration cannot be used to discover accounts.
func (s *Service) Register(ctx context.Context, email, password string) error {
	if err := s.hit(ctx, ruleRegisterIP, ipKey(ctx)); err != nil {
		return err
	}
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return &users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "must be a valid e-mail address"}}}
	}
	if err := ValidatePassword(password, norm); err != nil {
		return err
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return err
	}
	errTaken := errors.New("taken")
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.Create(ctx, tx, norm, hash)
		if errors.Is(err, users.ErrEmailTaken) {
			return errTaken
		}
		if err != nil {
			return err
		}
		if err := s.roles.GrantRole(ctx, tx, u.ID, s.defaultRole, nil); err != nil {
			return err
		}
		if err := enqueueEmail(ctx, tx, KindSendVerificationEmail, userPayload{UserID: u.ID}, ""); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(u.ID, "auth.registered").Target("user", u.ID.String()))
	})
	if errors.Is(err, errTaken) {
		s.observe("register", "existing_account")
		return s.notifyExistingAccount(ctx, norm)
	}
	if err != nil {
		return err
	}
	s.observe("register", "created")
	return nil
}

func (s *Service) notifyExistingAccount(ctx context.Context, email string) error {
	u, err := users.GetByEmail(ctx, s.pool, email)
	if err != nil {
		if errors.Is(err, users.ErrNotFound) {
			return nil
		}
		return err
	}
	if u.Status != users.StatusActive && u.Status != users.StatusPendingVerification {
		return nil
	}
	// At most one notice per account per hour, whatever the request rate.
	key := fmt.Sprintf("%s:%d", u.ID, s.now().Unix()/3600)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := enqueueEmail(ctx, tx, KindSendAccountExistsNotice, userPayload{UserID: u.ID}, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.registration_existing_email"}.
			Target("user", u.ID.String()))
	})
}

// Login verifies a password. Accounts with two-factor authentication get a
// challenge to complete with VerifyMFA.
func (s *Service) Login(ctx context.Context, email, password string) (*LoginResult, error) {
	if err := s.hit(ctx, ruleLoginIP, ipKey(ctx)); err != nil {
		s.observe("login", "rate_limited")
		return nil, err
	}
	norm, normErr := users.NormalizeEmail(email)
	key := emailKey(norm, email)
	// Every attempt is counted before the password is checked, atomically,
	// and a successful login resets the counter. Checking first and counting
	// only failures afterwards would let concurrent attempts all pass the
	// check before any of them is counted.
	if err := s.hit(ctx, ruleLoginFailures, key); err != nil {
		s.observe("login", "rate_limited")
		return nil, err
	}

	var u *users.User
	var err error
	if normErr == nil {
		u, err = users.GetByEmail(ctx, s.pool, norm)
		if err != nil && !errors.Is(err, users.ErrNotFound) {
			return nil, err
		}
	}
	if u == nil || u.Status == users.StatusDeleted {
		s.hasher.DummyVerify(ctx, password)
		s.loginFailed(ctx, norm, nil, "unknown_account")
		return nil, ErrInvalidCredentials
	}
	return s.passwordLogin(ctx, norm, key, u, password)
}

// errCredentialsChanged reports that the hash a sign-in verified its password
// against is no longer the account's, or that the account stopped being
// usable, by the time the session was to be started.
var errCredentialsChanged = errors.New("auth: credentials changed during sign-in")

// passwordLogin signs in with password. u is the account as it was read,
// without a lock; the password is checked against that snapshot, and the
// session is started only if the account still has the hash that was checked
// (completeLogin).
//
// A hash that changed in between is either a new credential (a claim, a
// reset, a password change) or the same password hashed again by another
// sign-in after the parameters changed. The password is therefore checked
// once more against what is stored now, so that the second case signs in and
// the first gets the answer for a wrong password.
func (s *Service) passwordLogin(ctx context.Context, norm, key string, u *users.User, password string) (*LoginResult, error) {
	res, err := s.tryPasswordLogin(ctx, norm, key, u, password)
	if errors.Is(err, errCredentialsChanged) {
		fresh, gerr := users.GetByID(ctx, s.pool, u.ID)
		if gerr != nil {
			return nil, gerr
		}
		res, err = s.tryPasswordLogin(ctx, norm, key, fresh, password)
	}
	if errors.Is(err, errCredentialsChanged) {
		s.loginFailed(ctx, norm, u, "credentials_changed")
		return nil, ErrInvalidCredentials
	}
	return res, err
}

// tryPasswordLogin checks password against the snapshot u and signs in. It
// returns errCredentialsChanged, and records no failure, when the account's
// hash was replaced after u was read. The count of failed attempts for the
// address (key) is cleared only by a sign-in that completeLogin accepted.
func (s *Service) tryPasswordLogin(ctx context.Context, norm, key string, u *users.User, password string) (*LoginResult, error) {
	ok, rehash, verr := s.hasher.Verify(ctx, u.PasswordHash, password)
	if verr != nil {
		s.log.ErrorContext(ctx, "stored password hash is unusable", slog.String("user_id", u.ID.String()), slog.String("error", verr.Error()))
	}
	if !ok {
		s.loginFailed(ctx, norm, u, "wrong_password")
		return nil, ErrInvalidCredentials
	}
	if u.Status == users.StatusSuspended {
		s.loginBlocked(ctx, u.ID)
		return nil, ErrAccountSuspended
	}
	// A stronger hash of the same password (the parameters changed) is
	// computed here, outside the transaction, and stored by completeLogin
	// under the row lock.
	var upgraded string
	if rehash {
		if h, err := s.hasher.Hash(ctx, password); err == nil {
			upgraded = h
		}
	}
	res, err := s.completeLogin(ctx, u.ID, u.PasswordHash, upgraded)
	var rl *RateLimitError
	switch {
	case errors.Is(err, ErrAccountSuspended):
		s.loginBlocked(ctx, u.ID)
		return nil, err
	case errors.As(err, &rl):
		s.observe("login", "rate_limited")
		return nil, err
	case err != nil:
		return nil, err
	}
	// Only now is the count of failed attempts cleared: the password is the
	// account's, as the account is under the lock. A sign-in that
	// completeLogin refused (the credential was replaced or the account
	// suspended after u was read) is no success, although its password
	// matched the snapshot.
	if err := s.limiter.Reset(ctx, ruleLoginFailures, key); err != nil {
		s.log.WarnContext(ctx, "could not reset login failure counter", slog.String("error", err.Error()))
	}
	if res.MFARequired {
		s.observe("login", "mfa_required")
	} else {
		s.observe("login", "succeeded")
	}
	return res, nil
}

// completeLogin starts the session, or the second-factor challenge, of a
// sign-in whose password was verified against verifiedHash. It does so under
// the users row lock and only if the account still has that very hash and
// may still sign in. A claim, a reset or a password change that committed
// after the hash was read revoked the sessions that existed then; a session
// started from the old password afterwards would outlive it.
//
// upgraded, when not empty, is a stronger hash of the same password. It
// replaces verifiedHash under the same lock, so it can never overwrite a
// credential that was set in the meantime.
//
// It returns errCredentialsChanged when the hash is not verifiedHash any
// more or the account is gone, and ErrAccountSuspended when the account was
// suspended in the meantime.
func (s *Service) completeLogin(ctx context.Context, userID uuid.UUID, verifiedHash, upgraded string) (*LoginResult, error) {
	// The limit on second-factor guesses lives in the limiter, which must
	// not be called while a row lock is held. It is consulted for an account
	// that has a second factor now; whether a challenge or a session is
	// created is decided under the lock.
	mfa, err := s.mfaEnabled(ctx, s.pool, userID)
	if err != nil {
		return nil, err
	}
	if mfa {
		// No new challenge while the account's second-factor guesses are
		// exhausted (the password was right, so this reveals nothing new).
		d, err := s.limiter.Exceeded(ctx, ruleMFAFailuresUser, "user:"+userID.String())
		if err != nil {
			return nil, ErrUnavailable
		}
		if !d.Allowed {
			return nil, &RateLimitError{RetryAfter: d.RetryAfter}
		}
	}
	var (
		res  *LoginResult
		pair *TokenPair
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := users.GetByIDForUpdate(ctx, tx, userID)
		if errors.Is(err, users.ErrNotFound) {
			return errCredentialsChanged
		}
		if err != nil {
			return err
		}
		if locked.PasswordHash != verifiedHash {
			return errCredentialsChanged
		}
		switch locked.Status {
		case users.StatusActive, users.StatusPendingVerification:
		case users.StatusSuspended:
			return ErrAccountSuspended
		default:
			return errCredentialsChanged
		}
		if upgraded != "" {
			if err := users.SetPasswordHash(ctx, tx, userID, upgraded); err != nil {
				return err
			}
		}
		// Decided under the lock: enabling a second factor revokes the other
		// sessions under the same lock, so no session can be started from
		// the password alone after that.
		enabled, err := s.mfaEnabled(ctx, tx, userID)
		if err != nil {
			return err
		}
		if enabled {
			plain, hash, err := NewOpaqueToken()
			if err != nil {
				return err
			}
			ip, _ := reqctx.ClientIP(ctx)
			if err := s.repo.createChallenge(ctx, tx, userID, hash, challengeTTL, reqctx.UserAgent(ctx), ip); err != nil {
				return err
			}
			res = &LoginResult{MFARequired: true, MFAToken: plain, MFAExpiresAt: s.now().Add(challengeTTL)}
			return nil
		}
		pair, err = s.startSession(ctx, tx, userID, "password")
		return err
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	return &LoginResult{Tokens: pair}, nil
}

// loginBlocked records a sign-in with the right password to a suspended
// account.
func (s *Service) loginBlocked(ctx context.Context, userID uuid.UUID) {
	s.observe("login", "suspended")
	_ = s.recordStandalone(ctx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.login_blocked"}.
		Target("user", userID.String()).With("reason", "account_suspended"))
}

// loginFailed records a failed attempt. It was already counted against the
// limit before the password check.
func (s *Service) loginFailed(ctx context.Context, norm string, u *users.User, reason string) {
	s.observe("login", "failed")
	e := audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.login_failed"}.With("reason", reason)
	if u != nil {
		e = e.Target("user", u.ID.String())
	}
	// Only a syntactically valid address is stored: users sometimes type
	// their password into the e-mail field.
	if norm != "" {
		e = e.With("email", norm)
	}
	if err := s.recordStandalone(ctx, e); err != nil {
		s.log.ErrorContext(ctx, "audit of failed login failed", slog.String("error", err.Error()))
	}
}

func (s *Service) recordStandalone(ctx context.Context, e audit.Event) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return audit.Record(ctx, tx, e) })
}

func (s *Service) mfaEnabled(ctx context.Context, db database.DBTX, userID uuid.UUID) (bool, error) {
	var enabled bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = $1 AND enabled_at IS NOT NULL)`, userID).Scan(&enabled)
	return enabled, err
}

// startSession creates a session and its first refresh token inside tx.
func (s *Service) startSession(ctx context.Context, tx pgx.Tx, userID uuid.UUID, method string) (*TokenPair, error) {
	return s.startSessionWith(ctx, tx, userID, method, nil)
}

// startSessionWith is startSession for a sign-in with the passkey passkeyID
// (nil for every other sign-in): the session records it (ADR-0043).
func (s *Service) startSessionWith(ctx context.Context, tx pgx.Tx, userID uuid.UUID, method string, passkeyID *uuid.UUID) (*TokenPair, error) {
	ip, _ := reqctx.ClientIP(ctx)
	ua := reqctx.UserAgent(ctx)
	// Checked before the new session exists, so it does not match itself.
	unfamiliar, err := s.repo.unfamiliarSignIn(ctx, tx, userID, ua, ip)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.createSession(ctx, tx, userID, ua, ip, origin.From(ctx), s.sessionMaxAge, passkeyID)
	if err != nil {
		return nil, err
	}
	if unfamiliar {
		if err := newSignInNotice(ctx, tx, userID, sess.ID, ua, ip); err != nil {
			return nil, err
		}
	}
	plain, hash, err := NewOpaqueToken()
	if err != nil {
		return nil, err
	}
	exp, err := s.repo.InsertRefreshToken(ctx, tx, sess.ID, hash, s.refreshTTL)
	if err != nil {
		return nil, err
	}
	if err := users.TouchLogin(ctx, tx, userID); err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.User(userID, "auth.login_succeeded").
		Target("session", sess.ID.String()).With("method", method)); err != nil {
		return nil, err
	}
	return &TokenPair{RefreshToken: plain, RefreshExpiresAt: exp, SessionID: sess.ID}, nil
}

// StartSessionTx signs userID in inside tx, for flows that authenticate
// the user some other way than a password (a scratch card activation,
// ADR-0031). method is recorded in the audit event. The access token is
// signed before tx commits; it is useless if tx rolls back, because the
// session it names does not exist.
func (s *Service) StartSessionTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, method string) (*TokenPair, error) {
	pair, err := s.startSession(ctx, tx, userID, method)
	if err != nil {
		return nil, err
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	return pair, nil
}

// RevokeSessionsTx ends every session of userID inside tx.
func (s *Service) RevokeSessionsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, reason string) (int64, error) {
	return s.repo.RevokeAllSessions(ctx, tx, userID, reason)
}

// RemovePasskeysTx deletes every passkey of userID inside tx and audits it
// (auth.passkeys_removed, attributed to actorID) with reason, for a change
// outside this package after which the passkeys cannot be trusted: a card
// reset, where whoever knew the card number may have added their own. The
// caller holds the users row lock.
func (s *Service) RemovePasskeysTx(ctx context.Context, tx pgx.Tx, userID, actorID uuid.UUID, reason string) (int64, error) {
	return s.removePasskeys(ctx, tx, userID, audit.User(actorID, "auth.passkeys_removed"), reason)
}

func (s *Service) issueAccess(pair *TokenPair, userID uuid.UUID) error {
	tok, exp, err := s.tokens.Issue(userID, pair.SessionID)
	if err != nil {
		return err
	}
	pair.AccessToken, pair.AccessExpiresAt = tok, exp
	return nil
}

// VerifyMFA completes a login with a TOTP code or a recovery code.
func (s *Service) VerifyMFA(ctx context.Context, mfaToken, code string) (*TokenPair, error) {
	if err := s.hit(ctx, ruleMFAVerifyIP, ipKey(ctx)); err != nil {
		return nil, err
	}
	hash, err := HashOpaqueToken(mfaToken)
	if err != nil {
		return nil, ErrInvalidMFAToken
	}
	// Count the guess against the account before checking it (atomically,
	// so concurrent guesses cannot all pass). A correct code resets the
	// counter.
	owner, found, err := s.repo.challengeOwner(ctx, s.pool, hash)
	if err != nil {
		return nil, err
	}
	if !found {
		s.observe("mfa_verify", "failed")
		return nil, ErrInvalidMFAToken
	}
	userKey := "user:" + owner.String()
	if err := s.hit(ctx, ruleMFAFailuresUser, userKey); err != nil {
		s.observe("mfa_verify", "rate_limited")
		return nil, err
	}
	var pair *TokenPair
	var userID uuid.UUID
	var outcome error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first, then the challenge (the lock order of
		// claim.go). A claim, a reset or a password change deletes the
		// account's challenges under that lock: the password this challenge
		// stands for is not the account's any more, and a challenge that is
		// gone is an invalid one.
		u, err := users.GetByIDForUpdate(ctx, tx, owner)
		if errors.Is(err, users.ErrNotFound) {
			outcome = ErrInvalidMFAToken
			return nil
		}
		if err != nil {
			return err
		}
		c, err := s.repo.lockChallenge(ctx, tx, hash)
		if err != nil {
			return err
		}
		if c == nil || !c.Valid || c.UserID != owner {
			outcome = ErrInvalidMFAToken
			return nil
		}
		if u.Status == users.StatusSuspended || u.Status == users.StatusDeleted {
			outcome = ErrInvalidMFAToken
			return s.repo.completeChallenge(ctx, tx, c.ID)
		}
		t, err := s.repo.lockTOTP(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if t == nil || !t.Enabled {
			outcome = ErrInvalidMFAToken
			return s.repo.completeChallenge(ctx, tx, c.ID)
		}
		method, ok, err := s.checkSecondFactor(ctx, tx, u.ID, t, code)
		if err != nil {
			return err
		}
		if !ok {
			attempts, err := s.repo.failChallenge(ctx, tx, c.ID)
			if err != nil {
				return err
			}
			outcome = ErrInvalidMFACode
			// The failed attempt is committed (attempt counter, audit).
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.mfa_failed"}.
				Target("user", u.ID.String()).With("attempts", attempts))
		}
		if err := s.repo.completeChallenge(ctx, tx, c.ID); err != nil {
			return err
		}
		userID = u.ID
		pair, err = s.startSession(ctx, tx, u.ID, "password+"+method)
		return err
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		s.observe("mfa_verify", "failed")
		return nil, outcome
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	if err := s.limiter.Reset(ctx, ruleMFAFailuresUser, userKey); err != nil {
		s.log.WarnContext(ctx, "could not reset second-factor failure counter", slog.String("error", err.Error()))
	}
	s.observe("mfa_verify", "succeeded")
	return pair, nil
}

// checkSecondFactor validates a TOTP code (consuming its time step) or a
// recovery code (consuming the code) inside tx.
func (s *Service) checkSecondFactor(ctx context.Context, tx pgx.Tx, userID uuid.UUID, t *totpRow, code string) (string, bool, error) {
	if n := NormalizeRecoveryCode(code); n != "" {
		ok, err := s.repo.useRecoveryCode(ctx, tx, userID, HashRecoveryCode(n))
		return "recovery_code", ok, err
	}
	secret, err := s.box.Open(userID, t.Sealed)
	if err != nil {
		return "", false, err
	}
	step, ok := ValidateTOTP(secret, code, s.now(), t.LastUsedStep)
	if !ok {
		return "totp", false, nil
	}
	if err := s.repo.useTOTPStep(ctx, tx, userID, step, false); err != nil {
		return "totp", false, err
	}
	return "totp", true, nil
}

// Refresh rotates a refresh token. Presenting an already used token (other
// than an immediate retry) revokes the whole session: either the client or
// an attacker holds a stolen copy, and we cannot tell which.
func (s *Service) Refresh(ctx context.Context, token string) (*TokenPair, error) {
	return s.refresh(ctx, token, false)
}

// RefreshCookie is Refresh for a browser that keeps the token in an HttpOnly
// cookie (ADR-0029). A browser drops a response, Set-Cookie included, when
// the page navigates while the refresh is in flight: the rotation commits but
// the cookie keeps the old token. So within the race window, and only while
// the successor is still unused, the old token is accepted once more: the
// unused successor is deleted and a new one issued. A successor that was
// already used means the chain moved on, and the request fails as before.
func (s *Service) RefreshCookie(ctx context.Context, token string) (*TokenPair, error) {
	return s.refresh(ctx, token, true)
}

func (s *Service) refresh(ctx context.Context, token string, retryRace bool) (*TokenPair, error) {
	if err := s.hit(ctx, ruleRefreshIP, ipKey(ctx)); err != nil {
		return nil, err
	}
	hash, err := HashOpaqueToken(token)
	if err != nil {
		return nil, ErrInvalidRefreshToken
	}
	var pair *TokenPair
	var userID uuid.UUID
	var result string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		st, err := s.repo.lockRefreshToken(ctx, tx, hash)
		if err != nil {
			return err
		}
		switch {
		case st == nil || !st.SessionActive:
			result = "invalid"
			return nil
		case st.Used && st.UsedWithinRace:
			result = "race"
			if !retryRace {
				return nil
			}
			ok, err := s.repo.dropUnusedSuccessor(ctx, tx, st.SessionID, st.TokenID)
			if err != nil || !ok {
				return err
			}
			result = "race_retried"
		case st.Used:
			result = "reused"
			revoked, err := s.repo.RevokeSession(ctx, tx, st.SessionID, ReasonRefreshTokenReuse)
			if err != nil {
				return err
			}
			// Once per session: the account owner may be the victim of a
			// stolen token, and should know a session was ended.
			if revoked {
				if _, err := notifications.Notify(ctx, tx, st.UserID, notifications.RefreshTokenReused, st.SessionID.String(),
					map[string]string{"occurred_at": time.Now().UTC().Format(time.RFC3339)}); err != nil {
					return err
				}
			}
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.refresh_token_reused"}.
				Target("session", st.SessionID.String()).With("user_id", st.UserID.String()))
		case st.Expired:
			result = "expired"
			return nil
		}
		u, err := users.GetByID(ctx, tx, st.UserID)
		if err != nil {
			return err
		}
		if u.Status == users.StatusSuspended || u.Status == users.StatusDeleted {
			result = "inactive_account"
			_, err := s.repo.RevokeSession(ctx, tx, st.SessionID, ReasonAccountSuspended)
			return err
		}
		if result != "race_retried" {
			if err := s.repo.markRefreshTokenUsed(ctx, tx, st.TokenID); err != nil {
				return err
			}
		}
		plain, newHash, err := NewOpaqueToken()
		if err != nil {
			return err
		}
		exp, err := s.repo.InsertRefreshToken(ctx, tx, st.SessionID, newHash, s.refreshTTL)
		if err != nil {
			return err
		}
		if err := s.repo.touchSession(ctx, tx, st.SessionID, origin.From(ctx)); err != nil {
			return err
		}
		if result != "race_retried" {
			result = "succeeded"
		}
		userID = u.ID
		pair = &TokenPair{RefreshToken: plain, RefreshExpiresAt: exp, SessionID: st.SessionID}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.observe("refresh", result)
	if result != "succeeded" && result != "race_retried" {
		return nil, ErrInvalidRefreshToken
	}
	if err := s.issueAccess(pair, userID); err != nil {
		return nil, err
	}
	return pair, nil
}

// Authenticate verifies an access token and loads the principal. The
// session and account are checked on every request, so logout, revocation
// and suspension take effect immediately rather than when the token expires.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (*authctx.Principal, error) {
	uid, sid, err := s.tokens.Parse(accessToken)
	if err != nil {
		return nil, ErrInvalidAccessToken
	}
	row, err := s.repo.loadPrincipal(ctx, s.pool, uid, sid)
	if err != nil {
		return nil, err
	}
	if row == nil || !row.Active ||
		(row.Status != string(users.StatusActive) && row.Status != string(users.StatusPendingVerification)) {
		return nil, ErrInvalidAccessToken
	}
	perms, err := s.perms.UserPermissions(ctx, s.pool, uid)
	if err != nil {
		return nil, err
	}
	if err := s.repo.touchSession(ctx, s.pool, sid, origin.From(ctx)); err != nil {
		s.log.WarnContext(ctx, "could not update session activity", slog.String("error", err.Error()))
	}
	return &authctx.Principal{UserID: uid, SessionID: sid, Email: row.Email, Status: row.Status,
		MFAEnabled: row.MFAEnabled, PasskeySession: row.PasskeySession, Permissions: perms}, nil
}

// Logout revokes the caller's current session.
func (s *Service) Logout(ctx context.Context, p *authctx.Principal) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.repo.RevokeSession(ctx, tx, p.SessionID, ReasonLogout); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.logout").Target("session", p.SessionID.String()))
	})
}

// VerifyEmail consumes an e-mail verification token (the link). It confirms
// the address and nothing else: nobody is signed in, and the password and
// the sessions stay as they are (ADR-0031, amendment of 2026-12-13, says
// why the link does not claim the account as a code does). The code that
// came with the link stops working.
func (s *Service) VerifyEmail(ctx context.Context, token string) error {
	if err := s.hit(ctx, ruleTokenIP, ipKey(ctx)); err != nil {
		return err
	}
	hash, err := HashOpaqueToken(token)
	if err != nil {
		return ErrInvalidToken
	}
	// Read first, so that the transaction can take the users row before the
	// token (the lock order of claim.go).
	uid, ok, err := s.repo.peekVerificationToken(ctx, s.pool, hash)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidToken
	}
	var outcome error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := users.GetByIDForUpdate(ctx, tx, uid); err != nil {
			if errors.Is(err, users.ErrNotFound) {
				outcome = ErrInvalidToken
				return nil
			}
			return err
		}
		got, ok, err := s.repo.consumeVerificationToken(ctx, tx, hash)
		if err != nil {
			return err
		}
		if !ok || got != uid {
			outcome = ErrInvalidToken
			return nil
		}
		if err := users.MarkEmailVerified(ctx, tx, uid); err != nil {
			if errors.Is(err, users.ErrInvalidState) {
				outcome = ErrInvalidToken
				return nil
			}
			return err
		}
		// The code of the same e-mail has nothing left to confirm. Left
		// live, it would sign in whoever reads the mailbox afterwards.
		if _, err := consumeAccountCodes(ctx, tx, uid, CodePurposeVerifyEmail); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(uid, "auth.email_verified").Target("user", uid.String()))
	})
	if err != nil {
		return err
	}
	return outcome
}

// ResendVerification sends a new verification e-mail to an unverified caller.
func (s *Service) ResendVerification(ctx context.Context, p *authctx.Principal) error {
	if err := s.hit(ctx, ruleResendUser, "user:"+p.UserID.String()); err != nil {
		return err
	}
	u, err := users.GetByID(ctx, s.pool, p.UserID)
	if err != nil {
		return err
	}
	if u.EmailVerified() {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return enqueueEmail(ctx, tx, KindSendVerificationEmail, userPayload{UserID: u.ID}, "")
	})
}

// ForgotPassword sends a reset link if the address belongs to an account
// that may sign in. It reports success in every case.
func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	if err := s.hit(ctx, ruleForgotIP, ipKey(ctx)); err != nil {
		return err
	}
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return nil
	}
	if err := s.hit(ctx, ruleForgotEmail, "email:"+norm); err != nil {
		return err
	}
	u, err := users.GetByEmail(ctx, s.pool, norm)
	if errors.Is(err, users.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if u.Status != users.StatusActive && u.Status != users.StatusPendingVerification {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := enqueueEmail(ctx, tx, KindSendResetEmail, resetPayload{UserID: u.ID, Purpose: PurposeReset}, ""); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.password_reset_requested"}.
			Target("user", u.ID.String()))
	})
}

// ResetPassword sets a new password with a reset or invitation token. It
// also confirms the e-mail address (the token proves inbox control) and
// signs out every session.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string) error {
	if err := s.hit(ctx, ruleTokenIP, ipKey(ctx)); err != nil {
		return err
	}
	hash, err := HashOpaqueToken(token)
	if err != nil {
		return ErrInvalidToken
	}
	uid, ok, err := s.repo.peekResetToken(ctx, s.pool, hash)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidToken
	}
	u, err := users.GetByID(ctx, s.pool, uid)
	if err != nil {
		return err
	}
	if u.Status != users.StatusActive && u.Status != users.StatusPendingVerification {
		return ErrInvalidToken
	}
	if err := validateNewPassword(newPassword, u.Email, "new_password"); err != nil {
		return err
	}
	newHash, err := s.hasher.Hash(ctx, newPassword)
	if err != nil {
		return err
	}
	var outcome error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first, then the token (the lock order of claim.go).
		locked, err := users.GetByIDForUpdate(ctx, tx, uid)
		if err != nil {
			return err
		}
		got, purpose, ok, err := s.repo.consumeResetToken(ctx, tx, hash)
		if err != nil {
			return err
		}
		if !ok || got != uid {
			outcome = ErrInvalidToken
			return nil
		}
		if locked.Status != users.StatusActive && locked.Status != users.StatusPendingVerification {
			outcome = ErrInvalidToken
			return nil
		}
		return s.applyPasswordReset(ctx, tx, locked, newHash, purpose, "link")
	})
	if err != nil {
		return err
	}
	if outcome != nil {
		return outcome
	}
	if err := s.limiter.Reset(ctx, ruleLoginFailures, emailKey(u.Email, u.Email)); err != nil {
		s.log.WarnContext(ctx, "could not reset login failure counter", slog.String("error", err.Error()))
	}
	return nil
}

// applyPasswordReset sets a reset (or invited) account's new password,
// confirms its address and signs out every session. locked is the account,
// locked by tx, active or pending verification; method is "link" or
// "code".
func (s *Service) applyPasswordReset(ctx context.Context, tx pgx.Tx, locked *users.User, newHash, purpose, method string) error {
	uid := locked.ID
	if err := users.SetPasswordHash(ctx, tx, uid, newHash); err != nil {
		return err
	}
	// Whoever set up a never-verified account did not prove control of
	// the inbox: drop any second factor they enrolled, so a
	// pre-registered account cannot lock out the address's owner.
	unverified := locked.Status == users.StatusPendingVerification
	if unverified {
		if err := s.repo.deleteTOTP(ctx, tx, uid); err != nil {
			return err
		}
	}
	// A sign-in that passed the old password and waits for its second
	// factor must not be completed after the reset.
	if err := s.repo.deleteChallenges(ctx, tx, uid); err != nil {
		return err
	}
	if err := users.MarkEmailVerified(ctx, tx, uid); err != nil {
		return err
	}
	n, err := s.repo.RevokeAllSessions(ctx, tx, uid, ReasonPasswordReset)
	if err != nil {
		return err
	}
	// An invitation sets the first password; a reset replaces one.
	if purpose == PurposeReset {
		if err := securityNotice(ctx, tx, uid, notifications.PasswordChanged); err != nil {
			return err
		}
	}
	// Whoever knew the old password may have added a passkey of their own
	// with it (ADR-0043). Audited before the reset itself: audit.Record
	// holds the audit chain lock until tx ends.
	if _, err := s.removePasskeys(ctx, tx, uid, audit.User(uid, "auth.passkeys_removed"), "password_reset"); err != nil {
		return err
	}
	for _, h := range s.resetHooks {
		if err := h.PasswordReset(ctx, tx, uid); err != nil {
			return err
		}
	}
	return audit.Record(ctx, tx, audit.User(uid, "auth.password_reset_completed").Target("user", uid.String()).
		With("purpose", purpose).With("method", method).With("sessions_revoked", n).With("was_unverified", unverified))
}

// ChangePassword replaces the caller's password and signs out every other
// session.
func (s *Service) ChangePassword(ctx context.Context, p *authctx.Principal, current, next string) error {
	if err := s.hit(ctx, rulePasswordUser, "user:"+p.UserID.String()); err != nil {
		return err
	}
	verified, err := s.verifyPassword(ctx, p, current)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			s.passwordChangeFailed(ctx, p, "wrong_password")
		}
		return err
	}
	if current == next {
		return ErrSamePassword
	}
	if err := validateNewPassword(next, p.Email, "new_password"); err != nil {
		return err
	}
	hash, err := s.hasher.Hash(ctx, next)
	if err != nil {
		return err
	}
	err = s.applyPasswordChange(ctx, p, verified, hash)
	if errors.Is(err, ErrInvalidCredentials) {
		s.passwordChangeFailed(ctx, p, "credentials_changed")
	}
	return err
}

// applyPasswordChange stores newHash as the caller's password and signs out
// the other sessions. verifiedHash is the stored hash the current password
// was checked against, before the transaction. Under the users row lock the
// caller's session must still be active (else ErrInvalidAccessToken) and the
// account must still have verifiedHash (else ErrInvalidCredentials): after a
// claim or a reset by someone else, a request that was authenticated just
// before must not put the old holder's password back and sign the new owner
// out.
func (s *Service) applyPasswordChange(ctx context.Context, p *authctx.Principal, verifiedHash, newHash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		if locked.PasswordHash != verifiedHash {
			return ErrInvalidCredentials
		}
		if err := users.SetPasswordHash(ctx, tx, p.UserID, newHash); err != nil {
			return err
		}
		// A sign-in that passed the old password and waits for its second
		// factor must not be completed after the change.
		if err := s.repo.deleteChallenges(ctx, tx, p.UserID); err != nil {
			return err
		}
		n, err := s.repo.RevokeOtherSessions(ctx, tx, p.UserID, p.SessionID, ReasonPasswordChanged)
		if err != nil {
			return err
		}
		if err := securityNotice(ctx, tx, p.UserID, notifications.PasswordChanged); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.password_changed").Target("user", p.UserID.String()).
			With("sessions_revoked", n))
	})
}

// requireLiveSession returns ErrInvalidAccessToken when the caller's session
// ended after the request was authenticated. Every operation in which a
// signed-in caller writes the account's credentials (password, second
// factor, the account itself) calls it under the users row lock. A claim or
// a reset by someone else revokes the sessions under that lock, so a request
// that was authenticated just before cannot write afterwards.
func (s *Service) requireLiveSession(ctx context.Context, tx pgx.Tx, p *authctx.Principal) error {
	active, err := s.repo.sessionActive(ctx, tx, p.UserID, p.SessionID)
	if err != nil {
		return err
	}
	if !active {
		return ErrInvalidAccessToken
	}
	return nil
}

// passwordChangeFailed records a refused password change: the current
// password was wrong, or it stopped being the account's password while the
// request was running.
func (s *Service) passwordChangeFailed(ctx context.Context, p *authctx.Principal, reason string) {
	e := audit.User(p.UserID, "auth.password_change_failed").Target("user", p.UserID.String()).With("reason", reason)
	if err := s.recordStandalone(ctx, e); err != nil {
		s.log.ErrorContext(ctx, "audit of failed password change failed", slog.String("error", err.Error()))
	}
}

// ListOwnSessions returns the caller's active sessions.
func (s *Service) ListOwnSessions(ctx context.Context, p *authctx.Principal) ([]Session, error) {
	return s.repo.ListActiveSessions(ctx, s.pool, p.UserID)
}

// RevokeOwnSession signs out one of the caller's sessions.
func (s *Service) RevokeOwnSession(ctx context.Context, p *authctx.Principal, sessionID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM user_sessions WHERE id = $1 AND revoked_at IS NULL`, sessionID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != p.UserID) {
			return ErrSessionNotFound
		}
		if err != nil {
			return err
		}
		if _, err := s.repo.RevokeSession(ctx, tx, sessionID, ReasonUserRevoked); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.session_revoked").Target("session", sessionID.String()))
	})
}

// checkTarget applies the admin privilege hierarchy for session management.
func (s *Service) checkTarget(ctx context.Context, db database.DBTX, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) error {
	if !actor.Has(perm) {
		return ErrForbidden
	}
	if target == actor.UserID {
		return ErrSelfAction
	}
	if _, err := users.GetByID(ctx, db, target); err != nil {
		return err
	}
	perms, err := s.perms.UserPermissions(ctx, db, target)
	if err != nil {
		return err
	}
	if !actor.HasAll(perms) {
		return ErrForbidden
	}
	return nil
}

// AdminListSessions lists another user's active sessions.
func (s *Service) AdminListSessions(ctx context.Context, actor *authctx.Principal, target uuid.UUID) ([]Session, error) {
	if err := s.checkTarget(ctx, s.pool, actor, target, permSessionsRead); err != nil {
		return nil, err
	}
	return s.repo.ListActiveSessions(ctx, s.pool, target)
}

// AdminRevokeSessions signs another user out everywhere.
func (s *Service) AdminRevokeSessions(ctx context.Context, actor *authctx.Principal, target uuid.UUID) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.checkTarget(ctx, tx, actor, target, permSessionsRevoke); err != nil {
			return err
		}
		var err error
		n, err = s.repo.RevokeAllSessions(ctx, tx, target, ReasonAdminRevoked)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.sessions_revoked").
			Target("user", target.String()).With("sessions_revoked", n))
	})
	return n, err
}

// InviteUser creates an account without a password and e-mails an
// invitation to choose one (CreateUser without a password).
func (s *Service) InviteUser(ctx context.Context, actor *authctx.Principal, email string) (*users.User, error) {
	return s.CreateUser(ctx, actor, NewUser{Email: email})
}

// Invite creates an account without a password, with the default role, and
// queues the invitation to choose one, in tx. email must be normalised
// (users.NormalizeEmail). The caller authorises and audits (administrators,
// resellers inviting their customers). An existing address is
// users.ErrEmailTaken: existing accounts are never taken over.
func (s *Service) Invite(ctx context.Context, tx pgx.Tx, email string, invitedBy uuid.UUID) (*users.User, error) {
	u, err := users.Create(ctx, tx, email, users.NoPassword)
	if err != nil {
		return nil, err
	}
	if err := s.roles.GrantRole(ctx, tx, u.ID, s.defaultRole, &invitedBy); err != nil {
		return nil, err
	}
	if err := enqueueEmail(ctx, tx, KindSendResetEmail, resetPayload{UserID: u.ID, Purpose: PurposeInvite}, ""); err != nil {
		return nil, err
	}
	return u, nil
}

// DeleteOwnAccount anonymises the caller's account after confirming the
// password and, when two-factor is enabled, a current second factor.
func (s *Service) DeleteOwnAccount(ctx context.Context, p *authctx.Principal, password, code string) error {
	if err := s.hit(ctx, ruleAccountDeleteUsr, "user:"+p.UserID.String()); err != nil {
		return err
	}
	if err := s.checkPassword(ctx, p, password); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first (the lock order of claim.go). A request that
		// was authenticated just before the account was claimed or reset by
		// someone else must not delete it for its new owner: the caller's
		// session has to be active still.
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
		if t != nil && t.Enabled {
			_, ok, err := s.checkSecondFactor(ctx, tx, p.UserID, t, code)
			if err != nil {
				return err
			}
			if !ok {
				return ErrInvalidMFACode
			}
		}
		return s.accounts.DeleteAccount(ctx, tx, p.UserID, audit.User(p.UserID, "users.self_deleted").Target("user", p.UserID.String()))
	})
}

// validateNewPassword applies the policy and reports violations under the
// request field name.
func validateNewPassword(password, email, field string) error {
	err := ValidatePassword(password, email)
	var ve *users.ValidationError
	if errors.As(err, &ve) {
		for i := range ve.Fields {
			ve.Fields[i].Field = field
		}
	}
	return err
}

// newSignInNotice tells the user about a sign-in from a device or network
// the account has not used recently (Repository.unfamiliarSignIn).
func newSignInNotice(ctx context.Context, tx pgx.Tx, userID, sessionID uuid.UUID, userAgent string, ip netip.Addr) error {
	addr, device := "unknown", "unknown"
	if ip.IsValid() {
		addr = ip.Unmap().String()
	}
	if userAgent != "" {
		device = userAgent
	}
	_, err := notifications.Notify(ctx, tx, userID, notifications.NewSignIn, sessionID.String(), map[string]string{
		"occurred_at": time.Now().UTC().Format(time.RFC3339), "ip": addr, "device": device,
	})
	return err
}

// securityNotice tells the user about a change to their credentials, in the
// transaction of the change (delivery happens later, by a job).
func securityNotice(ctx context.Context, tx pgx.Tx, userID uuid.UUID, t notifications.Template) error {
	_, err := notifications.Notify(ctx, tx, userID, t, uuid.NewString(), map[string]string{
		"occurred_at": time.Now().UTC().Format(time.RFC3339),
	})
	return err
}
