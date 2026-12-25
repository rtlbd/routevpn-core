package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/cache"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/config/configtest"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/health"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// TestAdminRoutesDeclarePermissions: every route under /api/v1/admin comes
// from the admin route table, so none can be mounted without a permission,
// and every declared permission exists in the catalogue.
func TestAdminRoutesDeclarePermissions(t *testing.T) {
	h, _ := newTestRouter(t, nil)
	table := map[string]bool{}
	for _, ar := range v1.AdminRoutes() {
		if !admin.Known(ar.Permission) {
			t.Errorf("%s %s requires unknown permission %q", ar.Method, ar.Pattern, ar.Permission)
		}
		table[ar.Method+" /api/v1/admin"+ar.Pattern] = true
	}
	n := 0
	_ = chi.Walk(h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/api/v1/admin") {
			n++
			if !table[method+" "+route] {
				t.Errorf("admin route %s %s is not in the permission table", method, route)
			}
		}
		return nil
	})
	if n != len(table) {
		t.Fatalf("walked %d admin routes, table has %d", n, len(table))
	}
}

type captureSender struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (c *captureSender) Send(_ context.Context, m mail.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, m)
	return nil
}

// waitFor returns the first message to addr, waiting for the worker.
func (c *captureSender) waitFor(t *testing.T, addr, subject string) mail.Message {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i, m := range c.msgs {
			if m.To == addr && strings.Contains(m.Subject, subject) {
				c.msgs = append(c.msgs[:i], c.msgs[i+1:]...)
				c.mu.Unlock()
				return m
			}
		}
		c.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("no %q e-mail to %s", subject, addr)
	return mail.Message{}
}

type stack struct {
	t      *testing.T
	h      http.Handler
	sender *captureSender
	ip     string
	suffix string
	pool   *pgxpool.Pool
	// nodes are the node addresses the origin middleware checks; tests
	// that give a node an address Refresh them.
	nodes *vpn.NodeAddresses
	// deps are the services behind the router.
	deps v1.Deps
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newStack runs the real API router and a real queue runner against fresh
// PostgreSQL and the test Valkey. A random client IP and e-mail suffix keep
// rate-limit counters in the shared Valkey independent between runs.
func newStack(t *testing.T, extraEnv ...map[string]string) *stack {
	t.Helper()
	pool, dsn := dbtest.NewMigratedPool(t)
	return newStackOn(t, pool, pool, dsn, extraEnv...)
}

// newStackOn is newStack with a pool of their own for the services behind
// the router; the queue runner and the test's fixtures use pool.
func newStackOn(t *testing.T, services, pool *pgxpool.Pool, dsn string, extraEnv ...map[string]string) *stack {
	t.Helper()
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set")
	}
	env := configtest.APIEnv(t, dsn)
	env["VALKEY_ADDRS"] = addr
	env["VALKEY_PASSWORD"] = os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD")
	for _, extra := range extraEnv {
		for k, v := range extra {
			env[k] = v
		}
	}
	cfg, err := config.Load(config.FromMap(env, nil), config.ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vk, err := cache.Connect(ctx, cfg, "identity-test", logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vk.Close)
	reg := prometheus.NewRegistry()
	deps, err := NewIdentity(cfg, services, vk, reg, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	ready := health.NewReadiness(time.Second, logger.Discard(), reg)
	// The node addresses as the API process loads them; loaded once here
	// (the test's nodes get IP literals, set after this).
	nodeAddrs := vpn.NewNodeAddresses(vpn.NodeAddressOptions{Hosts: vpn.NodeHosts(pool)})
	if err := nodeAddrs.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	h := NewRouter(RouterDeps{Log: logger.Discard(), HTTP: config.HTTPConfig{MaxBodyBytes: 1 << 20, RequestTimeout: 30 * time.Second},
		Metrics: telemetry.NewHTTPMetrics(reg, "public"), Readiness: ready, Nodes: nodeAddrs, AuditLocation: cfg.Audit.RecordLocation, V1: deps})

	sender := &captureSender{}
	mailer, err := auth.NewMailer(pool, sender, "https://app.example.com", logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	registry := queue.NewRegistry()
	if err := mailer.Register(registry); err != nil {
		t.Fatal(err)
	}
	runner, err := queue.NewRunner(queue.RunnerConfig{WorkerID: "identity-test", Queues: []string{"default"}, Concurrency: 2,
		PollInterval: 20 * time.Millisecond, LeaseGrace: time.Second, ShutdownTimeout: 5 * time.Second,
		ReaperInterval: time.Minute, JobRetention: time.Hour, Backoff: queue.Backoff{Base: 10 * time.Millisecond, Max: 100 * time.Millisecond}},
		queue.NewStore(pool), registry, queue.NewMetrics(reg), logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = runner.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return &stack{t: t, h: h, sender: sender, ip: fmt.Sprintf("10.%d.%d.%d", b[0], b[1], b[2]), suffix: randomHex(4), pool: pool,
		nodes: nodeAddrs, deps: deps}
}

func (s *stack) email(name string) string { return name + "-" + s.suffix + "@example.com" }

type response struct {
	code   int
	header http.Header
	body   map[string]any
	raw    string
}

func (r response) data() map[string]any {
	d, _ := r.body["data"].(map[string]any)
	return d
}

func (r response) errCode() string {
	e, _ := r.body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func (s *stack) do(method, path, token string, body any) response {
	s.t.Helper()
	return s.doH(method, path, token, body, nil)
}

// doH is do with extra request headers.
func (s *stack) doH(method, path, token string, body any, headers map[string]string) response {
	s.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = s.ip + ":4321"
	req.Header.Set("User-Agent", "identity-test")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	out := response{code: rec.Code, header: rec.Header(), raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			s.t.Fatalf("%s %s: invalid JSON %q", method, path, rec.Body.String())
		}
	}
	return out
}

func (s *stack) expect(r response, code int, errCode string) {
	s.t.Helper()
	if r.code != code || (errCode != "" && r.errCode() != errCode) {
		s.t.Fatalf("got %d %s, want %d %s", r.code, r.raw, code, errCode)
	}
}

var linkToken = regexp.MustCompile(`token=([A-Za-z0-9_-]{43})`)

func tokenOf(t *testing.T, m mail.Message) string {
	t.Helper()
	g := linkToken.FindStringSubmatch(m.Text)
	if g == nil {
		t.Fatalf("no token in %q", m.Text)
	}
	return g[1]
}

const pw = "integration test passphrase"

// signUp registers, verifies and signs in; it returns the access token.
func (s *stack) signUp(name string) (email, access, refresh string) {
	s.t.Helper()
	email = s.email(name)
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	m := s.sender.waitFor(s.t, email, "Confirm")
	s.expect(s.do("POST", "/api/v1/auth/verify-email", "", map[string]string{"token": tokenOf(s.t, m)}), 204, "")
	r := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw})
	s.expect(r, 200, "")
	tok := r.data()["tokens"].(map[string]any)
	return email, tok["access_token"].(string), tok["refresh_token"].(string)
}

func TestIdentityHTTPFlow(t *testing.T) {
	s := newStack(t)
	email, access, refresh := s.signUp("alice")

	// Profile.
	r := s.do("GET", "/api/v1/profile", access, nil)
	s.expect(r, 200, "")
	d := r.data()
	if d["email"] != email || d["status"] != "active" || d["email_verified"] != true || d["mfa_enabled"] != false {
		t.Fatalf("profile: %v", d)
	}
	if roles := d["roles"].([]any); len(roles) != 1 || roles[0] != "customer" {
		t.Fatalf("roles: %v", roles)
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Fatal("authenticated responses must not be cached")
	}
	r = s.do("PATCH", "/api/v1/profile", access, map[string]any{"display_name": "Alice", "timezone": "Asia/Dhaka"})
	s.expect(r, 200, "")
	if r.data()["display_name"] != "Alice" || r.data()["timezone"] != "Asia/Dhaka" {
		t.Fatalf("patched: %v", r.data())
	}
	r = s.do("PATCH", "/api/v1/profile", access, map[string]any{"display_name": nil})
	if s.expect(r, 200, ""); r.data()["display_name"] != nil {
		t.Fatal("null must clear the display name")
	}
	s.expect(s.do("PATCH", "/api/v1/profile", access, map[string]any{"locale": nil}), 422, "validation_failed")
	s.expect(s.do("PATCH", "/api/v1/profile", access, map[string]any{"timezone": "Mars/Base"}), 422, "validation_failed")

	// Authentication failures.
	r = s.do("GET", "/api/v1/profile", "", nil)
	s.expect(r, 401, "unauthenticated")
	if !strings.HasPrefix(r.header.Get("WWW-Authenticate"), "Bearer") {
		t.Fatal("401 must carry WWW-Authenticate")
	}
	s.expect(s.do("GET", "/api/v1/profile", "not-a-jwt", nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": "wrong passphrase!"}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]any{"email": email, "password": pw, "remember": true}), 422, "validation_failed")

	// Registration with a taken address looks like success.
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": "something else entirely"}), 202, "")
	s.sender.waitFor(t, email, "tried to register")

	// Refresh rotation.
	r = s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	s.expect(r, 200, "")
	if r.data()["token_type"] != "Bearer" || r.data()["expires_in"].(float64) < 800 {
		t.Fatalf("token response: %v", r.data())
	}
	newAccess := r.data()["access_token"].(string)
	s.expect(s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh}), 400, "invalid_token")

	// Sessions.
	r = s.do("GET", "/api/v1/profile/sessions", newAccess, nil)
	s.expect(r, 200, "")
	list := r.body["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["current"] != true {
		t.Fatalf("sessions: %v", list)
	}
	s.expect(s.do("DELETE", "/api/v1/profile/sessions/not-a-uuid", newAccess, nil), 400, "invalid_request")

	// Customers cannot reach the admin API.
	s.expect(s.do("GET", "/api/v1/admin/users", newAccess, nil), 403, "mfa_enrollment_required")

	// Password reset.
	s.expect(s.do("POST", "/api/v1/auth/forgot-password", "", map[string]string{"email": email}), 202, "")
	reset := tokenOf(t, s.sender.waitFor(t, email, "Reset"))
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": reset, "new_password": "short"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": reset, "new_password": "a whole new passphrase"}), 204, "")
	s.expect(s.do("GET", "/api/v1/profile", newAccess, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/reset-password", "", map[string]string{"token": reset, "new_password": "a whole new passphrase"}), 400, "invalid_token")

	// Logout.
	r = s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": "a whole new passphrase"})
	s.expect(r, 200, "")
	access = r.data()["tokens"].(map[string]any)["access_token"].(string)
	s.expect(s.do("POST", "/api/v1/auth/logout", access, nil), 204, "")
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 401, "unauthenticated")
}

func totpNow(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return auth.TOTPCode(raw, at)
}

func TestAdminHTTPRequiresMFAAndPermissions(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	pool := s.pool

	mk := func(name, role string) (string, string) {
		email, access, _ := s.signUp(name)
		u, err := users.GetByEmail(ctx, pool, email)
		if err != nil {
			t.Fatal(err)
		}
		if err := (admin.Repository{}).GrantRole(ctx, pool, u.ID, role, nil); err != nil {
			t.Fatal(err)
		}
		return access, u.ID.String()
	}
	bossAccess, bossID := mk("boss", admin.RoleSuperadmin)
	supAccess, _ := mk("support", admin.RoleSupport)
	_, custAccess, _ := s.signUp("customer")
	custID := s.do("GET", "/api/v1/profile", custAccess, nil).data()["id"].(string)

	// Staff without 2FA are refused.
	s.expect(s.do("GET", "/api/v1/admin/users", bossAccess, nil), 403, "mfa_enrollment_required")

	enrol := func(access string) {
		r := s.do("POST", "/api/v1/profile/2fa/setup", access, nil)
		s.expect(r, 200, "")
		secret := r.data()["secret"].(string)
		if !strings.HasPrefix(r.data()["otpauth_uri"].(string), "otpauth://totp/") {
			t.Fatalf("setup: %v", r.data())
		}
		s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"code": "000000"}), 422, "validation_failed")
		s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": "wrong passphrase!!", "code": totpNow(t, secret, time.Now())}), 401, "invalid_credentials")
		s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": "000000"}), 401, "invalid_mfa_code")
		r = s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": totpNow(t, secret, time.Now())})
		s.expect(r, 200, "")
		if n := len(r.data()["recovery_codes"].([]any)); n != 10 {
			t.Fatalf("%d recovery codes", n)
		}
	}
	enrol(bossAccess)
	enrol(supAccess)

	r := s.do("GET", "/api/v1/admin/users?limit=2", bossAccess, nil)
	s.expect(r, 200, "")
	if n := len(r.body["data"].([]any)); n != 2 {
		t.Fatalf("page size %d", n)
	}
	next := r.body["meta"].(map[string]any)["pagination"].(map[string]any)["next_cursor"].(string)
	r = s.do("GET", "/api/v1/admin/users?limit=2&cursor="+next, bossAccess, nil)
	s.expect(r, 200, "")
	if n := len(r.body["data"].([]any)); n != 1 {
		t.Fatalf("second page size %d", n)
	}
	s.expect(s.do("GET", "/api/v1/admin/users?status=bogus", bossAccess, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/users?cursor=@@@", bossAccess, nil), 422, "validation_failed")

	// Support can read users and sessions, but not roles or audit logs.
	s.expect(s.do("GET", "/api/v1/admin/users/"+custID, supAccess, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/admin/users/"+custID+"/sessions", supAccess, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/admin/roles", supAccess, nil), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/admin/audit-logs", supAccess, nil), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/users/"+custID+"/suspend", supAccess, map[string]string{"reason": "x"}), 403, "forbidden")
	// ... and cannot act on a more privileged account.
	s.expect(s.do("GET", "/api/v1/admin/users/"+bossID+"/sessions", supAccess, nil), 403, "forbidden")

	// Superadmin manages the customer.
	r = s.do("POST", "/api/v1/admin/users/"+custID+"/suspend", bossAccess, map[string]string{"reason": "chargeback"})
	s.expect(r, 200, "")
	if r.data()["status"] != "suspended" || r.data()["suspended_reason"] != "chargeback" {
		t.Fatalf("suspend: %v", r.data())
	}
	s.expect(s.do("GET", "/api/v1/profile", custAccess, nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": s.email("customer"), "password": pw}), 403, "account_suspended")
	s.expect(s.do("POST", "/api/v1/admin/users/"+custID+"/reactivate", bossAccess, nil), 200, "")
	s.expect(s.do("POST", "/api/v1/admin/users/"+bossID+"/suspend", bossAccess, map[string]string{"reason": "self"}), 403, "forbidden")

	// Roles.
	r = s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "auditor", "description": "Reads audit logs", "permissions": []string{"audit:read"}})
	s.expect(r, 201, "")
	roleID := r.data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "bad", "permissions": []string{"nodes:destroy"}}), 422, "validation_failed")
	// Roles with permissions need the account's second factor first.
	s.expect(s.do("PUT", "/api/v1/admin/users/"+custID+"/roles", bossAccess, map[string]any{"roles": []string{"customer", "auditor"}}), 409, "conflict")
	if _, err := s.pool.Exec(ctx, `INSERT INTO user_totp (user_id, secret_ciphertext, enabled_at) VALUES ($1, decode(repeat('00', 48), 'hex'), now())`, custID); err != nil {
		t.Fatal(err)
	}
	r = s.do("PUT", "/api/v1/admin/users/"+custID+"/roles", bossAccess, map[string]any{"roles": []string{"customer", "auditor"}})
	s.expect(r, 200, "")
	if n := len(r.data()["roles"].([]any)); n != 2 {
		t.Fatalf("roles: %v", r.data())
	}
	s.expect(s.do("DELETE", "/api/v1/admin/roles/"+roleID, bossAccess, nil), 409, "conflict")
	s.expect(s.do("PUT", "/api/v1/admin/users/"+custID+"/roles", bossAccess, map[string]any{}), 422, "validation_failed")
	s.expect(s.do("PUT", "/api/v1/admin/users/"+bossID+"/roles", bossAccess, map[string]any{"roles": []string{}}), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/admin/permissions", bossAccess, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/admin/users/00000000-0000-7000-8000-000000000000/roles", bossAccess, nil), 404, "not_found")

	// A custom role with roles:read alone can read a user's roles (the route
	// must not require users:read as well), but nothing else.
	s.expect(s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "role-viewer", "permissions": []string{"roles:read"}}), 201, "")
	viewerAccess, _ := mk("viewer", "role-viewer")
	enrol(viewerAccess)
	r = s.do("GET", "/api/v1/admin/users/"+custID+"/roles", viewerAccess, nil)
	s.expect(r, 200, "")
	s.expect(s.do("GET", "/api/v1/admin/users/"+custID, viewerAccess, nil), 403, "forbidden")

	// Invitation.
	r = s.do("POST", "/api/v1/admin/users", bossAccess, map[string]string{"email": s.email("invitee")})
	s.expect(r, 201, "")
	if r.data()["has_password"] != false || r.header.Get("Location") == "" {
		t.Fatalf("invite: %v", r.data())
	}
	s.sender.waitFor(t, s.email("invitee"), "invited")
	s.expect(s.do("POST", "/api/v1/admin/users", bossAccess, map[string]string{"email": s.email("invitee")}), 409, "conflict")

	// Audit log.
	r = s.do("GET", "/api/v1/admin/audit-logs?action=admin.user_suspended", bossAccess, nil)
	s.expect(r, 200, "")
	entries := r.body["data"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["target_id"] != custID || entries[0].(map[string]any)["client_ip"] != s.ip {
		t.Fatalf("audit: %v", entries)
	}
	if strings.Contains(s.do("GET", "/api/v1/admin/audit-logs?limit=100", bossAccess, nil).raw, pw) {
		t.Fatal("password found in audit log")
	}

	// Delete.
	s.expect(s.do("DELETE", "/api/v1/admin/users/"+custID, bossAccess, nil), 204, "")
	r = s.do("GET", "/api/v1/admin/users/"+custID, bossAccess, nil)
	if s.expect(r, 200, ""); r.data()["status"] != "deleted" || strings.Contains(r.data()["email"].(string), "customer") {
		t.Fatalf("deleted: %v", r.data())
	}
}

// TestRemainingHandlersOverHTTP exercises every handler not covered above,
// so wiring mistakes (field names, permissions, status codes) surface here.
func TestRemainingHandlersOverHTTP(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()

	// Profile: resend verification, 2FA status/regenerate/disable, sessions,
	// password change, self-deletion.
	email := s.email("pending")
	s.expect(s.do("POST", "/api/v1/auth/register", "", map[string]string{"email": email, "password": pw}), 202, "")
	s.sender.waitFor(t, email, "Confirm")
	r := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw})
	pendingAccess := r.data()["tokens"].(map[string]any)["access_token"].(string)
	s.expect(s.do("POST", "/api/v1/auth/resend-verification", pendingAccess, nil), 202, "")
	s.sender.waitFor(t, email, "Confirm")

	email, access, _ := s.signUp("profile")
	second := s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}).data()["tokens"].(map[string]any)
	r = s.do("GET", "/api/v1/profile/2fa", access, nil)
	if s.expect(r, 200, ""); r.data()["enabled"] != false || r.data()["pending"] != false {
		t.Fatalf("2fa status: %v", r.data())
	}
	sessions := s.do("GET", "/api/v1/profile/sessions", access, nil).body["data"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("sessions: %v", sessions)
	}
	s.expect(s.do("DELETE", "/api/v1/profile/sessions/"+second["session_id"].(string), access, nil), 204, "")
	s.expect(s.do("GET", "/api/v1/profile", second["access_token"].(string), nil), 401, "unauthenticated")
	s.expect(s.do("DELETE", "/api/v1/profile/sessions/"+second["session_id"].(string), access, nil), 404, "not_found")

	setup := s.do("POST", "/api/v1/profile/2fa/setup", access, nil).data()
	codes := s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": totpNow(t, setup["secret"].(string), time.Now())}).data()["recovery_codes"].([]any)
	s.expect(s.do("POST", "/api/v1/profile/2fa/recovery-codes", access, map[string]string{"code": codes[0].(string)}), 401, "invalid_mfa_code")
	s.expect(s.do("POST", "/api/v1/profile/2fa/recovery-codes", access, map[string]string{}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/2fa/disable", access, map[string]string{"password": "wrong passphrase!!", "code": codes[0].(string)}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/profile/2fa/disable", access, map[string]string{"password": pw, "code": codes[0].(string)}), 204, "")
	s.expect(s.do("POST", "/api/v1/profile/2fa/disable", access, map[string]string{"password": pw, "code": codes[1].(string)}), 409, "conflict")

	s.expect(s.do("POST", "/api/v1/profile/password", access, map[string]string{"current_password": "wrong passphrase!!", "new_password": "another long passphrase"}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/profile/password", access, map[string]string{"current_password": pw, "new_password": pw}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/password", access, map[string]string{"current_password": pw, "new_password": "another long passphrase"}), 204, "")
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"password": pw}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/profile/delete", access, map[string]string{"password": "another long passphrase"}), 204, "")
	s.expect(s.do("GET", "/api/v1/profile", access, nil), 401, "unauthenticated")

	// Admin: user update, sessions, roles get/patch/delete.
	bossEmail, bossAccess, _ := s.signUp("boss2")
	boss, _ := users.GetByEmail(ctx, s.pool, bossEmail)
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, boss.ID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	setup = s.do("POST", "/api/v1/profile/2fa/setup", bossAccess, nil).data()
	s.expect(s.do("POST", "/api/v1/profile/2fa/enable", bossAccess, map[string]string{"password": pw, "code": totpNow(t, setup["secret"].(string), time.Now())}), 200, "")
	_, custAccess, _ := s.signUp("cust2")
	custID := s.do("GET", "/api/v1/profile", custAccess, nil).data()["id"].(string)

	r = s.do("PATCH", "/api/v1/admin/users/"+custID, bossAccess, map[string]any{"display_name": "Cust", "metadata": map[string]any{"tier": "gold", "n": 3}})
	if s.expect(r, 200, ""); r.data()["display_name"] != "Cust" || r.data()["metadata"].(map[string]any)["tier"] != "gold" {
		t.Fatalf("admin patch: %v", r.data())
	}
	s.expect(s.do("PATCH", "/api/v1/admin/users/"+custID, bossAccess, map[string]any{"metadata": nil}), 422, "validation_failed")
	s.expect(s.do("PATCH", "/api/v1/admin/users/"+custID, bossAccess, map[string]any{}), 400, "invalid_request")
	s.expect(s.do("PATCH", "/api/v1/admin/users/"+custID, bossAccess, map[string]any{"email": "x@example.com"}), 422, "validation_failed")

	list := s.do("GET", "/api/v1/admin/users/"+custID+"/sessions", bossAccess, nil).body["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["current"] != false {
		t.Fatalf("admin sessions: %v", list)
	}
	r = s.do("DELETE", "/api/v1/admin/users/"+custID+"/sessions", bossAccess, nil)
	if s.expect(r, 200, ""); r.data()["revoked"].(float64) != 1 {
		t.Fatalf("revoked: %v", r.data())
	}
	s.expect(s.do("GET", "/api/v1/profile", custAccess, nil), 401, "unauthenticated")

	roleID := s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "ops-viewer", "permissions": []string{"users:read"}}).data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "Bad Name"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/roles", bossAccess, map[string]any{"name": "ops-viewer"}), 409, "conflict")
	r = s.do("PATCH", "/api/v1/admin/roles/"+roleID, bossAccess, map[string]any{"description": "Read-only", "permissions": []string{"users:read", "audit:read"}})
	if s.expect(r, 200, ""); len(r.data()["permissions"].([]any)) != 2 || r.data()["description"] != "Read-only" {
		t.Fatalf("role patch: %v", r.data())
	}
	s.expect(s.do("PATCH", "/api/v1/admin/roles/"+roleID, bossAccess, map[string]any{}), 400, "invalid_request")
	r = s.do("GET", "/api/v1/admin/roles/"+roleID, bossAccess, nil)
	if s.expect(r, 200, ""); r.data()["name"] != "ops-viewer" || r.data()["is_system"] != false {
		t.Fatalf("role get: %v", r.data())
	}
	roles := s.do("GET", "/api/v1/admin/roles", bossAccess, nil).body["data"].([]any)
	var superID string
	for _, x := range roles {
		if x.(map[string]any)["name"] == admin.RoleSuperadmin {
			superID = x.(map[string]any)["id"].(string)
		}
	}
	s.expect(s.do("PATCH", "/api/v1/admin/roles/"+superID, bossAccess, map[string]any{"description": "x"}), 409, "conflict")
	s.expect(s.do("DELETE", "/api/v1/admin/roles/"+roleID, bossAccess, nil), 204, "")
	s.expect(s.do("GET", "/api/v1/admin/roles/"+roleID, bossAccess, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/roles/not-a-uuid", bossAccess, nil), 400, "invalid_request")

	// Audit log filters and pagination.
	r = s.do("GET", "/api/v1/admin/audit-logs?limit=2", bossAccess, nil)
	s.expect(r, 200, "")
	next := r.body["meta"].(map[string]any)["pagination"].(map[string]any)["next_cursor"].(string)
	page2 := s.do("GET", "/api/v1/admin/audit-logs?limit=2&cursor="+next, bossAccess, nil).body["data"].([]any)
	first := r.body["data"].([]any)
	if len(page2) != 2 || page2[0].(map[string]any)["id"].(float64) >= first[1].(map[string]any)["id"].(float64) {
		t.Fatalf("audit pagination: %v / %v", first, page2)
	}
	r = s.do("GET", "/api/v1/admin/audit-logs?actor_id="+boss.ID.String()+"&target_type=role", bossAccess, nil)
	for _, e := range r.body["data"].([]any) {
		m := e.(map[string]any)
		if m["actor_id"] != boss.ID.String() || m["target_type"] != "role" {
			t.Fatalf("audit filter: %v", m)
		}
	}
	s.expect(s.do("GET", "/api/v1/admin/audit-logs?actor_id=nope", bossAccess, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/audit-logs?from=yesterday", bossAccess, nil), 422, "validation_failed")
}

// TestWebCookieRefresh covers the web token transport (ADR-0029): the
// refresh token travels only in an HttpOnly, SameSite=Strict cookie scoped
// to /api/v1/auth, never in a body.
func TestWebCookieRefresh(t *testing.T) {
	s := newStack(t)
	email, _, _ := s.signUp("webby")
	web := map[string]string{"X-Token-Transport": "cookie"}

	cookieOf := func(r response) *http.Cookie {
		t.Helper()
		for _, c := range (&http.Response{Header: r.header}).Cookies() {
			if c.Name == "routevpn_refresh" {
				return c
			}
		}
		t.Fatalf("no refresh cookie in %v", r.header.Values("Set-Cookie"))
		return nil
	}

	r := s.doH("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}, web)
	s.expect(r, 200, "")
	tok := r.data()["tokens"].(map[string]any)
	if tok["refresh_token"] != "" || tok["access_token"] == "" {
		t.Fatalf("web login body must not carry the refresh token: %v", tok)
	}
	c := cookieOf(r)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/api/v1/auth" || c.MaxAge < 3600 || len(c.Value) != 43 {
		t.Fatalf("cookie attributes: %+v", c)
	}

	// Refresh from the cookie, with an empty object body.
	r = s.doH("POST", "/api/v1/auth/refresh", "", map[string]string{}, map[string]string{
		"X-Token-Transport": "cookie", "Cookie": "routevpn_refresh=" + c.Value})
	s.expect(r, 200, "")
	if r.data()["refresh_token"] != "" {
		t.Fatal("web refresh body must not carry the refresh token")
	}
	next := cookieOf(r)
	if next.Value == c.Value {
		t.Fatal("refresh must rotate the cookie")
	}
	access := r.data()["access_token"].(string)

	// Without the header the cookie is ignored (no cross-site use).
	s.expect(s.doH("POST", "/api/v1/auth/refresh", "", map[string]string{}, map[string]string{
		"Cookie": "routevpn_refresh=" + next.Value}), 422, "validation_failed")

	// Logout clears the cookie.
	r = s.doH("POST", "/api/v1/auth/logout", access, nil, web)
	s.expect(r, 204, "")
	if cookieOf(r).MaxAge >= 0 {
		t.Fatal("web logout must clear the cookie")
	}

	// Reusing the rotated-out cookie fails and clears it.
	r = s.doH("POST", "/api/v1/auth/refresh", "", map[string]string{}, map[string]string{
		"X-Token-Transport": "cookie", "Cookie": "routevpn_refresh=" + c.Value})
	s.expect(r, 400, "invalid_token")
	if cookieOf(r).MaxAge >= 0 {
		t.Fatal("a failed web refresh must clear the cookie")
	}
}

// A browser that navigates while a refresh is in flight drops the response
// and keeps the old cookie (ADR-0029). Within the race window the old token
// is accepted once more while its successor is unused.
func TestWebCookieRefreshRace(t *testing.T) {
	s := newStack(t)
	email, _, _ := s.signUp("racer")
	web := map[string]string{"X-Token-Transport": "cookie"}
	cookie := func(r response) string {
		t.Helper()
		for _, c := range (&http.Response{Header: r.header}).Cookies() {
			if c.Name == "routevpn_refresh" && c.MaxAge > 0 {
				return c.Value
			}
		}
		t.Fatalf("no refresh cookie in %v", r.header.Values("Set-Cookie"))
		return ""
	}
	refresh := func(v string) response {
		return s.doH("POST", "/api/v1/auth/refresh", "", map[string]string{}, map[string]string{
			"X-Token-Transport": "cookie", "Cookie": "routevpn_refresh=" + v})
	}
	login := func() string {
		r := s.doH("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw}, web)
		s.expect(r, 200, "")
		return cookie(r)
	}

	// The response to c0's refresh is lost; c0 is presented again.
	c0 := login()
	r := refresh(c0)
	s.expect(r, 200, "")
	c1 := cookie(r)
	r = refresh(c0)
	s.expect(r, 200, "")
	c2 := cookie(r)
	if c2 == c1 || c2 == c0 {
		t.Fatal("the retry must issue a new token")
	}
	// The lost successor no longer works, without ending the session.
	s.expect(refresh(c1), 400, "invalid_token")
	r = refresh(c2)
	s.expect(r, 200, "")
	c3 := cookie(r)
	// Only once: c0 again now meets a successor that was used.
	s.expect(refresh(c0), 400, "invalid_token")
	s.expect(refresh(c3), 200, "")

	// Mobile clients (token in the body) keep the strict behaviour.
	r = s.do("POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": pw})
	s.expect(r, 200, "")
	b0 := r.data()["tokens"].(map[string]any)["refresh_token"].(string)
	s.expect(s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": b0}), 200, "")
	s.expect(s.do("POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": b0}), 400, "invalid_token")
}
