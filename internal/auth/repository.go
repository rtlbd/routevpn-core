package auth

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Session revocation reasons (must match user_sessions_revoked_reason_valid).
const (
	ReasonLogout            = "logout"
	ReasonUserRevoked       = "user_revoked"
	ReasonAdminRevoked      = "admin_revoked"
	ReasonPasswordChanged   = "password_changed"
	ReasonPasswordReset     = "password_reset"
	ReasonRefreshTokenReuse = "refresh_token_reuse"
	ReasonAccountSuspended  = "account_suspended"
	ReasonAccountDeleted    = "account_deleted"
	ReasonMFAEnabled        = "mfa_enabled"
	ReasonMFADisabled       = "mfa_disabled"
)

// Token purposes for password_reset_tokens.
const (
	PurposeReset  = "reset"
	PurposeInvite = "invite"
)

// Session is one login on one device.
type Session struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	CreatedAt     time.Time
	LastSeenAt    time.Time
	ExpiresAt     time.Time
	RevokedAt     *time.Time
	RevokedReason string
	UserAgent     string
	IP            string
	// Country and City: the sign-in location as reported by Cloudflare
	// (ADR-0049); "" when unknown or through a node.
	Country string
	City    string
	// LastIP, LastCountry, LastCity and LastLocationAt: the latest seen
	// address and location, refreshed with LastSeenAt (touchSession).
	LastIP         string
	LastCountry    string
	LastCity       string
	LastLocationAt *time.Time
}

// Repository implements auth persistence. It satisfies users.AccountRevoker.
type Repository struct{}

func ipArg(ip netip.Addr) *string {
	if !ip.IsValid() {
		return nil
	}
	s := ip.String()
	return &s
}

func strArg(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// CreateSession starts a session that ends at most maxAge from now. The
// sign-in location is the request's origin in ctx (origin.From).
func (r Repository) CreateSession(ctx context.Context, db database.DBTX, userID uuid.UUID, userAgent string, ip netip.Addr, maxAge time.Duration) (*Session, error) {
	return r.createSession(ctx, db, userID, userAgent, ip, origin.From(ctx), maxAge, nil)
}

// createSession is CreateSession for a session started with a passkey
// (passkeyID not nil), which counts as two-factor authentication while the
// passkey exists (ADR-0043). from is the request's origin: its country and
// city are the sign-in location and the first latest-seen values
// (ADR-0049).
func (Repository) createSession(ctx context.Context, db database.DBTX, userID uuid.UUID, userAgent string, ip netip.Addr,
	from origin.Origin, maxAge time.Duration, passkeyID *uuid.UUID) (*Session, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	var s Session
	err = db.QueryRow(ctx, `
		INSERT INTO user_sessions (id, user_id, expires_at, user_agent, ip, passkey_id, country, city,
		                           last_ip, last_country, last_city, last_location_at)
		VALUES ($1, $2, now() + make_interval(secs => $3::float8), $4, $5::inet, $6, $7, $8,
		        $5::inet, $7, $8, CASE WHEN $9 THEN now() END)
		RETURNING id, user_id, created_at, last_seen_at, expires_at`,
		id, userID, maxAge.Seconds(), strArg(userAgent), ipArg(ip), passkeyID, from.CountryArg(), from.CityArg(),
		from.HasLocation(),
	).Scan(&s.ID, &s.UserID, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("auth: create session: %w", err)
	}
	return &s, nil
}

// familiarWindow is how far back sessions count as the account's known
// devices and networks for new sign-in notices.
const familiarWindow = 90 * 24 * time.Hour

// unfamiliarSignIn reports whether a sign-in with this user agent and
// address is unlike every session of the account started in the last
// familiarWindow: no session with the same user agent from the same /24
// (IPv4) or /48 (IPv6). An unknown address matches on the user agent alone.
// The account's first sign-in (no earlier session) is not unfamiliar: there
// is nothing to compare it with, and the owner has just verified the
// address or accepted an invitation.
func (Repository) unfamiliarSignIn(ctx context.Context, db database.DBTX, userID uuid.UUID, userAgent string, ip netip.Addr) (bool, error) {
	var hasAny, familiar bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM user_sessions WHERE user_id = $1),
		       EXISTS (SELECT 1 FROM user_sessions s
		               WHERE s.user_id = $1 AND s.created_at > now() - make_interval(secs => $4::float8)
		                 AND s.user_agent IS NOT DISTINCT FROM $2
		                 AND (s.ip IS NULL OR $3::inet IS NULL
		                      OR s.ip <<= set_masklen($3::inet, CASE family($3::inet) WHEN 4 THEN 24 ELSE 48 END)))`,
		userID, strArg(userAgent), ipArg(ip), familiarWindow.Seconds()).Scan(&hasAny, &familiar)
	if err != nil {
		return false, fmt.Errorf("auth: compare sign-in with earlier sessions: %w", err)
	}
	return hasAny && !familiar, nil
}

// InsertRefreshToken stores a refresh token hash for a session. The token
// never outlives its session.
func (Repository) InsertRefreshToken(ctx context.Context, db database.DBTX, sessionID uuid.UUID, hash []byte, ttl time.Duration) (time.Time, error) {
	var exp time.Time
	err := db.QueryRow(ctx, `
		INSERT INTO refresh_tokens (session_id, token_hash, expires_at)
		SELECT $1, $2, LEAST(now() + make_interval(secs => $3::float8), s.expires_at)
		FROM user_sessions s WHERE s.id = $1
		RETURNING expires_at`, sessionID, hash, ttl.Seconds()).Scan(&exp)
	if err != nil {
		return time.Time{}, fmt.Errorf("auth: insert refresh token: %w", err)
	}
	return exp, nil
}

// refreshState is a refresh token joined with its session, evaluated
// against the database clock.
type refreshState struct {
	TokenID        uuid.UUID
	SessionID      uuid.UUID
	UserID         uuid.UUID
	Used           bool
	UsedWithinRace bool
	Expired        bool
	SessionActive  bool
}

// raceWindow tolerates a client that sends the same refresh token twice in
// quick succession (e.g. a retried request): the second request fails
// without being treated as token theft.
const raceWindow = 2 * time.Second

// lockRefreshToken loads a refresh token and its session FOR UPDATE.
func (Repository) lockRefreshToken(ctx context.Context, tx pgx.Tx, hash []byte) (*refreshState, error) {
	var st refreshState
	err := tx.QueryRow(ctx, `
		SELECT rt.id, rt.session_id, s.user_id,
		       rt.used_at IS NOT NULL,
		       rt.used_at IS NOT NULL AND rt.used_at > now() - make_interval(secs => $2::float8),
		       rt.expires_at <= now(),
		       s.revoked_at IS NULL AND s.expires_at > now()
		FROM refresh_tokens rt JOIN user_sessions s ON s.id = rt.session_id
		WHERE rt.token_hash = $1
		FOR UPDATE OF rt, s`, hash, raceWindow.Seconds(),
	).Scan(&st.TokenID, &st.SessionID, &st.UserID, &st.Used, &st.UsedWithinRace, &st.Expired, &st.SessionActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: lock refresh token: %w", err)
	}
	return &st, nil
}

func (Repository) markRefreshTokenUsed(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE refresh_tokens SET used_at = now() WHERE id = $1 AND used_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("auth: use refresh token: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("auth: refresh token already used")
	}
	return nil
}

// dropUnusedSuccessor deletes the unused successor of the used token usedID,
// for RefreshCookie. It deletes nothing, and reports false, when a token of
// the session was used at or after usedID: the chain has moved on. The caller
// holds the session row lock.
func (Repository) dropUnusedSuccessor(ctx context.Context, tx pgx.Tx, sessionID, usedID uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM refresh_tokens
		WHERE session_id = $1 AND used_at IS NULL
		  AND NOT EXISTS (
		      SELECT 1 FROM refresh_tokens later, refresh_tokens used
		      WHERE used.id = $2 AND later.session_id = $1 AND later.id <> $2
		        AND later.used_at IS NOT NULL AND later.used_at >= used.used_at)`,
		sessionID, usedID)
	if err != nil {
		return false, fmt.Errorf("auth: drop unused refresh token: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RevokeSession revokes one active session; it reports whether it was active.
func (Repository) RevokeSession(ctx context.Context, db database.DBTX, sessionID uuid.UUID, reason string) (bool, error) {
	tag, err := db.Exec(ctx, `
		UPDATE user_sessions SET revoked_at = now(), revoked_reason = $2
		WHERE id = $1 AND revoked_at IS NULL`, sessionID, reason)
	if err != nil {
		return false, fmt.Errorf("auth: revoke session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RevokeAllSessions revokes every active session of a user
// (users.AccountRevoker).
func (Repository) RevokeAllSessions(ctx context.Context, db database.DBTX, userID uuid.UUID, reason string) (int64, error) {
	return revokeSessions(ctx, db, userID, uuid.Nil, reason)
}

// RevokeOtherSessions revokes every active session except keep.
func (Repository) RevokeOtherSessions(ctx context.Context, db database.DBTX, userID, keep uuid.UUID, reason string) (int64, error) {
	return revokeSessions(ctx, db, userID, keep, reason)
}

func revokeSessions(ctx context.Context, db database.DBTX, userID, keep uuid.UUID, reason string) (int64, error) {
	tag, err := db.Exec(ctx, `
		UPDATE user_sessions SET revoked_at = now(), revoked_reason = $3
		WHERE user_id = $1 AND revoked_at IS NULL AND id <> $2`, userID, keep, reason)
	if err != nil {
		return 0, fmt.Errorf("auth: revoke sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ForgetSessionLocations erases what the account's sessions recorded about
// where it was (users.AccountRevoker, ADR-0049): the sign-in country and
// city and the latest address and location. Used when an account is
// deleted; the sessions' ip and user_agent are kept as before.
func (Repository) ForgetSessionLocations(ctx context.Context, db database.DBTX, userID uuid.UUID) error {
	if _, err := db.Exec(ctx, `
		UPDATE user_sessions SET country = NULL, city = NULL, last_ip = NULL, last_country = NULL, last_city = NULL,
			last_location_at = NULL
		WHERE user_id = $1 AND (country IS NOT NULL OR city IS NOT NULL OR last_ip IS NOT NULL OR last_country IS NOT NULL
			OR last_city IS NOT NULL OR last_location_at IS NOT NULL)`, userID); err != nil {
		return fmt.Errorf("auth: forget session locations: %w", err)
	}
	return nil
}

// PurgeCredentials removes 2FA material and pending single-use tokens
// (users.AccountRevoker), used when an account is deleted.
func (Repository) PurgeCredentials(ctx context.Context, db database.DBTX, userID uuid.UUID) error {
	for _, q := range []string{
		`DELETE FROM user_totp WHERE user_id = $1`,
		`DELETE FROM user_recovery_codes WHERE user_id = $1`,
		`DELETE FROM email_verification_tokens WHERE user_id = $1`,
		`DELETE FROM password_reset_tokens WHERE user_id = $1`,
		`DELETE FROM mfa_challenges WHERE user_id = $1`,
	} {
		if _, err := db.Exec(ctx, q, userID); err != nil {
			return fmt.Errorf("auth: purge credentials: %w", err)
		}
	}
	return nil
}

// PurgePasskeys deletes every passkey of an account and reports how many it
// deleted (users.AccountRevoker), used when an account is deleted. The
// sessions they started lose them (ON DELETE SET NULL).
func (Repository) PurgePasskeys(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error) {
	return deletePasskeys(ctx, db, userID)
}

// ListActiveSessions returns a user's active sessions, newest first.
func (Repository) ListActiveSessions(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]Session, error) {
	rows, err := db.Query(ctx, `
		SELECT id, user_id, created_at, last_seen_at, expires_at, COALESCE(user_agent, ''), COALESCE(host(ip), ''),
		       COALESCE(country, ''), COALESCE(city, ''), COALESCE(host(last_ip), ''), COALESCE(last_country, ''),
		       COALESCE(last_city, ''), last_location_at
		FROM user_sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()
		ORDER BY created_at DESC LIMIT 100`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list sessions: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) {
		var s Session
		err := r.Scan(&s.ID, &s.UserID, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt, &s.UserAgent, &s.IP,
			&s.Country, &s.City, &s.LastIP, &s.LastCountry, &s.LastCity, &s.LastLocationAt)
		return s, err
	})
}

// principalRow is what authentication needs to know on every request.
type principalRow struct {
	Email      string
	Status     string
	Active     bool
	MFAEnabled bool
	// PasskeySession: the session was started with a passkey that still
	// exists (ON DELETE SET NULL clears it when the passkey is removed).
	PasskeySession bool
}

func (Repository) loadPrincipal(ctx context.Context, db database.DBTX, userID, sessionID uuid.UUID) (*principalRow, error) {
	var p principalRow
	err := db.QueryRow(ctx, `
		SELECT u.email, u.status, s.revoked_at IS NULL AND s.expires_at > now(),
		       EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.enabled_at IS NOT NULL),
		       s.passkey_id IS NOT NULL
		FROM user_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1 AND s.user_id = $2`, sessionID, userID).Scan(&p.Email, &p.Status, &p.Active, &p.MFAEnabled, &p.PasskeySession)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load principal: %w", err)
	}
	return &p, nil
}

// touchSession updates last_seen_at at most every five minutes so that an
// authenticated request does not always cause a write. The same update
// records the request's origin as the latest seen: the address always (when
// known), the country and city only when the request had a location, so a
// request through a node keeps the previous location (ADR-0049 §3).
func (Repository) touchSession(ctx context.Context, db database.DBTX, sessionID uuid.UUID, from origin.Origin) error {
	_, err := db.Exec(ctx, `
		UPDATE user_sessions SET last_seen_at = now(),
		       last_ip          = COALESCE($2::inet, last_ip),
		       last_country     = CASE WHEN $3 THEN $4 ELSE last_country END,
		       last_city        = CASE WHEN $3 THEN $5 ELSE last_city END,
		       last_location_at = CASE WHEN $3 THEN now() ELSE last_location_at END
		WHERE id = $1 AND last_seen_at < now() - interval '5 minutes'`,
		sessionID, from.IPArg(), from.HasLocation(), from.CountryArg(), from.CityArg())
	return err
}

// --- single-use e-mail tokens ---

// replaceVerificationToken stores a new verification token, invalidating
// any unused previous one.
func (Repository) replaceVerificationToken(ctx context.Context, tx pgx.Tx, userID uuid.UUID, hash []byte, ttl time.Duration) error {
	if _, err := tx.Exec(ctx, `DELETE FROM email_verification_tokens WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return fmt.Errorf("auth: clear verification tokens: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO email_verification_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, now() + make_interval(secs => $3::float8))`, userID, hash, ttl.Seconds()); err != nil {
		return fmt.Errorf("auth: insert verification token: %w", err)
	}
	return nil
}

// peekVerificationToken returns the user of a valid unused verification
// token without consuming it, so that the caller can lock the account before
// the token (the lock order of claim.go).
func (Repository) peekVerificationToken(ctx context.Context, db database.DBTX, hash []byte) (uuid.UUID, bool, error) {
	var userID uuid.UUID
	err := db.QueryRow(ctx, `
		SELECT user_id FROM email_verification_tokens
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, hash).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("auth: read verification token: %w", err)
	}
	return userID, true, nil
}

// consumeVerificationTokens ends every unused verification link of an
// account (there is at most one).
func (Repository) consumeVerificationTokens(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE email_verification_tokens SET used_at = now()
		WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return fmt.Errorf("auth: consume verification tokens: %w", err)
	}
	return nil
}

// consumeVerificationToken marks a valid token used and returns its user.
func (Repository) consumeVerificationToken(ctx context.Context, tx pgx.Tx, hash []byte) (uuid.UUID, bool, error) {
	var userID uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE email_verification_tokens SET used_at = now()
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id`, hash).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("auth: consume verification token: %w", err)
	}
	return userID, true, nil
}

func (Repository) replaceResetToken(ctx context.Context, tx pgx.Tx, userID uuid.UUID, purpose string, hash []byte, ttl time.Duration) error {
	if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return fmt.Errorf("auth: clear reset tokens: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO password_reset_tokens (user_id, purpose, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4::float8))`, userID, purpose, hash, ttl.Seconds()); err != nil {
		return fmt.Errorf("auth: insert reset token: %w", err)
	}
	return nil
}

// peekResetToken returns the user of a valid unused reset token without
// consuming it (needed to check the new password against the address).
func (Repository) peekResetToken(ctx context.Context, db database.DBTX, hash []byte) (uuid.UUID, bool, error) {
	var userID uuid.UUID
	err := db.QueryRow(ctx, `
		SELECT user_id FROM password_reset_tokens
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, hash).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("auth: read reset token: %w", err)
	}
	return userID, true, nil
}

func (Repository) consumeResetToken(ctx context.Context, tx pgx.Tx, hash []byte) (uuid.UUID, string, bool, error) {
	var userID uuid.UUID
	var purpose string
	err := tx.QueryRow(ctx, `
		UPDATE password_reset_tokens SET used_at = now()
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id, purpose`, hash).Scan(&userID, &purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", false, nil
	}
	if err != nil {
		return uuid.Nil, "", false, fmt.Errorf("auth: consume reset token: %w", err)
	}
	return userID, purpose, true, nil
}

// --- MFA ---

type totpRow struct {
	Sealed       []byte
	Enabled      bool
	LastUsedStep int64
}

func (Repository) lockTOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*totpRow, error) {
	var r totpRow
	err := tx.QueryRow(ctx, `
		SELECT secret_ciphertext, enabled_at IS NOT NULL, last_used_step
		FROM user_totp WHERE user_id = $1 FOR UPDATE`, userID).Scan(&r.Sealed, &r.Enabled, &r.LastUsedStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: lock totp: %w", err)
	}
	return &r, nil
}

func (Repository) upsertPendingTOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID, sealed []byte) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO user_totp (user_id, secret_ciphertext) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET secret_ciphertext = EXCLUDED.secret_ciphertext,
		    enabled_at = NULL, last_used_step = 0
		WHERE user_totp.enabled_at IS NULL`, userID, sealed)
	if err != nil {
		return fmt.Errorf("auth: store totp: %w", err)
	}
	return nil
}

func (Repository) useTOTPStep(ctx context.Context, tx pgx.Tx, userID uuid.UUID, step int64, enable bool) error {
	q := `UPDATE user_totp SET last_used_step = $2 WHERE user_id = $1 AND last_used_step < $2`
	if enable {
		q = `UPDATE user_totp SET last_used_step = $2, enabled_at = now() WHERE user_id = $1 AND last_used_step < $2`
	}
	tag, err := tx.Exec(ctx, q, userID, step)
	if err != nil {
		return fmt.Errorf("auth: record totp step: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("auth: totp step already used")
	}
	return nil
}

func (Repository) deleteTOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM user_totp WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: delete totp: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: delete recovery codes: %w", err)
	}
	return nil
}

func (Repository) replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID, hashes [][]byte) error {
	if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: clear recovery codes: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_recovery_codes (user_id, code_hash) SELECT $1, unnest($2::bytea[])`, userID, hashes); err != nil {
		return fmt.Errorf("auth: insert recovery codes: %w", err)
	}
	return nil
}

// useRecoveryCode consumes an unused recovery code; it reports success.
func (Repository) useRecoveryCode(ctx context.Context, tx pgx.Tx, userID uuid.UUID, hash []byte) (bool, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE user_recovery_codes SET used_at = now()
		WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, userID, hash)
	if err != nil {
		return false, fmt.Errorf("auth: use recovery code: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (Repository) remainingRecoveryCodes(ctx context.Context, db database.DBTX, userID uuid.UUID) (int, error) {
	var n int
	err := db.QueryRow(ctx, `SELECT count(*) FROM user_recovery_codes WHERE user_id = $1 AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

// MFA challenges: the second step of a login.

const maxChallengeAttempts = 5

func (Repository) createChallenge(ctx context.Context, db database.DBTX, userID uuid.UUID, hash []byte, ttl time.Duration, ua string, ip netip.Addr) error {
	_, err := db.Exec(ctx, `
		INSERT INTO mfa_challenges (user_id, token_hash, expires_at, user_agent, ip)
		VALUES ($1, $2, now() + make_interval(secs => $3::float8), $4, $5::inet)`,
		userID, hash, ttl.Seconds(), strArg(ua), ipArg(ip))
	if err != nil {
		return fmt.Errorf("auth: create mfa challenge: %w", err)
	}
	return nil
}

type challengeRow struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	Attempts int
	Valid    bool
}

// challengeOwner returns the account of a live challenge, without locking.
func (Repository) challengeOwner(ctx context.Context, db database.DBTX, hash []byte) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := db.QueryRow(ctx, `
		SELECT user_id FROM mfa_challenges
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, hash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("auth: find mfa challenge: %w", err)
	}
	return id, true, nil
}

func (Repository) lockChallenge(ctx context.Context, tx pgx.Tx, hash []byte) (*challengeRow, error) {
	var c challengeRow
	err := tx.QueryRow(ctx, `
		SELECT id, user_id, attempts, used_at IS NULL AND expires_at > now()
		FROM mfa_challenges WHERE token_hash = $1 FOR UPDATE`, hash).Scan(&c.ID, &c.UserID, &c.Attempts, &c.Valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: lock mfa challenge: %w", err)
	}
	return &c, nil
}

func (Repository) failChallenge(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var attempts int
	err := tx.QueryRow(ctx, `
		UPDATE mfa_challenges
		SET attempts = attempts + 1,
		    used_at = CASE WHEN attempts + 1 >= $2 THEN now() ELSE used_at END
		WHERE id = $1 RETURNING attempts`, id, maxChallengeAttempts).Scan(&attempts)
	if err != nil {
		return 0, fmt.Errorf("auth: record mfa failure: %w", err)
	}
	return attempts, nil
}

func (Repository) completeChallenge(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE mfa_challenges SET used_at = now() WHERE id = $1`, id); err != nil {
		return fmt.Errorf("auth: complete mfa challenge: %w", err)
	}
	return nil
}

// deleteChallenges removes every second-factor challenge of an account. A
// challenge stands for a password that was checked; when the password
// changes, a challenge from before must not complete a sign-in. The caller
// holds the users row lock, as VerifyMFA does before it reads a challenge.
func (Repository) deleteChallenges(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_challenges WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: delete mfa challenges: %w", err)
	}
	return nil
}

// sessionActive reports whether a session of the account can still be used.
func (Repository) sessionActive(ctx context.Context, db database.DBTX, userID, sessionID uuid.UUID) (bool, error) {
	var active bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_sessions
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > now())`, sessionID, userID).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("auth: check session: %w", err)
	}
	return active, nil
}

// Cleanup deletes expired single-use tokens and old sessions. Sessions are
// kept for 30 days after they end so users and admins can review history.
func (Repository) Cleanup(ctx context.Context, db database.DBTX) (map[string]int64, error) {
	stmts := []struct{ name, sql string }{
		{"sessions", `DELETE FROM user_sessions WHERE id IN (SELECT id FROM user_sessions
			WHERE (revoked_at IS NOT NULL AND revoked_at < now() - interval '30 days') OR expires_at < now() - interval '30 days' LIMIT 10000)`},
		{"refresh", `DELETE FROM refresh_tokens WHERE id IN (SELECT rt.id FROM refresh_tokens rt
			JOIN user_sessions s ON s.id = rt.session_id
			WHERE rt.used_at IS NOT NULL AND (s.revoked_at IS NOT NULL OR s.expires_at < now()) LIMIT 10000)`},
		{"email_verification", `DELETE FROM email_verification_tokens WHERE id IN (SELECT id FROM email_verification_tokens
			WHERE expires_at < now() - interval '1 day' OR used_at < now() - interval '1 day' LIMIT 10000)`},
		{"password_reset", `DELETE FROM password_reset_tokens WHERE id IN (SELECT id FROM password_reset_tokens
			WHERE expires_at < now() - interval '1 day' OR used_at < now() - interval '1 day' LIMIT 10000)`},
		{"mfa_challenges", `DELETE FROM mfa_challenges WHERE id IN (SELECT id FROM mfa_challenges
			WHERE expires_at < now() - interval '1 day' LIMIT 10000)`},
		{"email_login_codes", `DELETE FROM email_login_codes WHERE id IN (SELECT id FROM email_login_codes
			WHERE expires_at < now() - interval '1 day' LIMIT 10000)`},
		{"account_email_codes", `DELETE FROM account_email_codes WHERE id IN (SELECT id FROM account_email_codes
			WHERE expires_at < now() - interval '1 day' LIMIT 10000)`},
	}
	out := map[string]int64{}
	for _, s := range stmts {
		tag, err := db.Exec(ctx, s.sql)
		if err != nil {
			return out, fmt.Errorf("auth: cleanup %s: %w", s.name, err)
		}
		out[s.name] = tag.RowsAffected()
	}
	return out, nil
}
