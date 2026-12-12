package api

import (
	"context"
	"regexp"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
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
	// Verified by the link: the code is not needed any more, but still
	// works once (it signs in).
	s.expect(s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": newCode}), 200, "")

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
	// Verified, but no tokens: an account with permissions signs in with
	// its password (and its second factor).
	r := s.do("POST", "/api/v1/auth/verify-email/code", "", map[string]string{"email": email, "code": code})
	s.expect(r, 204, "")
	if u, err = users.GetByEmail(ctx, s.pool, email); err != nil || !u.EmailVerified() {
		t.Fatalf("not verified: %v", err)
	}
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
