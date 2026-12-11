//go:build e2e

package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/auth"
)

// The identity tests need the Mailpit API of the compose stack
// (ROUTEVPN_E2E_MAILPIT_URL) to read verification and reset e-mails. The
// admin test also needs a superadmin created with the admin CLI
// (ROUTEVPN_E2E_ADMIN_EMAIL / ROUTEVPN_E2E_ADMIN_PASSWORD); `make e2e`
// passes them through.

func mailpitURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("ROUTEVPN_E2E_MAILPIT_URL")
	if u == "" {
		t.Skip("ROUTEVPN_E2E_MAILPIT_URL is not set")
	}
	return strings.TrimRight(u, "/")
}

type apiResponse struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func (r apiResponse) data() map[string]any {
	d, _ := r.body["data"].(map[string]any)
	return d
}

func (r apiResponse) code() string {
	e, _ := r.body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func call(t *testing.T, method, path, token string, body any) apiResponse {
	t.Helper()
	return callH(t, method, path, token, body, nil)
}

func callH(t *testing.T, method, path, token string, body any, headers map[string]string) apiResponse {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, baseURL(t)+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	out := apiResponse{status: resp.StatusCode, header: resp.Header, raw: string(b)}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &out.body); err != nil {
			t.Fatalf("%s %s: not JSON: %s", method, path, b)
		}
	}
	return out
}

func must(t *testing.T, r apiResponse, status int, code string) apiResponse {
	t.Helper()
	if r.status != status || (code != "" && r.code() != code) {
		t.Fatalf("got %d %s; want %d %s", r.status, r.raw, status, code)
	}
	return r
}

var mailToken = regexp.MustCompile(`token=([A-Za-z0-9_-]{43})`)

// waitForMail polls Mailpit for the newest message to addr whose subject
// contains subject and returns the token in its link ("" if it has none).
func waitForMail(t *testing.T, addr, subject string) string {
	t.Helper()
	if g := mailToken.FindStringSubmatch(waitForMailText(t, addr, subject)); g != nil {
		return g[1]
	}
	return ""
}

// waitForMailText polls Mailpit for the newest message to addr whose
// subject contains subject and returns its text.
func waitForMailText(t *testing.T, addr, subject string) string {
	t.Helper()
	base := mailpitURL(t)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/api/v1/search?query=" + url.QueryEscape("to:"+addr))
		if err == nil {
			var list struct {
				Messages []struct {
					ID      string `json:"ID"`
					Subject string `json:"Subject"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&list)
			resp.Body.Close()
			for _, m := range list.Messages { // newest first
				if !strings.Contains(m.Subject, subject) {
					continue
				}
				r, err := client.Get(base + "/api/v1/message/" + url.PathEscape(m.ID))
				if err != nil {
					t.Fatal(err)
				}
				var msg struct {
					Text string `json:"Text"`
				}
				_ = json.NewDecoder(r.Body).Decode(&msg)
				r.Body.Close()
				return msg.Text
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("no %q e-mail to %s within 30s", subject, addr)
	return ""
}

func uniqueEmail(name string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return name + "-" + hex.EncodeToString(b) + "@example.com"
}

const e2ePassword = "end to end passphrase"

func TestRegistrationVerificationAndSessionLifecycle(t *testing.T) {
	mailpitURL(t)
	email := uniqueEmail("e2e")

	must(t, call(t, "POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": e2ePassword}), 202, "")
	tok := waitForMail(t, email, "Confirm")
	if tok == "" {
		t.Fatal("verification e-mail without token")
	}
	must(t, call(t, "POST", "/api/v1/auth/verify-email", "", map[string]string{"token": tok}), 204, "")
	must(t, call(t, "POST", "/api/v1/auth/verify-email", "", map[string]string{"token": tok}), 400, "invalid_token")

	// Registering the same address again is indistinguishable from success
	// and notifies the owner instead.
	must(t, call(t, "POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": "another passphrase!"}), 202, "")
	if waitForMail(t, email, "tried to register") != "" {
		t.Fatal("account-exists notice must not contain a token")
	}

	login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": e2ePassword}), 200, "")
	tokens := login.data()["tokens"].(map[string]any)
	access, refresh := tokens["access_token"].(string), tokens["refresh_token"].(string)
	if login.header.Get("Cache-Control") != "no-store" {
		t.Fatal("token responses must not be cacheable")
	}
	p := must(t, call(t, "GET", "/api/v1/profile", access, nil), 200, "").data()
	if p["email"] != email || p["status"] != "active" {
		t.Fatalf("profile: %v", p)
	}

	// Refresh rotation and reuse detection.
	rotated := must(t, call(t, "POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh}), 200, "").data()
	newRefresh := rotated["refresh_token"].(string)
	time.Sleep(2500 * time.Millisecond) // past the retry window
	must(t, call(t, "POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh}), 400, "invalid_token")
	// Reuse revoked the session: the current tokens are dead too.
	must(t, call(t, "POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": newRefresh}), 400, "invalid_token")
	must(t, call(t, "GET", "/api/v1/profile", rotated["access_token"].(string), nil), 401, "unauthenticated")

	// Password reset signs out everywhere.
	login = must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": e2ePassword}), 200, "")
	access = login.data()["tokens"].(map[string]any)["access_token"].(string)
	must(t, call(t, "POST", "/api/v1/auth/forgot-password", "", map[string]string{"email": email}), 202, "")
	reset := waitForMail(t, email, "Reset")
	must(t, call(t, "POST", "/api/v1/auth/reset-password", "", map[string]string{"token": reset, "new_password": "brand new e2e passphrase"}), 204, "")
	must(t, call(t, "GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
	must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": e2ePassword}), 401, "invalid_credentials")

	// Logout.
	login = must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": "brand new e2e passphrase"}), 200, "")
	access = login.data()["tokens"].(map[string]any)["access_token"].(string)
	must(t, call(t, "POST", "/api/v1/auth/logout", access, nil), 204, "")
	must(t, call(t, "GET", "/api/v1/profile", access, nil), 401, "unauthenticated")

	// Customers never reach the admin API.
	login = must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": "brand new e2e passphrase"}), 200, "")
	access = login.data()["tokens"].(map[string]any)["access_token"].(string)
	must(t, call(t, "GET", "/api/v1/admin/users", access, nil), 403, "mfa_enrollment_required")
}

// superadmin is the CLI-created superadmin's session, enrolled in 2FA once
// per test run and shared by every test that needs the admin API.
var superadmin struct {
	once     sync.Once
	access   string
	recovery []any
	skip     string
}

// adminSession signs the superadmin in and enrols 2FA (asserting that the
// admin API is refused before enrolment). It runs once per test binary.
func adminSession(t *testing.T) (string, []any) {
	t.Helper()
	mailpitURL(t)
	email, password := os.Getenv("ROUTEVPN_E2E_ADMIN_EMAIL"), os.Getenv("ROUTEVPN_E2E_ADMIN_PASSWORD")
	if email == "" || password == "" {
		t.Skip("ROUTEVPN_E2E_ADMIN_EMAIL / ROUTEVPN_E2E_ADMIN_PASSWORD are not set")
	}
	superadmin.once.Do(func() {
		login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": password}), 200, "")
		if login.data()["mfa_required"] == true {
			superadmin.skip = "the superadmin already has 2FA (stack reused); run against a fresh stack"
			return
		}
		access := login.data()["tokens"].(map[string]any)["access_token"].(string)
		must(t, call(t, "GET", "/api/v1/admin/users", access, nil), 403, "mfa_enrollment_required")
		setup := must(t, call(t, "POST", "/api/v1/profile/2fa/setup", access, nil), 200, "").data()
		secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup["secret"].(string))
		if err != nil {
			t.Fatal(err)
		}
		// Enrolment needs the password as well as a session.
		must(t, call(t, "POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": "not the password", "code": auth.TOTPCode(secret, time.Now())}), 401, "invalid_credentials")
		enabled := must(t, call(t, "POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": password, "code": auth.TOTPCode(secret, time.Now())}), 200, "").data()
		recovery := enabled["recovery_codes"].([]any)
		if len(recovery) != 10 {
			t.Fatalf("recovery codes: %v", enabled)
		}
		superadmin.access, superadmin.recovery = access, recovery
	})
	if superadmin.skip != "" {
		t.Skip(superadmin.skip)
	}
	if superadmin.access == "" {
		t.Fatal("superadmin bootstrap failed in an earlier test")
	}
	return superadmin.access, superadmin.recovery
}

func TestSuperadminBootstrapAndTwoFactor(t *testing.T) {
	access, recovery := adminSession(t)
	email, password := os.Getenv("ROUTEVPN_E2E_ADMIN_EMAIL"), os.Getenv("ROUTEVPN_E2E_ADMIN_PASSWORD")

	users := must(t, call(t, "GET", "/api/v1/admin/users?limit=5", access, nil), 200, "")
	if len(users.body["data"].([]any)) == 0 {
		t.Fatal("admin user search returned nothing")
	}
	must(t, call(t, "GET", "/api/v1/admin/roles", access, nil), 200, "")
	audit := must(t, call(t, "GET", "/api/v1/admin/audit-logs?action=admin.superadmin_created", access, nil), 200, "")
	if len(audit.body["data"].([]any)) == 0 {
		t.Fatal("CLI bootstrap was not audited")
	}

	// A new sign-in now needs the second factor; a recovery code works once.
	login := must(t, call(t, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": password}), 200, "")
	if login.data()["mfa_required"] != true {
		t.Fatalf("login after enrolment: %v", login.data())
	}
	challenge := login.data()["mfa"].(map[string]any)["token"].(string)
	must(t, call(t, "POST", "/api/v1/auth/mfa/verify", "", map[string]string{"mfa_token": challenge, "code": "000000"}), 401, "invalid_mfa_code")
	pair := must(t, call(t, "POST", "/api/v1/auth/mfa/verify", "", map[string]string{"mfa_token": challenge, "code": recovery[0].(string)}), 200, "").data()
	must(t, call(t, "GET", "/api/v1/admin/permissions", pair["access_token"].(string), nil), 200, "")
}
