package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// memLimiter is a fixed-window limiter with the same semantics as
// ratelimit.Limiter (which is tested against Valkey in its own package).
type memLimiter struct {
	mu     sync.Mutex
	counts map[string]int64
	fail   bool
}

func newMemLimiter() *memLimiter { return &memLimiter{counts: map[string]int64{}} }

func (m *memLimiter) Hit(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return ratelimit.Decision{}, ratelimit.ErrUnavailable
	}
	m.counts[r.Name+"|"+key]++
	c := m.counts[r.Name+"|"+key]
	return ratelimit.Decision{Allowed: c <= r.Limit, Count: c, Limit: r.Limit, RetryAfter: r.Window}, nil
}

func (m *memLimiter) Exceeded(_ context.Context, r ratelimit.Rule, key string) (ratelimit.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return ratelimit.Decision{}, ratelimit.ErrUnavailable
	}
	c := m.counts[r.Name+"|"+key]
	return ratelimit.Decision{Allowed: c < r.Limit, Count: c, Limit: r.Limit, RetryAfter: r.Window}, nil
}

func (m *memLimiter) Reset(_ context.Context, r ratelimit.Rule, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return ratelimit.ErrUnavailable
	}
	delete(m.counts, r.Name+"|"+key)
	return nil
}

func (m *memLimiter) setFail(v bool) { m.mu.Lock(); m.fail = v; m.mu.Unlock() }

// count returns how often key was counted under r since its last reset.
func (m *memLimiter) count(r ratelimit.Rule, key string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counts[r.Name+"|"+key]
}

type fakeSender struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (f *fakeSender) Send(_ context.Context, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return nil
}

func (f *fakeSender) take() []mail.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.msgs
	f.msgs = nil
	return out
}

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	svc    *Service
	users  *users.Service
	mailer *Mailer
	sender *fakeSender
	lim    *memLimiter
	clock  time.Time
	mu     sync.Mutex
}

const goodPassword = "correct horse battery staple"

func newEnv(t *testing.T) *env {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	tokens, err := NewTokenIssuer(priv, nil, "routevpn-core", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := NewSecretBox(key)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &env{t: t, pool: pool, sender: &fakeSender{}, lim: newMemLimiter(), clock: time.Now()}
	roles := admin.Repository{}
	e.users = users.NewService(pool, roles, Repository{}, roles)
	e.svc, err = NewService(Config{
		Pool: pool, Hasher: newHasher(t, fastArgon), Tokens: tokens, SecretBox: box, Limiter: e.lim,
		Permissions: roles, Roles: roles, Accounts: e.users, RefreshTTL: 24 * time.Hour,
		SessionMaxAge: 48 * time.Hour, TOTPIssuer: "RouteVPN", Log: log, DefaultRole: admin.RoleCustomer,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.now = e.now
	e.mailer, err = NewMailer(pool, e.sender, "https://app.example.com/", log)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) now() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.clock }

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.clock = e.clock.Add(d); e.mu.Unlock() }

var ipCounter struct {
	sync.Mutex
	n int
}

// ctx returns a request context from a distinct client IP.
func ctxFrom(ip string) context.Context {
	ctx := reqctx.WithClientIP(context.Background(), netip.MustParseAddr(ip))
	return reqctx.WithUserAgent(ctx, "auth-test/1.0")
}

// deliver runs every pending auth e-mail job and returns the sent messages.
func (e *env) deliver() []mail.Message {
	e.t.Helper()
	ctx := context.Background()
	rows, err := e.pool.Query(ctx, `SELECT id, kind, payload FROM jobs WHERE status = 'pending' ORDER BY created_at, id`)
	if err != nil {
		e.t.Fatal(err)
	}
	var jobs []*queue.Job
	for rows.Next() {
		j := &queue.Job{}
		if err := rows.Scan(&j.ID, &j.Kind, &j.Payload); err != nil {
			e.t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	handlers := map[string]queue.HandlerFunc{
		KindSendVerificationEmail:     e.mailer.sendVerification,
		KindSendResetEmail:            e.mailer.sendReset,
		KindSendAccountExistsNotice:   e.mailer.sendAccountExists,
		KindSendLoginCode:             e.mailer.sendLoginCode,
		KindSendPasswordRemovedNotice: e.mailer.sendPasswordRemoved,
	}
	for _, j := range jobs {
		if j.Kind == notifications.KindSend {
			continue // security notices: the notifications module delivers them
		}
		h, ok := handlers[j.Kind]
		if !ok {
			e.t.Fatalf("unexpected job kind %s", j.Kind)
		}
		if err := h(ctx, j); err != nil {
			e.t.Fatalf("job %s: %v", j.Kind, err)
		}
		if _, err := e.pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, j.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	return e.sender.take()
}

var tokenInLink = regexp.MustCompile(`\?token=([A-Za-z0-9_-]{43})\b`)

func linkToken(t *testing.T, m mail.Message) string {
	t.Helper()
	got := tokenInLink.FindStringSubmatch(m.Text)
	if got == nil {
		t.Fatalf("no token link in message %q", m.Text)
	}
	return got[1]
}

// activeUser registers and verifies an account and returns its ID.
func (e *env) activeUser(email string) uuid.UUID {
	e.t.Helper()
	ctx := ctxFrom(nextIP())
	if err := e.svc.Register(ctx, email, goodPassword); err != nil {
		e.t.Fatalf("register: %v", err)
	}
	msgs := e.deliver()
	if len(msgs) != 1 {
		e.t.Fatalf("want 1 verification mail, got %d", len(msgs))
	}
	if err := e.svc.VerifyEmail(ctx, linkToken(e.t, msgs[0])); err != nil {
		e.t.Fatalf("verify: %v", err)
	}
	u, err := users.GetByEmail(context.Background(), e.pool, email)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

func nextIP() string {
	ipCounter.Lock()
	defer ipCounter.Unlock()
	ipCounter.n++
	return netip.AddrFrom4([4]byte{198, 51, byte(ipCounter.n >> 8), byte(ipCounter.n)}).String()
}

func (e *env) login(email, password string) *TokenPair {
	e.t.Helper()
	res, err := e.svc.Login(ctxFrom(nextIP()), email, password)
	if err != nil {
		e.t.Fatalf("login %s: %v", email, err)
	}
	if res.Tokens == nil {
		e.t.Fatalf("login %s: MFA unexpectedly required", email)
	}
	return res.Tokens
}

func (e *env) principal(pair *TokenPair) *authctx.Principal {
	e.t.Helper()
	p, err := e.svc.Authenticate(context.Background(), pair.AccessToken)
	if err != nil {
		e.t.Fatalf("authenticate: %v", err)
	}
	return p
}

func (e *env) auditActions(target string) []string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT action FROM audit_logs WHERE target_id = $1 OR metadata->>'user_id' = $1 ORDER BY id`, target)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		out = append(out, a)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestRegisterVerifyLoginAuthenticate(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	if err := e.svc.Register(ctx, "  Alice@Example.com ", goodPassword); err != nil {
		t.Fatal(err)
	}
	u, err := users.GetByEmail(ctx, e.pool, "alice@example.com")
	if err != nil || u.Status != users.StatusPendingVerification {
		t.Fatalf("after register: %+v %v", u, err)
	}
	roles, _ := admin.Repository{}.UserRoles(ctx, e.pool, u.ID)
	if len(roles) != 1 || roles[0] != admin.RoleCustomer {
		t.Fatalf("default role: %v", roles)
	}
	// The job payload holds only the user ID: no token at rest in jobs.
	var payload string
	_ = e.pool.QueryRow(ctx, `SELECT payload::text FROM jobs WHERE kind = $1`, KindSendVerificationEmail).Scan(&payload)
	if payload != `{"user_id": "`+u.ID.String()+`"}` {
		t.Fatalf("payload = %s", payload)
	}

	// A pending account can sign in (to resend verification, for example).
	pair := e.login("alice@example.com", goodPassword)
	if p := e.principal(pair); p.Status != string(users.StatusPendingVerification) {
		t.Fatalf("status %s", p.Status)
	}

	msgs := e.deliver()
	if len(msgs) != 1 || msgs[0].To != "alice@example.com" || !strings.Contains(msgs[0].Text, "https://app.example.com/verify-email?token=") {
		t.Fatalf("verification mail: %+v", msgs)
	}
	tok := linkToken(t, msgs[0])
	// Only the SHA-256 of the token is stored.
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM email_verification_tokens WHERE token_hash = sha256(convert_to($1, 'UTF8')) AND user_id = $2`, tok, u.ID).Scan(&n)
	if n != 1 {
		t.Fatal("stored verification token hash does not match the e-mailed token")
	}
	if err := e.svc.VerifyEmail(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.VerifyEmail(ctx, tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token reuse: %v", err)
	}
	if err := e.svc.VerifyEmail(ctx, "garbage"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("malformed token: %v", err)
	}
	p := e.principal(pair)
	if p.Status != string(users.StatusActive) || p.Email != "alice@example.com" || len(p.Permissions) != 0 || p.MFAEnabled {
		t.Fatalf("principal: %+v", p)
	}

	acts := e.auditActions(u.ID.String())
	for _, want := range []string{"auth.registered", "auth.email_verified"} {
		if !contains(acts, want) {
			t.Errorf("audit missing %s: %v", want, acts)
		}
	}
	res, err := audit.Verify(ctx, e.pool)
	if err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}
}

func TestRegisterDoesNotRevealExistingAccounts(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("bob@example.com")
	ctx := ctxFrom(nextIP())
	for i := 0; i < 3; i++ {
		if err := e.svc.Register(ctx, "BOB@example.com", "another long password"); err != nil {
			t.Fatalf("duplicate registration must look successful: %v", err)
		}
	}
	msgs := e.deliver()
	if len(msgs) != 1 || msgs[0].To != "bob@example.com" || !strings.Contains(msgs[0].Subject, "tried to register") {
		t.Fatalf("want a single account-exists notice, got %+v", msgs)
	}
	if strings.Contains(msgs[0].Text, "token=") {
		t.Fatal("notice must not contain a token")
	}
	// The existing password is unchanged.
	e.login("bob@example.com", goodPassword)
	_ = id
	// Validation errors are the same for new and existing addresses.
	errNew := e.svc.Register(ctx, "new@example.com", "short")
	errOld := e.svc.Register(ctx, "bob@example.com", "short")
	var v1, v2 *users.ValidationError
	if !errors.As(errNew, &v1) || !errors.As(errOld, &v2) || v1.Error() != v2.Error() {
		t.Fatalf("validation differs: %v / %v", errNew, errOld)
	}
}

func TestLoginFailuresLockOut(t *testing.T) {
	e := newEnv(t)
	e.activeUser("carol@example.com")
	for i := 0; i < 5; i++ {
		if _, err := e.svc.Login(ctxFrom(nextIP()), "carol@example.com", "wrong password here"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Locked even with the right password, from any IP.
	_, err := e.svc.Login(ctxFrom(nextIP()), "Carol@Example.com", goodPassword)
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("want lockout, got %v", err)
	}
	// Unknown accounts behave the same way (no enumeration via lockout).
	for i := 0; i < 5; i++ {
		if _, err := e.svc.Login(ctxFrom(nextIP()), "nobody@example.com", "whatever password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("unknown %d: %v", i, err)
		}
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), "nobody@example.com", "x"); !errors.As(err, &rl) {
		t.Fatalf("unknown account must lock out too: %v", err)
	}

	// A success resets the counter.
	e.activeUser("dave@example.com")
	for i := 0; i < 4; i++ {
		_, _ = e.svc.Login(ctxFrom(nextIP()), "dave@example.com", "wrong password here")
	}
	e.login("dave@example.com", goodPassword)
	for i := 0; i < 4; i++ {
		_, _ = e.svc.Login(ctxFrom(nextIP()), "dave@example.com", "wrong password here")
	}
	e.login("dave@example.com", goodPassword)

	// Per-IP limit.
	ip := nextIP()
	for i := 0; i < int(ruleLoginIP.Limit); i++ {
		_, _ = e.svc.Login(ctxFrom(ip), "ipuser"+string(rune('a'+i%26))+"@example.com", "pw")
	}
	if _, err := e.svc.Login(ctxFrom(ip), "dave@example.com", goodPassword); !errors.As(err, &rl) {
		t.Fatalf("per-IP limit: %v", err)
	}

	// Failed logins are audited without the password.
	var leaked int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%wrong password%'`).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("password text found in audit log")
	}
	var failed int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action = 'auth.login_failed' AND metadata->>'email' = 'carol@example.com'`).Scan(&failed)
	if failed != 5 {
		t.Fatalf("failed logins audited: %d", failed)
	}
}

func TestLimiterFailsClosed(t *testing.T) {
	e := newEnv(t)
	e.activeUser("erin@example.com")
	e.lim.setFail(true)
	ctx := ctxFrom(nextIP())
	if _, err := e.svc.Login(ctx, "erin@example.com", goodPassword); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("login with limiter down: %v", err)
	}
	if err := e.svc.Register(ctx, "frank@example.com", goodPassword); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("register with limiter down: %v", err)
	}
	if err := e.svc.ForgotPassword(ctx, "erin@example.com"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("forgot with limiter down: %v", err)
	}
}

func TestSuspendedAccount(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("gina@example.com")
	pair := e.login("gina@example.com", goodPassword)
	if err := users.Suspend(context.Background(), e.pool, id, "abuse"); err != nil {
		t.Fatal(err)
	}
	// Existing tokens stop working immediately, even before they expire.
	if _, err := e.svc.Authenticate(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("suspended access token: %v", err)
	}
	if _, err := e.svc.Refresh(ctxFrom(nextIP()), pair.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("suspended refresh: %v", err)
	}
	// Wrong password: generic error. Right password: suspension is reported.
	if _, err := e.svc.Login(ctxFrom(nextIP()), "gina@example.com", "wrong password here"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), "gina@example.com", goodPassword); !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("right password: %v", err)
	}
	// No password reset for suspended accounts.
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), "gina@example.com"); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("reset mail sent to suspended account: %+v", msgs)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("hank@example.com")
	ctx := ctxFrom(nextIP())
	first := e.login("hank@example.com", goodPassword)

	second, err := e.svc.Refresh(ctx, first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID != first.SessionID || second.RefreshToken == first.RefreshToken || second.AccessToken == "" {
		t.Fatalf("rotation: %+v", second)
	}
	// An immediate retry with the old token fails but is not treated as theft.
	if _, err := e.svc.Refresh(ctx, first.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("retry: %v", err)
	}
	third, err := e.svc.Refresh(ctx, second.RefreshToken)
	if err != nil {
		t.Fatalf("session must survive a retry inside the race window: %v", err)
	}

	// Later reuse of a rotated token revokes the whole session.
	h, _ := HashOpaqueToken(first.RefreshToken)
	if _, err := e.pool.Exec(context.Background(), `UPDATE refresh_tokens SET used_at = used_at - interval '1 minute' WHERE token_hash = $1`, h); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(ctx, first.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("reuse: %v", err)
	}
	if _, err := e.svc.Refresh(ctx, third.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("current token must die with the session: %v", err)
	}
	if _, err := e.svc.Authenticate(context.Background(), third.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("access token of revoked session: %v", err)
	}
	var reason string
	_ = e.pool.QueryRow(context.Background(), `SELECT revoked_reason FROM user_sessions WHERE id = $1`, first.SessionID).Scan(&reason)
	if reason != ReasonRefreshTokenReuse {
		t.Fatalf("revoked reason %q", reason)
	}
	if !contains(e.auditActions(id.String()), "auth.refresh_token_reused") {
		t.Fatal("reuse not audited")
	}
	// The owner is told, once for the session.
	var notices int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = $2 AND dedup_key = $3`,
		id, string(notifications.RefreshTokenReused), first.SessionID.String()).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("reuse notices %d %v", notices, err)
	}
	for _, bad := range []string{"", "nope", strings.Repeat("A", 43)} {
		if _, err := e.svc.Refresh(ctx, bad); !errors.Is(err, ErrInvalidRefreshToken) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestRefreshExpiresWithSession(t *testing.T) {
	e := newEnv(t)
	e.activeUser("ivy@example.com")
	pair := e.login("ivy@example.com", goodPassword)
	if _, err := e.pool.Exec(context.Background(), `UPDATE refresh_tokens SET expires_at = now() - interval '1 second', created_at = now() - interval '1 hour' WHERE session_id = $1`, pair.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(ctxFrom(nextIP()), pair.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("expired refresh token: %v", err)
	}
	if !pair.RefreshExpiresAt.After(time.Now().Add(23 * time.Hour)) {
		t.Fatalf("refresh expiry %s", pair.RefreshExpiresAt)
	}
}

func TestConcurrentRefreshSingleWinner(t *testing.T) {
	e := newEnv(t)
	e.activeUser("jack@example.com")
	pair := e.login("jack@example.com", goodPassword)
	const n = 10
	var wg sync.WaitGroup
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.svc.Refresh(ctxFrom("203.0.113.9"), pair.RefreshToken)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrInvalidRefreshToken):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d concurrent refreshes succeeded, want exactly 1", ok)
	}
	var active bool
	_ = e.pool.QueryRow(context.Background(), `SELECT revoked_at IS NULL FROM user_sessions WHERE id = $1`, pair.SessionID).Scan(&active)
	if !active {
		t.Fatal("racing retries inside the window must not revoke the session")
	}
}

func TestLogoutAndSessionManagement(t *testing.T) {
	e := newEnv(t)
	e.activeUser("kate@example.com")
	a := e.login("kate@example.com", goodPassword)
	b := e.login("kate@example.com", goodPassword)
	pa := e.principal(a)

	list, err := e.svc.ListOwnSessions(context.Background(), pa)
	if err != nil || len(list) != 2 {
		t.Fatalf("sessions: %d %v", len(list), err)
	}
	if list[0].UserAgent != "auth-test/1.0" || list[0].IP == "" {
		t.Fatalf("session metadata: %+v", list[0])
	}
	if err := e.svc.RevokeOwnSession(context.Background(), pa, b.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(context.Background(), b.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("revoked session: %v", err)
	}
	// Someone else's session ID is "not found".
	e.activeUser("leo@example.com")
	other := e.login("leo@example.com", goodPassword)
	if err := e.svc.RevokeOwnSession(context.Background(), pa, other.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("foreign session: %v", err)
	}
	e.principal(other)

	if err := e.svc.Logout(context.Background(), pa); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(context.Background(), a.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("after logout: %v", err)
	}
	if _, err := e.svc.Refresh(ctxFrom(nextIP()), a.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("refresh after logout: %v", err)
	}
	// A token whose session belongs to another user is rejected.
	forged, _, _ := e.svc.tokens.Issue(pa.UserID, other.SessionID)
	if _, err := e.svc.Authenticate(context.Background(), forged); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("mismatched session: %v", err)
	}
}

func totpFor(t *testing.T, setup *MFASetup, at time.Time) string {
	t.Helper()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return TOTPCode(secret, at)
}

func TestMFALifecycle(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("mia@example.com")
	first := e.login("mia@example.com", goodPassword)
	other := e.login("mia@example.com", goodPassword)
	p := e.principal(first)
	ctx := ctxFrom(nextIP())

	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, "123456"); !errors.Is(err, ErrMFANotPending) {
		t.Fatalf("enable before setup: %v", err)
	}
	setup, err := e.svc.SetupMFA(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(setup.URI, "otpauth://totp/RouteVPN:mia@example.com?") {
		t.Fatalf("uri %s", setup.URI)
	}
	var stored []byte
	_ = e.pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, id).Scan(&stored)
	if strings.Contains(string(stored), setup.Secret) {
		t.Fatal("TOTP secret stored in plaintext")
	}
	if st, _ := e.svc.GetMFAStatus(ctx, p); st.Enabled || !st.Pending {
		t.Fatalf("status after setup: %+v", st)
	}
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("wrong code: %v", err)
	}
	codes, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(t, setup, e.now()))
	if err != nil || len(codes) != 10 {
		t.Fatalf("enable: %v %v", codes, err)
	}
	if _, err := e.svc.SetupMFA(ctx, p); !errors.Is(err, ErrMFAAlreadyEnabled) {
		t.Fatalf("setup while enabled: %v", err)
	}
	if st, _ := e.svc.GetMFAStatus(ctx, p); !st.Enabled || st.Pending || st.RecoveryCodesRemaining != 10 {
		t.Fatalf("status: %+v", st)
	}
	if !e.principal(first).MFAEnabled {
		t.Fatal("principal must report MFA")
	}
	// Sessions that never passed the second factor are signed out.
	if _, err := e.svc.Authenticate(context.Background(), other.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("other sessions must be revoked when MFA is enabled")
	}

	// Password alone now yields a challenge, not tokens.
	res, err := e.svc.Login(ctxFrom(nextIP()), "mia@example.com", goodPassword)
	if err != nil || !res.MFARequired || res.Tokens != nil || res.MFAToken == "" {
		t.Fatalf("login: %+v %v", res, err)
	}
	// The code used to enable cannot be replayed.
	if _, err := e.svc.VerifyMFA(ctx, res.MFAToken, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("replayed code: %v", err)
	}
	e.advance(30 * time.Second)
	code := totpFor(t, setup, e.now())
	pair, err := e.svc.VerifyMFA(ctx, res.MFAToken, code)
	if err != nil || pair.AccessToken == "" {
		t.Fatalf("verify: %v", err)
	}
	// The challenge is single use.
	if _, err := e.svc.VerifyMFA(ctx, res.MFAToken, code); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("challenge reuse: %v", err)
	}

	// Recovery codes work once each.
	res, _ = e.svc.Login(ctxFrom(nextIP()), "mia@example.com", goodPassword)
	if _, err := e.svc.VerifyMFA(ctx, res.MFAToken, strings.ToUpper(codes[0])); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	res, _ = e.svc.Login(ctxFrom(nextIP()), "mia@example.com", goodPassword)
	if _, err := e.svc.VerifyMFA(ctx, res.MFAToken, codes[0]); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("recovery code reuse: %v", err)
	}
	if st, _ := e.svc.GetMFAStatus(ctx, p); st.RecoveryCodesRemaining != 9 {
		t.Fatalf("remaining %d", st.RecoveryCodesRemaining)
	}

	// Too many wrong codes burn the challenge.
	res, _ = e.svc.Login(ctxFrom(nextIP()), "mia@example.com", goodPassword)
	mctx := ctxFrom(nextIP())
	for i := 0; i < maxChallengeAttempts; i++ {
		if _, err := e.svc.VerifyMFA(mctx, res.MFAToken, "000000"); !errors.Is(err, ErrInvalidMFACode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	e.advance(30 * time.Second)
	if _, err := e.svc.VerifyMFA(mctx, res.MFAToken, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("exhausted challenge: %v", err)
	}

	// Regenerating codes needs an authenticator code, not a recovery code.
	if _, err := e.svc.RegenerateRecoveryCodes(ctx, p, codes[1]); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("regenerate with recovery code: %v", err)
	}
	e.advance(30 * time.Second)
	fresh, err := e.svc.RegenerateRecoveryCodes(ctx, p, totpFor(t, setup, e.now()))
	if err != nil || len(fresh) != 10 {
		t.Fatalf("regenerate: %v", err)
	}
	res, _ = e.svc.Login(ctxFrom(nextIP()), "mia@example.com", goodPassword)
	if _, err := e.svc.VerifyMFA(ctx, res.MFAToken, codes[1]); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("old recovery code after regeneration: %v", err)
	}

	// Disabling needs the password and a code, and signs out other sessions.
	if err := e.svc.DisableMFA(ctx, p, "wrong password here", fresh[0]); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disable wrong password: %v", err)
	}
	if err := e.svc.DisableMFA(ctx, p, goodPassword, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("disable wrong code: %v", err)
	}
	if err := e.svc.DisableMFA(ctx, p, goodPassword, fresh[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("other sessions must be revoked when MFA is disabled")
	}
	e.principal(first)
	e.login("mia@example.com", goodPassword)
	var left int
	_ = e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM user_totp WHERE user_id = $1) + (SELECT count(*) FROM user_recovery_codes WHERE user_id = $1)`, id).Scan(&left)
	if left != 0 {
		t.Fatal("2FA material left behind")
	}
	acts := e.auditActions(id.String())
	for _, want := range []string{"auth.mfa_setup_started", "auth.mfa_enabled", "auth.mfa_failed", "auth.recovery_codes_regenerated", "auth.mfa_disabled"} {
		if !contains(acts, want) {
			t.Errorf("audit missing %s", want)
		}
	}
}

func TestPasswordResetFlow(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	// Unknown and malformed addresses look identical and send nothing.
	for _, addr := range []string{"ghost@example.com", "not-an-address"} {
		if err := e.svc.ForgotPassword(ctxFrom(nextIP()), addr); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("mail for unknown address: %+v", msgs)
	}

	// A pending (unverified) account may reset; doing so verifies it.
	if err := e.svc.Register(ctx, "nina@example.com", goodPassword); err != nil {
		t.Fatal(err)
	}
	e.deliver()
	s1 := e.login("nina@example.com", goodPassword)
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), "Nina@example.com"); err != nil {
		t.Fatal(err)
	}
	msgs := e.deliver()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "https://app.example.com/reset-password?token=") || !strings.Contains(msgs[0].Text, "30 minutes") {
		t.Fatalf("reset mail: %+v", msgs)
	}
	tok := linkToken(t, msgs[0])

	// A rejected password does not consume the token.
	err := e.svc.ResetPassword(ctx, tok, "nina@example.com")
	var ve *users.ValidationError
	if !errors.As(err, &ve) || ve.Fields[0].Field != "new_password" {
		t.Fatalf("weak password: %v", err)
	}
	if err := e.svc.ResetPassword(ctx, tok, "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctx, tok, "another new passphrase"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token reuse: %v", err)
	}
	if _, err := e.svc.Authenticate(context.Background(), s1.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("reset must revoke every session")
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), "nina@example.com", goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password: %v", err)
	}
	p := e.principal(e.login("nina@example.com", "a brand new passphrase"))
	if p.Status != string(users.StatusActive) {
		t.Fatalf("reset must verify the address: %s", p.Status)
	}

	// Requesting twice invalidates the first link.
	_ = e.svc.ForgotPassword(ctxFrom(nextIP()), "nina@example.com")
	t1 := linkToken(t, e.deliver()[0])
	_ = e.svc.ForgotPassword(ctxFrom(nextIP()), "nina@example.com")
	t2 := linkToken(t, e.deliver()[0])
	if err := e.svc.ResetPassword(ctx, t1, "yet another passphrase"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("superseded token: %v", err)
	}
	// Expired tokens are rejected.
	h, _ := HashOpaqueToken(t2)
	_, _ = e.pool.Exec(context.Background(), `UPDATE password_reset_tokens SET expires_at = now() - interval '1 second', created_at = now() - interval '1 hour' WHERE token_hash = $1`, h)
	if err := e.svc.ResetPassword(ctx, t2, "yet another passphrase"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token: %v", err)
	}
	// Per-address request limit.
	for i := 0; i < int(ruleForgotEmail.Limit); i++ {
		_ = e.svc.ForgotPassword(ctxFrom(nextIP()), "limit@example.com")
	}
	var rl *RateLimitError
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), "limit@example.com"); !errors.As(err, &rl) {
		t.Fatalf("per-address limit: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	e := newEnv(t)
	e.activeUser("omar@example.com")
	a := e.login("omar@example.com", goodPassword)
	b := e.login("omar@example.com", goodPassword)
	p := e.principal(a)
	ctx := context.Background()
	if err := e.svc.ChangePassword(ctx, p, "wrong password here", "a different passphrase"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, p, goodPassword, goodPassword); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("same: %v", err)
	}
	var ve *users.ValidationError
	if err := e.svc.ChangePassword(ctx, p, goodPassword, "short"); !errors.As(err, &ve) || ve.Fields[0].Field != "new_password" {
		t.Fatalf("weak: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, p, goodPassword, "a different passphrase"); err != nil {
		t.Fatal(err)
	}
	e.principal(a)
	if _, err := e.svc.Authenticate(ctx, b.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("other sessions must be revoked")
	}
	e.login("omar@example.com", "a different passphrase")
}

func staff(t *testing.T, e *env, email, role string) *authctx.Principal {
	t.Helper()
	id := e.activeUser(email)
	if err := (admin.Repository{}).GrantRole(context.Background(), e.pool, id, role, nil); err != nil {
		t.Fatal(err)
	}
	return e.principal(e.login(email, goodPassword))
}

func TestInviteUser(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	support := staff(t, e, "support@example.com", admin.RoleSupport)
	ctx := ctxFrom(nextIP())
	if _, err := e.svc.InviteUser(ctx, support, "newbie@example.com"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("support invite: %v", err)
	}
	u, err := e.svc.InviteUser(ctx, boss, "Newbie@Example.com")
	if err != nil || u.Email != "newbie@example.com" || u.PasswordHash != users.NoPassword {
		t.Fatalf("invite: %+v %v", u, err)
	}
	if _, err := e.svc.InviteUser(ctx, boss, "newbie@example.com"); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("duplicate invite: %v", err)
	}
	// No password works before the invitation is accepted.
	if _, err := e.svc.Login(ctxFrom(nextIP()), "newbie@example.com", users.NoPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("login before accepting: %v", err)
	}
	msgs := e.deliver()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Subject, "invited") || !strings.Contains(msgs[0].Text, "72 hours") {
		t.Fatalf("invite mail: %+v", msgs)
	}
	if err := e.svc.ResetPassword(ctx, linkToken(t, msgs[0]), "my chosen passphrase"); err != nil {
		t.Fatal(err)
	}
	p := e.principal(e.login("newbie@example.com", "my chosen passphrase"))
	if p.Status != string(users.StatusActive) {
		t.Fatalf("status %s", p.Status)
	}
	var grantedBy uuid.UUID
	_ = e.pool.QueryRow(ctx, `SELECT granted_by FROM user_roles WHERE user_id = $1`, u.ID).Scan(&grantedBy)
	if grantedBy != boss.UserID {
		t.Fatal("role grant must record the inviter")
	}
}

func TestAdminSessionHierarchy(t *testing.T) {
	e := newEnv(t)
	support := staff(t, e, "sup@example.com", admin.RoleSupport)
	boss := staff(t, e, "adm@example.com", admin.RoleAdmin)
	cust := e.activeUser("cust@example.com")
	pair := e.login("cust@example.com", goodPassword)
	ctx := context.Background()

	list, err := e.svc.AdminListSessions(ctx, support, cust)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if _, err := e.svc.AdminListSessions(ctx, support, boss.UserID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("support must not manage an admin: %v", err)
	}
	if _, err := e.svc.AdminRevokeSessions(ctx, support, support.UserID); !errors.Is(err, ErrSelfAction) {
		t.Fatalf("self: %v", err)
	}
	if _, err := e.svc.AdminListSessions(ctx, support, uuid.New()); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	cp := e.principal(pair)
	if _, err := e.svc.AdminListSessions(ctx, cp, support.UserID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("customer: %v", err)
	}
	n, err := e.svc.AdminRevokeSessions(ctx, boss, cust)
	if err != nil || n != 1 {
		t.Fatalf("revoke: %d %v", n, err)
	}
	if _, err := e.svc.Authenticate(ctx, pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("revoked by admin")
	}
	if !contains(e.auditActions(cust.String()), "admin.sessions_revoked") {
		t.Fatal("not audited")
	}
}

func TestDeleteOwnAccount(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("pat@example.com")
	pair := e.login("pat@example.com", goodPassword)
	p := e.principal(pair)
	ctx := ctxFrom(nextIP())
	setup, _ := e.svc.SetupMFA(ctx, p)
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteOwnAccount(ctx, p, "wrong password here", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if err := e.svc.DeleteOwnAccount(ctx, p, goodPassword, ""); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("missing code: %v", err)
	}
	e.advance(30 * time.Second)
	if err := e.svc.DeleteOwnAccount(ctx, p, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("deleted account still authenticates")
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), "pat@example.com", goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("login after delete: %v", err)
	}
	u, _ := users.GetByID(context.Background(), e.pool, id)
	if u.Status != users.StatusDeleted || strings.Contains(u.Email, "pat") {
		t.Fatalf("not anonymised: %+v", u)
	}
	// The address can be registered again.
	e.activeUser("pat@example.com")
}

func TestResendVerification(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	_ = e.svc.Register(ctx, "quinn@example.com", goodPassword)
	old := linkToken(t, e.deliver()[0])
	p := e.principal(e.login("quinn@example.com", goodPassword))
	if err := e.svc.ResendVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	fresh := linkToken(t, e.deliver()[0])
	if err := e.svc.VerifyEmail(ctx, old); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("superseded verification token: %v", err)
	}
	if err := e.svc.VerifyEmail(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	// Verified accounts get nothing.
	if err := e.svc.ResendVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("resend to verified account: %+v", msgs)
	}
}

func TestCleanup(t *testing.T) {
	e := newEnv(t)
	e.activeUser("rita@example.com")
	pair := e.login("rita@example.com", goodPassword)
	_, _ = e.svc.Refresh(ctxFrom(nextIP()), pair.RefreshToken)
	if err := e.svc.Logout(context.Background(), e.principal(e.login("rita@example.com", goodPassword))); err != nil {
		t.Fatal(err)
	}
	_, _ = e.pool.Exec(context.Background(), `UPDATE user_sessions SET revoked_at = now() - interval '31 days', created_at = now() - interval '40 days', last_seen_at = now() - interval '40 days' WHERE revoked_at IS NOT NULL`)
	n, err := Repository{}.Cleanup(context.Background(), e.pool)
	if err != nil {
		t.Fatal(err)
	}
	if n["sessions"] != 1 {
		t.Fatalf("cleanup: %v", n)
	}
	e.principal(pair)
}

func TestSecurityNotices(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("sam@example.com")
	p := e.principal(e.login("sam@example.com", goodPassword))
	ctx := ctxFrom(nextIP())
	count := func(tmpl notifications.Template) int {
		t.Helper()
		var n int
		if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = $2`, id, string(tmpl)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := e.svc.ChangePassword(ctx, p, goodPassword, goodPassword+"x"); err != nil {
		t.Fatal(err)
	}
	if count(notifications.PasswordChanged) != 1 {
		t.Fatal("no notice after a password change")
	}
	// A failed change sends nothing.
	if err := e.svc.ChangePassword(ctx, p, "wrong password here", goodPassword+"y"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if count(notifications.PasswordChanged) != 1 {
		t.Fatal("notice after a failed change")
	}
	setup, _ := e.svc.SetupMFA(ctx, p)
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword+"x", totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	e.advance(30 * time.Second)
	if err := e.svc.DisableMFA(ctx, p, goodPassword+"x", totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	if count(notifications.MFAEnabled) != 1 || count(notifications.MFADisabled) != 1 {
		t.Fatal("2FA notices")
	}
	// A password reset notifies too; an invitation's first password does not.
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), "sam@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, e.deliver()[0]), goodPassword+"z"); err != nil {
		t.Fatal(err)
	}
	if count(notifications.PasswordChanged) != 2 {
		t.Fatal("no notice after a reset")
	}
}

func TestNewSignInNotices(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("nina@example.com")
	signIn := func(ip, ua string) {
		t.Helper()
		ctx := reqctx.WithUserAgent(reqctx.WithClientIP(context.Background(), netip.MustParseAddr(ip)), ua)
		res, err := e.svc.Login(ctx, "nina@example.com", goodPassword)
		if err != nil || res.Tokens == nil {
			t.Fatalf("login from %s: %+v %v", ip, res, err)
		}
	}
	notices := func() []map[string]string {
		t.Helper()
		rows, err := e.pool.Query(context.Background(), `SELECT data FROM notifications WHERE user_id = $1 AND template = $2 ORDER BY created_at, id`,
			id, string(notifications.NewSignIn))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []map[string]string
		for rows.Next() {
			var d map[string]string
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
		return out
	}

	signIn("192.0.2.10", "Phone/1.0") // the first sign-in: nothing to compare with
	signIn("192.0.2.77", "Phone/1.0") // same /24, same device
	if n := notices(); len(n) != 0 {
		t.Fatalf("familiar sign-ins noticed: %v", n)
	}
	signIn("203.0.113.5", "Phone/1.0") // another network
	signIn("192.0.2.10", "Laptop/2.0") // another device
	n := notices()
	if len(n) != 2 || n[0]["ip"] != "203.0.113.5" || n[0]["device"] != "Phone/1.0" || n[1]["device"] != "Laptop/2.0" || n[0]["occurred_at"] == "" {
		t.Fatalf("notices %v", n)
	}
	// Both are familiar now.
	signIn("203.0.113.99", "Phone/1.0")
	signIn("192.0.2.200", "Laptop/2.0")
	if got := len(notices()); got != 2 {
		t.Fatalf("%d notices after familiar sign-ins", got)
	}
	// IPv6: the same /48 is familiar, another is not.
	signIn("2001:db8:1:2::1", "Phone/1.0")
	signIn("2001:db8:1:ffff::9", "Phone/1.0")
	signIn("2001:db8:2::1", "Phone/1.0")
	if got := len(notices()); got != 4 {
		t.Fatalf("%d notices after IPv6 sign-ins, want 4", got)
	}
	// Sessions older than the window do not count.
	if _, err := e.pool.Exec(context.Background(), `UPDATE user_sessions SET created_at = now() - interval '91 days' WHERE user_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	signIn("192.0.2.10", "Phone/1.0")
	if got := len(notices()); got != 5 {
		t.Fatalf("%d notices after the window, want 5", got)
	}
}
