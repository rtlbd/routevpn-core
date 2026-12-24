package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// The endpoints the mobile app needs besides the shared ones (ADR-0031,
// amendment of 2026-12-12).

func TestIdentify(t *testing.T) {
	s := newStack(t)
	email, access, _ := s.signUp("known")

	r := s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": email})
	s.expect(r, 200, "")
	if r.data()["exists"] != true || r.data()["email_verified"] != true {
		t.Fatalf("known address: %s", r.raw)
	}
	// Case and spaces do not matter.
	r = s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": "  " + upper(email) + " "})
	s.expect(r, 200, "")
	if r.data()["exists"] != true {
		t.Fatalf("normalised address: %s", r.raw)
	}

	r = s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": s.email("nobody")})
	s.expect(r, 200, "")
	if r.data()["exists"] != false || r.data()["email_verified"] != false {
		t.Fatalf("unknown address: %s", r.raw)
	}

	// Registered, not verified yet.
	pending := s.email("pending")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": pending, "password": pw}), 202, "")
	r = s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": pending})
	s.expect(r, 200, "")
	if r.data()["exists"] != true || r.data()["email_verified"] != false {
		t.Fatalf("pending address: %s", r.raw)
	}

	// A deleted account does not exist any more.
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"password": pw}), 204, "")
	r = s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": email})
	s.expect(r, 200, "")
	if r.data()["exists"] != false {
		t.Fatalf("deleted account: %s", r.raw)
	}

	// Bad requests.
	s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": "not an address"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": email, "password": pw}), 422, "")
}

func TestIdentifyIsRateLimitedPerAddress(t *testing.T) {
	s := newStack(t)
	email := s.email("probe")
	for i := 0; i < 5; i++ {
		s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": email}), 200, "")
	}
	r := s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": email})
	s.expect(r, 429, "rate_limited")
	if r.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Another address from the same client is still answered (the
	// per-client limit is 10 a minute).
	s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": s.email("other")}), 200, "")
}

func TestIdentifyIsRateLimitedPerClient(t *testing.T) {
	s := newStack(t)
	for i := 0; i < 10; i++ {
		s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": s.email("n" + string(rune('a'+i)))}), 200, "")
	}
	s.expect(s.do("POST", "/api/v1/auth/identify", "", map[string]string{"email": s.email("eleventh")}), 429, "rate_limited")
}

func TestProfileKind(t *testing.T) {
	s := newStack(t)
	_, access, _ := s.signUp("kind")
	r := s.do("GET", "/api/v1/profile", access, nil)
	s.expect(r, 200, "")
	if r.data()["kind"] != "email" {
		t.Fatalf("kind: %s", r.raw)
	}
	if v, ok := r.data()["card_last4"]; !ok || v != nil {
		t.Fatalf("card_last4 of an e-mail account: %s", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/profile", "", nil), 401, "unauthenticated")
}

func TestAppConfig(t *testing.T) {
	s := newStack(t, map[string]string{
		"APP_ANDROID_MIN_VERSION_CODE":    "17",
		"APP_ANDROID_LATEST_VERSION_CODE": "18",
		"APP_ANDROID_UPDATE_URL":          "https://example.com/routevpn.apk",
	})
	// Public: no token.
	r := s.do("GET", "/api/v1/app/config?platform=android", "", nil)
	s.expect(r, 200, "")
	d := r.data()
	if d["platform"] != "android" || d["min_version_code"] != float64(17) || d["latest_version_code"] != float64(18) ||
		d["update_url"] != "https://example.com/routevpn.apk" {
		t.Fatalf("config: %s", r.raw)
	}
	// The links and texts (ADR-0038): every key, as seeded by migration
	// 00037 (only the company is set).
	if got := keys(t, d, "data"); !slices.Equal(got, []string{"about", "features", "home", "latest_version_code", "links", "login", "min_version_code", "pages", "platform", "update_url"}) {
		t.Fatalf("keys: %v", got)
	}
	// No notice and no banner on the login screen (ADR-0050).
	login := d["login"]
	if got := keys(t, login, "login"); !slices.Equal(got, []string{"banner", "notice"}) {
		t.Fatalf("login keys: %v", got)
	}
	if l := login.(map[string]any); l["notice"] != nil || l["banner"] != nil {
		t.Fatalf("login: %s", r.raw)
	}
	// Nor a banner on the main screen (ADR-0051).
	if home := d["home"]; !slices.Equal(keys(t, home, "home"), []string{"banner"}) || home.(map[string]any)["banner"] != nil {
		t.Fatalf("home: %s", r.raw)
	}
	links, about, tagline := checkAppContent(t, d)
	for k, v := range links {
		if v != nil {
			t.Fatalf("link %s: %v", k, v)
		}
	}
	if about["company"] != "Route Technologies" || tagline["en"] != nil || tagline["bn"] != nil {
		t.Fatalf("about: %s", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/app/config", "", nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/app/config?platform=ios", "", nil), 422, "validation_failed")

	// Not configured: zeros and no URL.
	s2 := newStack(t)
	r = s2.do("GET", "/api/v1/app/config?platform=android", "", nil)
	s2.expect(r, 200, "")
	if d := r.data(); d["min_version_code"] != float64(0) || d["latest_version_code"] != float64(0) || d["update_url"] != nil {
		t.Fatalf("defaults: %s", r.raw)
	}
}

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

var mailCode = regexp.MustCompile(`\n    ([0-9]{6})\n`)

// codeOf returns the six-digit app code in a verification or reset e-mail.
func codeOf(t *testing.T, m mail.Message) string {
	t.Helper()
	g := mailCode.FindStringSubmatch(m.Text)
	if g == nil {
		t.Fatalf("no code in %q", m.Text)
	}
	return g[1]
}

// wrongCode returns a valid-looking code that differs from code.
func wrongCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func TestVerifyEmailCode(t *testing.T) {
	s := newStack(t)
	email := s.email("vcode")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	m := s.sender.waitFor(t, email, "Confirm")
	code := codeOf(t, m)
	if tokenOf(t, m) == "" {
		t.Fatal("the e-mail must still carry the link")
	}

	// Wrong codes, a malformed code and an unknown address all look alike.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": wrongCode(code)}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": "12ab56"}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": s.email("nobody"), "code": code}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code, "x": "y"}), 422, "")

	// The right code verifies and signs in (a customer account).
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code})
	s.expect(r, 200, "")
	access := r.data()["access_token"]
	if access == nil {
		access = r.data()["tokens"].(map[string]any)["access_token"]
	}
	p := s.do("GET", "/api/v1/profile", access.(string), nil)
	s.expect(p, 200, "")
	if p.data()["status"] != "active" || p.data()["email_verified"] != true {
		t.Fatalf("profile after code: %s", p.raw)
	}
	// Works once.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code}), 401, "invalid_login_code")
}

func TestVerifyEmailCodeAttemptsAndReplacement(t *testing.T) {
	s := newStack(t)
	email := s.email("vtries")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	for i := 0; i < 5; i++ {
		s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": wrongCode(code)}), 401, "invalid_login_code")
	}
	// Five wrong attempts end the code: the right one no longer works.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code}), 401, "invalid_login_code")

	// A new code replaces the old one; the link of the new e-mail works too.
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 202, "")
	m := s.sender.waitFor(t, email, "Confirm")
	newCode := codeOf(t, m)
	s.expect(s.do("POST", "/api/v1/auth/verify-email", "", map[string]string{"token": tokenOf(t, m)}), 204, "")
	// Confirmed by the link: the code of the same e-mail has nothing left
	// to confirm and is refused like a wrong one, with or without a
	// password. The link changed no credential: the password still works.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": newCode}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": newCode, "password": "another passphrase entirely"}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 200, "")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": "another passphrase entirely"}), 401, "invalid_credentials")

	// Resend for a verified or unknown address: 202, no e-mail.
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": s.email("ghost"), "purpose": "verify_email"}), 202, "")
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "other"}), 422, "validation_failed")
}

func TestVerifyEmailCodeExpires(t *testing.T) {
	s := newStack(t)
	email := s.email("vexp")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	if _, err := s.pool.Exec(context.Background(), `UPDATE account_email_codes SET created_at = now() - interval '11 minutes', expires_at = now() - interval '1 minute'
		WHERE user_id = (SELECT id FROM users WHERE email = $1)`, email); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code}), 401, "invalid_login_code")
}

func TestVerifyEmailCodePrivilegedAccount(t *testing.T) {
	s := newStack(t)
	email := s.email("vstaff")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	ctx := context.Background()
	u, err := users.GetByEmail(ctx, s.pool, email)
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, admin.RoleSupport, nil); err != nil {
		t.Fatal(err)
	}
	early := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw})
	s.expect(early, 200, "")
	// Verified, but no tokens: an account with permissions signs in with
	// its password (and its second factor). It is claimed like any other:
	// without a password in the request it has none afterwards, and the
	// session opened before is over.
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code})
	s.expect(r, 204, "")
	if u, err = users.GetByEmail(ctx, s.pool, email); err != nil || !u.EmailVerified() || u.PasswordHash != users.NoPassword {
		t.Fatalf("not verified, or the password was kept: %v", err)
	}
	s.expect(s.do("GET", "/api/v1/profile", accessOf(early), nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "invalid_credentials")
	s.sender.waitFor(t, email, "password was removed")

	// With a password in the request, that is the password to sign in with.
	second := s.email("vstaff2")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": second, "password": pw}), 202, "")
	code = codeOf(t, s.sender.waitFor(t, second, "Confirm"))
	if u, err = users.GetByEmail(ctx, s.pool, second); err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, admin.RoleSupport, nil); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": second, "code": code, "password": ownersPW}), 204, "")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": second, "password": ownersPW}), 200, "")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": second, "password": pw}), 401, "invalid_credentials")
}

// SEC-1 (ADR-0031, amendment of 2026-12-13): an account registered by
// someone else must not stay usable by that person after the owner of the
// address confirms it with a code. A is the person who registered the
// address, O the one who reads its mailbox.

const ownersPW = "the owner's own passphrase"

// pendingAccount registers email with pw and returns the verification
// e-mail (link and code); nobody has confirmed the address.
func (s *stack) pendingAccount(email string) mail.Message {
	s.t.Helper()
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	return s.sender.waitFor(s.t, email, "Confirm")
}

// passwordSignIn signs in with a password and returns the access and
// refresh tokens.
func (s *stack) passwordSignIn(email, password string) (access, refresh string) {
	s.t.Helper()
	r := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": password})
	s.expect(r, 200, "")
	tok := r.data()["tokens"].(map[string]any)
	return tok["access_token"].(string), tok["refresh_token"].(string)
}

func (s *stack) account(email string) *users.User {
	s.t.Helper()
	u, err := users.GetByEmail(context.Background(), s.pool, email)
	if err != nil {
		s.t.Fatalf("account %s: %v", email, err)
	}
	return u
}

// A registers O's address and signs in. O asks for a code, which needs no
// authentication, and confirms without a password.
func TestVerifyEmailCodeClaimsTheAccount(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	email := s.email("claim")
	s.pendingAccount(email)
	aAccess, aRefresh := s.passwordSignIn(email, pw)
	s.expect(s.do("GET", "/api/v1/profile", aAccess, nil), 200, "")

	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code})
	s.expect(r, 200, "")
	oAccess, oRefresh := r.data()["access_token"].(string), r.data()["refresh_token"].(string)
	p := s.do("GET", "/api/v1/profile", oAccess, nil)
	s.expect(p, 200, "")
	if p.data()["status"] != "active" || p.data()["email_verified"] != true {
		t.Fatalf("profile after the claim: %s", p.raw)
	}

	// A is out: the password, the access token and the refresh token.
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "invalid_credentials")
	s.expect(s.do("GET", "/api/v1/profile", aAccess, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": aRefresh}), 400, "invalid_token")
	// O's tokens work.
	s.expect(s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": oRefresh}), 200, "")

	u := s.account(email)
	if u.PasswordHash != users.NoPassword {
		t.Fatal("the registrant's password hash was kept")
	}
	var method string
	var pwSet, hadPW bool
	var revoked int
	if err := s.pool.QueryRow(ctx, `SELECT metadata->>'method', (metadata->'pw_set')::boolean, (metadata->'had_pw')::boolean,
		(metadata->'sessions_revoked')::int FROM audit_logs WHERE action = 'auth.email_verified' AND target_id = $1`,
		u.ID.String()).Scan(&method, &pwSet, &hadPW, &revoked); err != nil || method != "code" || pwSet || !hadPW || revoked != 1 {
		t.Fatalf("audit event: method %q pw_set %v had_pw %v sessions_revoked %d: %v", method, pwSet, hadPW, revoked, err)
	}
	var jobs int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload = jsonb_build_object('user_id', $2::text)`,
		auth.KindSendPasswordRemovedNotice, u.ID.String()).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("notice jobs: %d %v", jobs, err)
	}
	notice := s.sender.waitFor(t, email, "password was removed")
	if !strings.Contains(notice.Text, "https://app.example.com/forgot-password") || strings.Contains(notice.Text, code) {
		t.Fatalf("notice: %q", notice.Text)
	}
	// "Forgot password" then gives O a password of O's own.
	s.expect(s.do("POST", "/api/v1/auth/forgot-password", "", map[string]string{"email": email}), 202, "")
	reset := tokenOf(t, s.sender.waitFor(t, email, "Reset"))
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": reset, "new_password": ownersPW}), 204, "")
	s.passwordSignIn(email, ownersPW)
}

// The registrant is the owner and the client sends the password again with
// the code: it keeps working; a session opened while pending ends.
func TestVerifyEmailCodeWithTheSamePassword(t *testing.T) {
	s := newStack(t)
	email := s.email("samepw")
	m := s.pendingAccount(email)
	early, _ := s.passwordSignIn(email, pw)
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": codeOf(t, m), "password": pw})
	s.expect(r, 200, "")
	s.expect(s.do("GET", "/api/v1/profile", r.data()["access_token"].(string), nil), 200, "")
	s.passwordSignIn(email, pw)
	s.expect(s.do("GET", "/api/v1/profile", early, nil), 401, "unauthenticated")
	var notices int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1`, auth.KindSendPasswordRemovedNotice).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("notice jobs: %d %v", notices, err)
	}
	// The password is the one the account had: nothing was replaced, so
	// the address is not told about a password change either.
	if n := s.passwordChangedNotices(email); n != 0 {
		t.Fatalf("password_changed notices: %d", n)
	}
	if replaced := s.claimReplacedPassword(email); replaced {
		t.Fatal("pw_replaced is true for the same password")
	}
}

// passwordChangedNotices counts the "password was changed" security notices
// of the account (the notifications worker, which e-mails them, is not part
// of this stack).
func (s *stack) passwordChangedNotices(email string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND template = $2`,
		s.account(email).ID, string(notifications.PasswordChanged)).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// claimReplacedPassword returns pw_replaced of the account's claim, as it
// was stored in the audit log.
func (s *stack) claimReplacedPassword(email string) bool {
	s.t.Helper()
	var replaced bool
	if err := s.pool.QueryRow(context.Background(), `SELECT (metadata->'pw_replaced')::boolean FROM audit_logs
		WHERE action = 'auth.email_verified' AND target_id = $1`, s.account(email).ID.String()).Scan(&replaced); err != nil {
		s.t.Fatalf("pw_replaced: %v", err)
	}
	return replaced
}

// Racing registration: A registers first, O's registration gets the same
// 202, and O confirms with the code of the e-mail and O's password.
func TestVerifyEmailCodeAfterRacingRegistration(t *testing.T) {
	s := newStack(t)
	email := s.email("raced")
	m := s.pendingAccount(email)
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": ownersPW}), 202, "")
	s.sender.waitFor(t, email, "tried to register")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": codeOf(t, m), "password": ownersPW}), 200, "")
	s.passwordSignIn(email, ownersPW)
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "invalid_credentials")
	// A's password was replaced by a different one: the address is told, as
	// after a reset, and no "removed" notice is queued.
	if n := s.passwordChangedNotices(email); n != 1 {
		t.Fatalf("password_changed notices: %d", n)
	}
	if !s.claimReplacedPassword(email) {
		t.Fatal("pw_replaced is false for a different password")
	}
	var removed int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1`, auth.KindSendPasswordRemovedNotice).Scan(&removed); err != nil || removed != 0 {
		t.Fatalf("removed notice jobs: %d %v", removed, err)
	}
}

// A code for an address that is confirmed already changes nothing.
func TestVerifyEmailCodeForConfirmedAccount(t *testing.T) {
	s := newStack(t)
	email := s.email("done")
	m := s.pendingAccount(email)
	s.expect(s.do("POST", "/api/v1/auth/verify-email", "", map[string]string{"token": tokenOf(t, m)}), 204, "")
	access, _ := s.passwordSignIn(email, pw)
	before := s.account(email)
	for _, body := range []map[string]string{
		{"email": email, "code": codeOf(t, m)},
		{"email": email, "code": codeOf(t, m), "password": ownersPW},
		{"email": email, "code": wrongCode(codeOf(t, m)), "password": ownersPW},
	} {
		s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", body), 401, "invalid_login_code")
	}
	if after := s.account(email); after.PasswordHash != before.PasswordHash {
		t.Fatal("the password of a confirmed account changed")
	}
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
	s.passwordSignIn(email, pw)
	// No new code is sent for it either.
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 202, "")
}

// The code of an e-mail asked for by the signed-in registrant
// (resend-verification) claims the account like any other code.
func TestVerifyEmailCodeFromResendVerification(t *testing.T) {
	s := newStack(t)
	email := s.email("resent")
	s.pendingAccount(email)
	aAccess, _ := s.passwordSignIn(email, pw)
	s.expect(s.do("POST", "/api/v1/auth/resend-verification", aAccess, nil), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code}), 200, "")
	s.expect(s.do("GET", "/api/v1/profile", aAccess, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "invalid_credentials")
	if s.account(email).PasswordHash != users.NoPassword {
		t.Fatal("the registrant's password hash was kept")
	}
}

// The optional password: what the policy or the decoder rejects is 422,
// uses none of the code's attempts and leaves the code valid (the request
// still counts for the address: TestCodeConfirmationNegatives in auth);
// wrong codes change nothing.
func TestVerifyEmailCodePasswordField(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	email := s.email("pwfield")
	m := s.pendingAccount(email)
	code := codeOf(t, m)
	access, _ := s.passwordSignIn(email, pw)
	before := s.account(email)
	untouched := func(when string) {
		t.Helper()
		u := s.account(email)
		if u.PasswordHash != before.PasswordHash || u.EmailVerified() || u.Status != users.StatusPendingVerification {
			t.Fatalf("%s: the account changed", when)
		}
		s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
	}
	for name, bad := range map[string]any{
		"too short":       "short",
		"empty":           "",
		"the address":     email,
		"over the policy": strings.Repeat("ab", 65),
		"over the limit":  strings.Repeat("x", 2000),
		"null":            nil,
		"a number":        123456789012,
		"an object":       map[string]string{"value": pw},
	} {
		r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]any{"email": email, "code": code, "password": bad})
		if r.code != 422 || r.errCode() != "validation_failed" || !slices.Equal(detailFields(t, r), []string{"password"}) {
			t.Fatalf("password %s: got %d %s", name, r.code, r.raw)
		}
	}
	var attempts int
	if err := s.pool.QueryRow(ctx, `SELECT attempts FROM account_email_codes WHERE user_id = $1 AND consumed_at IS NULL`, before.ID).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("a rejected password used the code or an attempt: %d %v", attempts, err)
	}
	untouched("after rejected passwords")

	// Unknown fields are still refused.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code, "new_password": ownersPW}), 422, "validation_failed")
	// A wrong code and an unknown address, with a good password.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": wrongCode(code), "password": ownersPW}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": s.email("nobody"), "code": code, "password": ownersPW}), 401, "invalid_login_code")
	untouched("after a wrong code")
	if _, err := users.GetByEmail(ctx, s.pool, s.email("nobody")); err == nil {
		t.Fatal("an account was created for an unknown address")
	}

	// The code still works, and the password sent with it is the password.
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code, "password": ownersPW}), 200, "")
	s.passwordSignIn(email, ownersPW)
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
}

// An invited account has no password. Its address can be confirmed with a
// code, and the invitation link still sets the first password afterwards.
func TestVerifyEmailCodeInvitedAccount(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("inviter", admin.RoleSuperadmin)
	email := s.email("invitee")
	s.expect(s.do("POST", "/api/v1/admin/users", boss, map[string]string{"email": email}), 201, "")
	invitation := s.sender.waitFor(t, email, "invited")

	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "Confirm"))
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code})
	s.expect(r, 200, "")
	byCode := r.data()["access_token"].(string)
	s.expect(s.do("GET", "/api/v1/profile", byCode, nil), 200, "")

	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": tokenOf(t, invitation), "new_password": ownersPW}), 204, "")
	s.passwordSignIn(email, ownersPW)
	// Setting the password signs out everywhere, as before.
	s.expect(s.do("GET", "/api/v1/profile", byCode, nil), 401, "unauthenticated")
	var notices int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1`, auth.KindSendPasswordRemovedNotice).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("notice for an account that had no password: %d %v", notices, err)
	}
}

// A sign-in code claims an account nobody had confirmed, and only signs in
// to one that is confirmed.
func TestLoginCodeClaimsUnconfirmedAccount(t *testing.T) {
	s := newStack(t)
	email := s.email("codeclaim")
	s.pendingAccount(email)
	aAccess, _ := s.passwordSignIn(email, pw)
	s.expect(s.do("POST", "/api/v1/auth/email-code", "", map[string]string{"email": email}), 202, "")
	code := codeOf(t, s.sender.waitFor(t, email, "sign-in code"))
	r := s.do("POST", "/api/v1/auth/email-code/verify", "", map[string]string{"email": email, "code": code})
	s.expect(r, 200, "")
	s.expect(s.do("GET", "/api/v1/profile", r.data()["access_token"].(string), nil), 200, "")
	s.expect(s.do("GET", "/api/v1/profile", aAccess, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "invalid_credentials")
	s.sender.waitFor(t, email, "password was removed")

	// A confirmed account keeps its password and its sessions.
	known, access, _ := s.signUp("codeknown")
	s.expect(s.do("POST", "/api/v1/auth/email-code", "", map[string]string{"email": known}), 202, "")
	code = codeOf(t, s.sender.waitFor(t, known, "sign-in code"))
	s.expect(s.do("POST", "/api/v1/auth/email-code/verify", "", map[string]string{"email": known, "code": code}), 200, "")
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
	s.passwordSignIn(known, pw)
}

// A card account has no mailbox: codes never reach it or change it.
func TestCodesDoNotTouchCardAccounts(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	r := s.activate(s.cardNumbers(1)[0])
	s.expect(r, 201, "")
	access := accessOf(r)
	var id, cardEmail, hash, status string
	if err := s.pool.QueryRow(ctx, `SELECT id::text, email, password_hash, status FROM users WHERE kind = 'card'`).Scan(&id, &cardEmail, &hash, &status); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": cardEmail, "code": "123456", "password": ownersPW}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": cardEmail, "code": "123456"}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/email-code/verify", "", map[string]string{"email": cardEmail, "code": "123456"}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": cardEmail, "purpose": "verify_email"}), 422, "validation_failed")
	var hashAfter, statusAfter string
	var codes int
	if err := s.pool.QueryRow(ctx, `SELECT password_hash, status, (SELECT count(*) FROM account_email_codes WHERE user_id = users.id)
		FROM users WHERE id = $1`, id).Scan(&hashAfter, &statusAfter, &codes); err != nil || hashAfter != hash || statusAfter != status || codes != 0 {
		t.Fatalf("the card account changed: %q %q %d %v", hashAfter, statusAfter, codes, err)
	}
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
}

func TestResetPasswordCode(t *testing.T) {
	s := newStack(t)
	email, access, _ := s.signUp("rcode")
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "reset_password"}), 202, "")
	m := s.sender.waitFor(t, email, "Reset")
	code := codeOf(t, m)
	const newPW = "a different integration passphrase"

	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": email, "code": wrongCode(code), "new_password": newPW}), 401, "invalid_login_code")
	// A password the policy rejects does not use an attempt or the code.
	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": email, "code": code, "new_password": "short"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": email, "code": code, "new_password": newPW}), 204, "")

	// Every session is signed out; the new password works, the old does not.
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}), 401, "")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": newPW}), 200, "")
	// Works once; the link of the same e-mail still works on its own.
	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": email, "code": code, "new_password": pw}), 401, "invalid_login_code")
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": tokenOf(t, m), "new_password": pw}), 204, "")

	// A verification code cannot reset a password.
	pending := s.email("rpending")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": pending, "password": pw}), 202, "")
	vcode := codeOf(t, s.sender.waitFor(t, pending, "Confirm"))
	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": pending, "code": vcode, "new_password": newPW}), 401, "invalid_login_code")
}

func TestAccountCodeFailuresAreLimitedPerAddress(t *testing.T) {
	s := newStack(t)
	email := s.email("rlimit")
	base := s.ip
	for i := 0; i < 10; i++ {
		s.ip = base[:len(base)-1] + string(rune('0'+i))
		s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": "000000"}), 401, "invalid_login_code")
	}
	s.ip = base
	s.expect(s.do("POST", "/api/v1/auth/reset-password/code", "", map[string]string{"email": email, "code": "000000", "new_password": pw}), 429, "rate_limited")
}

func TestResendCodeIsLimitedPerAddress(t *testing.T) {
	s := newStack(t)
	email := s.email("resend")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	for i := 0; i < 3; i++ {
		s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 202, "")
	}
	s.expect(s.do("POST", "/api/v1/auth/resend-code", "", map[string]string{"email": email, "purpose": "verify_email"}), 429, "rate_limited")
}

// cardNumbers makes an approved batch of n cards and returns their numbers.
func (s *stack) cardNumbers(n int) []string {
	s.t.Helper()
	boss, _ := s.staffWithMFA("cboss", admin.RoleSuperadmin)
	maker, _ := s.staffWithMFA("cmaker", admin.RoleAdmin)
	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "app", "name": "App", "duration_days": 30, "device_limit": 3,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	s.expect(plan, 201, "")
	r := s.do("POST", "/api/v1/admin/card-batches", maker, map[string]any{"name": "App", "plan_id": plan.data()["id"], "count": n})
	s.expect(r, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/card-batches/"+r.data()["batch"].(map[string]any)["id"].(string)+"/approve", boss,
		map[string]string{"reason": "counted"}), 200, "")
	var out []string
	for _, v := range r.data()["numbers"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

func (s *stack) activate(number string) response {
	s.t.Helper()
	return s.do("POST", "/api/v1/cards/activate", "", map[string]any{"code": number,
		"device": map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(s.t)}})
}

// signInWithCard is the dashboard's card sign-in: the number alone.
func (s *stack) signInWithCard(number string, headers map[string]string) response {
	s.t.Helper()
	return s.doH("POST", "/api/v1/cards/activate", "", map[string]any{"code": number}, headers)
}

// TestCardSignInOnTheWeb covers the dashboard's card sign-in (amendment of
// 2026-12-18 to ADR-0031): the number alone signs in, without a device,
// and the refresh token travels in the HttpOnly cookie (ADR-0029).
func TestCardSignInOnTheWeb(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(2)
	web := map[string]string{"X-Token-Transport": "cookie"}

	r := s.signInWithCard(numbers[0], web)
	s.expect(r, 201, "")
	if r.data()["device"] != nil || r.data()["subscription"] == nil || r.data()["rebound"] != false {
		t.Fatalf("first sign-in: %s", r.raw)
	}
	tok := r.data()["tokens"].(map[string]any)
	if tok["refresh_token"] != "" || tok["access_token"] == "" {
		t.Fatalf("the web body must not carry the refresh token: %v", tok)
	}
	var cookie *http.Cookie
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == "routevpn_refresh" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/api/v1/auth" || len(cookie.Value) != 43 {
		t.Fatalf("refresh cookie: %+v", cookie)
	}
	// The cookie refreshes the session like a password sign-in's.
	s.expect(s.doH("POST", "/api/v1/auth/refresh", "", map[string]string{}, map[string]string{
		"X-Token-Transport": "cookie", "Cookie": "routevpn_refresh=" + cookie.Value}), 200, "")
	access := accessOf(r)
	// The account adds devices itself, up to its plan's limit (3).
	for i := 0; i < 3; i++ {
		s.expect(s.do("POST", "/api/v1/devices", access, map[string]string{"name": fmt.Sprintf("Device %d", i), "platform": "ios"}), 201, "")
	}
	s.expect(s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Fourth", "platform": "ios"}), 409, "device_limit_reached")

	// Signing in again keeps the devices and the first session.
	again := s.signInWithCard(numbers[0], web)
	s.expect(again, 200, "")
	if again.data()["rebound"] != true || again.data()["device"] != nil {
		t.Fatalf("second sign-in: %s", again.raw)
	}
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
	devs := s.do("GET", "/api/v1/devices?status=active", accessOf(again), nil)
	s.expect(devs, 200, "")
	if n := len(devs.body["data"].([]any)); n != 3 {
		t.Fatalf("active devices %d: %s", n, devs.raw)
	}
	// Without the header the refresh token stays in the body (the app).
	app := s.signInWithCard(numbers[0], nil)
	s.expect(app, 200, "")
	if app.data()["tokens"].(map[string]any)["refresh_token"] == "" || len(app.header.Values("Set-Cookie")) != 0 {
		t.Fatalf("app sign-in: %s %v", app.raw, app.header.Values("Set-Cookie"))
	}
	// A wrong number is the uniform answer; a device with no name is still
	// checked when one is sent.
	s.expect(s.signInWithCard("000000000000", web), 422, "invalid_card")
	s.expect(s.do("POST", "/api/v1/cards/activate", "", map[string]any{"code": numbers[1], "device": map[string]string{"platform": "ios"}}),
		422, "validation_failed")
}

func accessOf(r response) string {
	return r.data()["tokens"].(map[string]any)["access_token"].(string)
}

func TestCardSignInAgainAndProfile(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(3)

	first := s.activate(numbers[0])
	s.expect(first, 201, "")
	access := accessOf(first)
	p := s.do("GET", "/api/v1/profile", access, nil)
	s.expect(p, 200, "")
	if p.data()["kind"] != "card" || p.data()["card_last4"] != numbers[0][8:] {
		t.Fatalf("card profile: %s", p.raw)
	}
	// A renewal card does not change the card shown.
	s.expect(s.do("POST", "/api/v1/cards/redeem", access, map[string]string{"code": numbers[1]}), 200, "")

	// The same card on a new phone: the same account, signed in like a
	// password; the first phone stays signed in (amendment of 2026-12-18).
	again := s.activate(numbers[0])
	s.expect(again, 200, "")
	if again.data()["rebound"] != true || again.data()["subscription"].(map[string]any)["id"] != first.data()["subscription"].(map[string]any)["id"] {
		t.Fatalf("sign-in again: %s", again.raw)
	}
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 200, "")
	// The renewal card signs in too.
	byRenewal := s.activate(numbers[1])
	s.expect(byRenewal, 200, "")
	access = accessOf(byRenewal)
	if p := s.do("GET", "/api/v1/profile", access, nil); p.data()["card_last4"] != numbers[0][8:] {
		t.Fatalf("card shown after renewal: %s", p.raw)
	}
	devs := s.do("GET", "/api/v1/devices", access, nil)
	s.expect(devs, 200, "")
	active := 0
	for _, d := range devs.body["data"].([]any) {
		if d.(map[string]any)["status"] == "active" {
			active++
		}
	}
	// Three phones: the plan's device limit (3), as for an e-mail account.
	if active != 3 {
		t.Fatalf("active devices: %s", devs.raw)
	}
	// At the limit, a sign-in with a device signs in without it.
	full := s.activate(numbers[0])
	s.expect(full, 200, "")
	if full.data()["device"] != nil || full.data()["subscription"] == nil {
		t.Fatalf("sign-in at the device limit: %s", full.raw)
	}
	s.expect(s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Tablet", "platform": "android", "public_key": wgKey(t)}),
		409, "device_limit_reached")

	// A card on an e-mail account is still in use.
	_, emailAccess, _ := s.signUp("cmail")
	s.expect(s.do("POST", "/api/v1/cards/redeem", emailAccess, map[string]string{"code": numbers[2]}), 200, "")
	s.expect(s.activate(numbers[2]), 409, "card_in_use")
}

func TestCardSignInAgainIsLimitedPerCard(t *testing.T) {
	s := newStack(t)
	number := s.cardNumbers(1)[0]
	s.expect(s.activate(number), 201, "")
	for i := 0; i < 20; i++ {
		s.ip = fmt.Sprintf("%s%d", s.ip[:strings.LastIndex(s.ip, ".")+1], 10+i) // the per-address limit is 10 an hour
		s.expect(s.signInWithCard(number, nil), 200, "")
	}
	s.expect(s.activate(number), 429, "rate_limited")
}

func TestDeleteCardAccount(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(2)
	r := s.activate(numbers[0])
	s.expect(r, 201, "")
	access := accessOf(r)

	// No password to confirm with.
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"password": pw}), 401, "")
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": numbers[0], "password": pw}), 422, "validation_failed")
	// A card the account did not use, or a malformed number.
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": numbers[1]}), 422, "invalid_card")
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": "12"}), 422, "invalid_card")
	s.expect(s.do("POST", "/api/v1/profile/delete", "", map[string]string{"card_code": numbers[0]}), 401, "unauthenticated")

	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": numbers[0]}), 204, "")
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
	// The card belongs to a deleted account: it cannot sign in any more.
	s.expect(s.activate(numbers[0]), 422, "invalid_card")

	// An e-mail account confirms with its password, not a card.
	_, emailAccess, _ := s.signUp("dmail")
	s.expect(s.do("POST", "/api/v1/profile/delete", emailAccess, map[string]string{"card_code": numbers[1]}), 422, "validation_failed")
}

func TestDeleteCardAccountIsLimited(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(2)
	r := s.activate(numbers[0])
	s.expect(r, 201, "")
	access := accessOf(r)
	for i := 0; i < 5; i++ {
		s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": numbers[1]}), 422, "invalid_card")
	}
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"card_code": numbers[0]}), 429, "rate_limited")
}

func TestCardSignInAgainAfterTheTermEnded(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(2)
	first := s.activate(numbers[0])
	s.expect(first, 201, "")
	if _, err := s.pool.Exec(context.Background(), `UPDATE subscriptions SET starts_at = now() - interval '40 days',
		ends_at = now() - interval '1 minute' WHERE id = $1`, first.data()["subscription"].(map[string]any)["id"]); err != nil {
		t.Fatal(err)
	}
	// Signed in on the new phone, without a device.
	r := s.activate(numbers[0])
	s.expect(r, 200, "")
	if r.data()["rebound"] != true || r.data()["device"] != nil || r.data()["subscription"] != nil {
		t.Fatalf("sign-in after the term: %s", r.raw)
	}
	access := accessOf(r)
	// Renew, then register the phone.
	s.expect(s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)}), 403, "subscription_required")
	s.expect(s.do("POST", "/api/v1/cards/redeem", access, map[string]string{"code": numbers[1]}), 200, "")
	s.expect(s.do("POST", "/api/v1/devices", access, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)}), 201, "")
}
