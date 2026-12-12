package api

import (
	"testing"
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
