package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/config/configtest"
)

const testDBURL = "postgres://app:s3cr3t-pw@db.internal:5432/routevpn?sslmode=disable"

func baseEnv() map[string]string {
	return map[string]string{"DATABASE_URL": testDBURL}
}

// testSource adds valid identity settings (JWT key, TOTP key, SMTP, link
// base URL) that a test did not set itself, so each test exercises only the
// behaviour it is about.
func testSource(t *testing.T, env map[string]string, files map[string]string) Source {
	t.Helper()
	merged := map[string]string{}
	for k, v := range configtest.APIEnv(t, "") {
		if k != "DATABASE_URL" && !strings.HasPrefix(k, "AUTH_ARGON2") {
			merged[k] = v
		}
	}
	for k, v := range configtest.WorkerEnv(t, "") {
		if k != "DATABASE_URL" {
			merged[k] = v
		}
	}
	for k, v := range env {
		merged[k] = v
	}
	return FromMap(merged, files)
}

func TestLoadDefaultsAPI(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Env != EnvDevelopment {
		t.Errorf("Env = %q, want development", c.Env)
	}
	if c.Log.Level != slog.LevelInfo {
		t.Errorf("Log.Level = %v", c.Log.Level)
	}
	if c.HTTP.Addr != ":8080" || c.Ops.Addr != ":9091" {
		t.Errorf("addrs = %q / %q", c.HTTP.Addr, c.Ops.Addr)
	}
	if c.HTTP.MaxBodyBytes != 1<<20 {
		t.Errorf("MaxBodyBytes = %d", c.HTTP.MaxBodyBytes)
	}
	if got := c.Valkey.Addrs; len(got) != 1 || got[0] != "localhost:6379" {
		t.Errorf("Valkey.Addrs = %v", got)
	}
	if c.Database.URL.Reveal() != testDBURL {
		t.Errorf("Database.URL not loaded")
	}
	if c.Database.MaxConns != 20 || c.Database.StatementTimeout != 30*time.Second {
		t.Errorf("database defaults wrong: %+v", c.Database)
	}
}

func TestLoadDefaultsWorker(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentWorker)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Worker.Concurrency != 8 || c.Worker.ID == "" {
		t.Errorf("worker defaults wrong: %+v", c.Worker)
	}
	if len(c.Worker.Queues) != 2 || c.Worker.Queues[0] != "default" || c.Worker.Queues[1] != "provisioning" {
		t.Errorf("Queues = %v", c.Worker.Queues)
	}
	if c.HTTP.Addr != "" {
		t.Errorf("worker must not load HTTP section")
	}
}

func TestMigrateDoesNotRequireValkey(t *testing.T) {
	env := baseEnv()
	env["APP_ENV"] = "production"
	env["DATABASE_URL"] = "postgres://app:pw@db:5432/routevpn?sslmode=verify-full"
	if _, err := Load(testSource(t, env, nil), ComponentMigrate); err != nil {
		t.Fatalf("migrate config must not require Valkey settings: %v", err)
	}
}

func TestDatabaseURLRequired(t *testing.T) {
	_, err := Load(testSource(t, map[string]string{}, nil), ComponentMigrate)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected DATABASE_URL error, got %v", err)
	}
}

func TestSecretFromFile(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL_FILE":    "/run/secrets/db",
		"VALKEY_PASSWORD_FILE": "/run/secrets/valkey",
	}
	files := map[string]string{
		"/run/secrets/db":     testDBURL + "\n",
		"/run/secrets/valkey": "valkey-pw\n",
	}
	c, err := Load(testSource(t, env, files), ComponentAPI)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Database.URL.Reveal() != testDBURL {
		t.Errorf("trailing newline must be trimmed from secret files")
	}
	if c.Valkey.Password.Reveal() != "valkey-pw" {
		t.Errorf("Valkey password = %q", c.Valkey.Password.Reveal())
	}
}

func TestSecretAndFileBothSetIsError(t *testing.T) {
	env := baseEnv()
	env["DATABASE_URL_FILE"] = "/x"
	_, err := Load(testSource(t, env, map[string]string{"/x": testDBURL}), ComponentMigrate)
	if err == nil || !strings.Contains(err.Error(), "both set") {
		t.Fatalf("expected ambiguity error, got %v", err)
	}
}

func TestMissingSecretFile(t *testing.T) {
	_, err := Load(testSource(t, map[string]string{"DATABASE_URL_FILE": "/missing"}, nil), ComponentMigrate)
	if err == nil || !strings.Contains(err.Error(), "cannot read secret file") {
		t.Fatalf("expected file error, got %v", err)
	}
}

func TestErrorsAreAggregatedAndNeverEchoSecrets(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL":         "mysql://root:topsecret@x/y",
		"APP_ENV":              "prod",
		"HTTP_MAX_BODY_BYTES":  "abc",
		"HTTP_READ_TIMEOUT":    "forever",
		"WORKER_CONCURRENCY":   "0",
		"HTTP_TRUSTED_PROXIES": "10.0.0.0/8,not-an-ip",
	}
	_, err := Load(testSource(t, env, nil), ComponentAPI)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{"APP_ENV", "DATABASE_URL", "HTTP_MAX_BODY_BYTES", "HTTP_READ_TIMEOUT", "HTTP_TRUSTED_PROXIES"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error should mention %s; got:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "topsecret") {
		t.Errorf("error message leaked the database password:\n%s", msg)
	}
}

func TestProductionRules(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "valkey password required",
			env:     map[string]string{"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-full"},
			wantErr: "VALKEY_PASSWORD",
		},
		{
			name:    "sslmode disable rejected",
			env:     map[string]string{"DATABASE_URL": "postgres://a:b@db/x?sslmode=disable", "VALKEY_PASSWORD": "x"},
			wantErr: "sslmode disable does not verify",
		},
		{
			name:    "sslmode require rejected (no server verification)",
			env:     map[string]string{"DATABASE_URL": "postgres://a:b@db/x?sslmode=require", "VALKEY_PASSWORD": "x"},
			wantErr: "sslmode require does not verify",
		},
		{
			name:    "sslmode unset rejected (prefer)",
			env:     map[string]string{"DATABASE_URL": "postgres://a:b@db/x", "VALKEY_PASSWORD": "x"},
			wantErr: "unset (prefer)",
		},
		{
			name: "sslmode verify-ca accepted",
			env:  map[string]string{"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-ca", "VALKEY_PASSWORD": "x"},
		},
		{
			name: "sslmode disable allowed explicitly",
			env: map[string]string{
				"DATABASE_URL": "postgres://a:b@db/x?sslmode=disable", "VALKEY_PASSWORD": "x",
				"DATABASE_ALLOW_INSECURE": "true",
			},
		},
		{
			name: "http cors origin rejected",
			env: map[string]string{
				"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-full", "VALKEY_PASSWORD": "x",
				"HTTP_CORS_ALLOWED_ORIGINS": "http://admin.example.com",
			},
			wantErr: "https",
		},
		{
			name: "broad trusted proxy range rejected",
			env: map[string]string{
				"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-full", "VALKEY_PASSWORD": "x",
				"HTTP_TRUSTED_PROXIES": "172.31.254.0/27,172.16.0.0/12",
			},
			wantErr: "172.16.0.0/12 is too broad for production",
		},
		{
			name: "broad IPv6 trusted proxy range rejected",
			env: map[string]string{
				"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-full", "VALKEY_PASSWORD": "x",
				"HTTP_TRUSTED_PROXIES": "fd00::/8",
			},
			wantErr: "fd00::/8 is too broad for production",
		},
		{
			name: "edge subnet and single addresses accepted",
			env: map[string]string{
				"DATABASE_URL": "postgres://a:b@db/x?sslmode=verify-full", "VALKEY_PASSWORD": "x",
				"HTTP_TRUSTED_PROXIES": "172.31.254.0/27, 10.1.2.3, 192.168.7.0/24, fd12:3456::/64",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env["APP_ENV"] = "production"
			tt.env["WEBAUTHN_RP_ID"] = "app.example.com"
			tt.env["WEBAUTHN_RP_ORIGINS"] = "https://app.example.com"
			_, err := Load(testSource(t, tt.env, nil), ComponentAPI)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestCORSOriginValidation(t *testing.T) {
	for _, origin := range []string{"*", "https://a.example.com/path", "ftp://a.example.com", "a.example.com"} {
		env := baseEnv()
		env["HTTP_CORS_ALLOWED_ORIGINS"] = origin
		if _, err := Load(testSource(t, env, nil), ComponentAPI); err == nil {
			t.Errorf("origin %q should be rejected", origin)
		}
	}
	env := baseEnv()
	env["HTTP_CORS_ALLOWED_ORIGINS"] = "https://admin.example.com, http://localhost:3000"
	c, err := Load(testSource(t, env, nil), ComponentAPI)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.HTTP.CORSAllowedOrigin) != 2 {
		t.Errorf("origins = %v", c.HTTP.CORSAllowedOrigin)
	}
}

func TestTrustedProxiesParsing(t *testing.T) {
	env := baseEnv()
	env["HTTP_TRUSTED_PROXIES"] = "172.16.0.0/12, 10.1.2.3, fd00::/8"
	c, err := Load(testSource(t, env, nil), ComponentAPI)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("10.1.2.3/32"),
		netip.MustParsePrefix("fd00::/8"),
	}
	if fmt.Sprint(c.HTTP.TrustedProxies) != fmt.Sprint(want) {
		t.Errorf("TrustedProxies = %v, want %v", c.HTTP.TrustedProxies, want)
	}
}

func TestCrossFieldValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"min > max conns":          {"DATABASE_MIN_CONNS": "10", "DATABASE_MAX_CONNS": "5"},
		"request >= write timeout": {"HTTP_REQUEST_TIMEOUT": "40s", "HTTP_WRITE_TIMEOUT": "30s"},
		"same listen address":      {"HTTP_ADDR": ":9000", "OPS_ADDR": ":9000"},
		"bad listen address":       {"HTTP_ADDR": "8080"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			env := baseEnv()
			for k, v := range extra {
				env[k] = v
			}
			if _, err := Load(testSource(t, env, nil), ComponentAPI); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestSecretNeverPrints(t *testing.T) {
	s := Secret("hunter2")
	for _, out := range []string{
		s.String(),
		fmt.Sprintf("%v", s),
		//lint:ignore S1025 deliberately exercising the %s verb, which must not reveal the secret
		fmt.Sprintf("%s", s),
		fmt.Sprintf("%#v", s),
		fmt.Sprintf("%+v", struct{ P Secret }{s}),
		s.LogValue().String(),
	} {
		if strings.Contains(out, "hunter2") {
			t.Errorf("secret leaked in %q", out)
		}
	}
	b, err := json.Marshal(struct{ P Secret }{s})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "hunter2") {
		t.Errorf("secret leaked in JSON: %s", b)
	}
	if s.Reveal() != "hunter2" || !s.IsSet() {
		t.Error("Reveal must return the raw value")
	}
	if Secret("").String() != "" {
		t.Error("empty secret should print empty")
	}
}

func TestLoadNodeGateway(t *testing.T) {
	files := map[string]string{
		"/pki/server.crt": "cert", "/pki/server.key": "key", "/pki/root.crt": "root",
		"/pki/issuing.crt": "issuing", "/pki/issuing.key": "issuing-key\n",
	}
	env := map[string]string{
		"DATABASE_URL":                testDBURL,
		"NODEGW_TLS_CERT_FILE":        "/pki/server.crt",
		"NODEGW_TLS_KEY_FILE":         "/pki/server.key",
		"NODEGW_CLIENT_CA_FILE":       "/pki/root.crt",
		"NODEGW_ISSUING_CA_CERT_FILE": "/pki/issuing.crt",
		"NODEGW_ISSUING_CA_KEY_FILE":  "/pki/issuing.key",
	}
	c, err := Load(FromMap(env, files), ComponentNodeGateway)
	if err != nil {
		t.Fatal(err)
	}
	g := c.NodeGateway
	if g.Addr != ":9443" || c.Ops.Addr != ":9091" || g.CertificateTTL != 30*24*time.Hour || g.MinAgentVersion != "0.1.0" ||
		string(g.ClientCA) != "root" || string(g.IssuingCACert) != "issuing" || g.IssuingCAKey.Reveal() != "issuing-key" ||
		len(c.Valkey.Addrs) != 1 || g.SyncEnabled {
		t.Fatalf("defaults: %+v", c)
	}
	if strings.Contains(fmt.Sprintf("%+v", g), "issuing-key") {
		t.Fatal("issuing CA key printed")
	}
	// The revision sync rollout switch (NODE_SYNC_ENABLED): off by default.
	on := map[string]string{"NODE_SYNC_ENABLED": "true"}
	for k, v := range env {
		on[k] = v
	}
	if c, err := Load(FromMap(on, files), ComponentNodeGateway); err != nil || !c.NodeGateway.SyncEnabled {
		t.Fatalf("NODE_SYNC_ENABLED=true: %v", err)
	}

	// Everything missing is reported together.
	_, err = Load(FromMap(map[string]string{"DATABASE_URL": testDBURL}, nil), ComponentNodeGateway)
	for _, want := range []string{"NODEGW_TLS_CERT_FILE", "NODEGW_TLS_KEY_FILE", "NODEGW_CLIENT_CA_FILE", "NODEGW_ISSUING_CA_CERT_FILE", "NODEGW_ISSUING_CA_KEY"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s not reported: %v", want, err)
		}
	}
	bad := map[string]string{}
	for k, v := range env {
		bad[k] = v
	}
	bad["NODEGW_MIN_AGENT_VERSION"] = "v1"
	bad["NODEGW_NODE_CERT_TTL"] = "1h"
	bad["NODEGW_GRPC_ADDR"] = ":9091"
	bad["NODEGW_CLIENT_CA_FILE"] = "/pki/missing.crt"
	bad["NODE_SYNC_ENABLED"] = "maybe"
	_, err = Load(FromMap(bad, files), ComponentNodeGateway)
	for _, want := range []string{"NODEGW_MIN_AGENT_VERSION", "NODEGW_NODE_CERT_TTL", "must differ", "/pki/missing.crt", "NODE_SYNC_ENABLED"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s not reported: %v", want, err)
		}
	}
	// The API does not need the gateway's settings.
	if _, err := Load(testSource(t, baseEnv(), nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
}

func TestVPNClientSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	if c.VPNClient.MTU != 1280 || c.VPNClient.PersistentKeepalive != 25 || len(c.VPNClient.DNS) != 2 ||
		c.VPNClient.DNS[0].String() != "1.1.1.1" || c.VPNClient.DNS[1].String() != "1.0.0.1" {
		t.Fatalf("defaults: %+v", c.VPNClient)
	}
	env := baseEnv()
	env["VPN_CLIENT_MTU"] = "1420"
	env["VPN_CLIENT_KEEPALIVE"] = "0"
	env["VPN_CLIENT_DNS"] = "9.9.9.9, 149.112.112.112"
	if c, err = Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
	if c.VPNClient.MTU != 1420 || c.VPNClient.PersistentKeepalive != 0 || len(c.VPNClient.DNS) != 2 || c.VPNClient.DNS[1].String() != "149.112.112.112" {
		t.Fatalf("custom: %+v", c.VPNClient)
	}
	for name, kv := range map[string][2]string{
		"mtu too small":     {"VPN_CLIENT_MTU", "1279"},
		"mtu too large":     {"VPN_CLIENT_MTU", "1421"},
		"keepalive too big": {"VPN_CLIENT_KEEPALIVE", "121"},
		"dns not an ip":     {"VPN_CLIENT_DNS", "dns.example"},
		"dns ipv6":          {"VPN_CLIENT_DNS", "2606:4700:4700::1111"},
		"dns unspecified":   {"VPN_CLIENT_DNS", "0.0.0.0"},
		"too many dns":      {"VPN_CLIENT_DNS", "1.1.1.1,1.0.0.1,8.8.8.8,8.8.4.4,9.9.9.9"},
	} {
		env := baseEnv()
		env[kv[0]] = kv[1]
		if _, err := Load(testSource(t, env, nil), ComponentAPI); err == nil || !strings.Contains(err.Error(), kv[0]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only the API reads these settings.
	env = baseEnv()
	env["VPN_CLIENT_MTU"] = "1"
	if _, err := Load(testSource(t, env, nil), ComponentWorker); err != nil {
		t.Fatalf("worker: %v", err)
	}
}

func TestApplicationRoleSettings(t *testing.T) {
	load := func(c Component, extra map[string]string, files map[string]string) (Config, error) {
		env := baseEnv()
		for k, v := range extra {
			env[k] = v
		}
		return Load(testSource(t, env, files), c)
	}
	cfg, err := load(ComponentMigrate, map[string]string{"DATABASE_APP_USER": "routevpn_app_user"},
		map[string]string{"/run/secrets/app": "0123456789abcdef0123\n"})
	if err == nil {
		t.Fatal("DATABASE_APP_USER without a password accepted")
	}
	cfg, err = load(ComponentMigrate, map[string]string{"DATABASE_APP_USER": "routevpn_app_user", "DATABASE_APP_PASSWORD_FILE": "/run/secrets/app"},
		map[string]string{"/run/secrets/app": "0123456789abcdef0123\n"})
	if err != nil || cfg.Database.AppUser != "routevpn_app_user" || cfg.Database.AppPassword.Reveal() != "0123456789abcdef0123" {
		t.Fatalf("app role from a secret file: %+v %v", cfg.Database, err)
	}
	for name, extra := range map[string]map[string]string{
		"upper case":          {"DATABASE_APP_USER": "Routevpn", "DATABASE_APP_PASSWORD": "0123456789abcdef0123"},
		"group role":          {"DATABASE_APP_USER": "routevpn_app", "DATABASE_APP_PASSWORD": "0123456789abcdef0123"},
		"leading digit":       {"DATABASE_APP_USER": "1app", "DATABASE_APP_PASSWORD": "0123456789abcdef0123"},
		"short password":      {"DATABASE_APP_USER": "routevpn_app_user", "DATABASE_APP_PASSWORD": "short"},
		"non-ASCII password":  {"DATABASE_APP_USER": "routevpn_app_user", "DATABASE_APP_PASSWORD": "pässwörd-0123456789"},
		"password with space": {"DATABASE_APP_USER": "routevpn_app_user", "DATABASE_APP_PASSWORD": "pass word 0123456789"},
		"password only":       {"DATABASE_APP_PASSWORD": "0123456789abcdef0123"},
	} {
		if _, err := load(ComponentMigrate, extra, nil); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "0123456789abcdef0123") {
			t.Errorf("%s: the error echoes the password: %v", name, err)
		}
	}
	// Services: the privileged-role override, off by default; the app role
	// settings are migrate-only and ignored elsewhere.
	cfg, err = load(ComponentWorker, nil, nil)
	if err != nil || cfg.Database.AllowPrivilegedRole || cfg.Database.AppUser != "" {
		t.Fatalf("worker defaults: %+v %v", cfg.Database, err)
	}
	cfg, err = load(ComponentWorker, map[string]string{"DATABASE_ALLOW_PRIVILEGED_ROLE": "true"}, nil)
	if err != nil || !cfg.Database.AllowPrivilegedRole {
		t.Fatalf("override: %+v %v", cfg.Database, err)
	}
}

func TestRetentionSettings(t *testing.T) {
	load := func(extra map[string]string) (Config, error) {
		env := baseEnv()
		for k, v := range extra {
			env[k] = v
		}
		return Load(testSource(t, env, nil), ComponentWorker)
	}
	cfg, err := load(nil)
	if err != nil || cfg.Retention != (RetentionConfig{UsageLedgerDays: 400, NotificationsDays: 90, PaymentEventsDays: 30,
		VPNSessionsDays: 180, PeerEventsDays: 180, NodeChangesDays: 7, SystemSamplesDays: 30, DeviceConnectionsDays: 180}) {
		t.Fatalf("defaults: %+v %v", cfg.Retention, err)
	}
	if cfg, err := load(map[string]string{"RETENTION_USAGE_LEDGER_DAYS": "0", "RETENTION_NOTIFICATIONS_DAYS": "7"}); err != nil ||
		cfg.Retention.UsageLedgerDays != 0 || cfg.Retention.NotificationsDays != 7 {
		t.Fatalf("keep forever / minimum: %+v %v", cfg.Retention, err)
	}
	// The node change log: 1-3650 days (it is also the active-node
	// window, ADR-0048), never forever.
	for v, want := range map[string]int{"1": 1, "30": 30, "3650": 3650} {
		if cfg, err := load(map[string]string{"RETENTION_NODE_CHANGES_DAYS": v}); err != nil || cfg.Retention.NodeChangesDays != want {
			t.Errorf("RETENTION_NODE_CHANGES_DAYS=%s: %+v %v", v, cfg.Retention, err)
		}
	}
	for _, v := range []string{"0", "-1", "3651"} {
		if _, err := load(map[string]string{"RETENTION_NODE_CHANGES_DAYS": v}); err == nil ||
			!strings.Contains(err.Error(), "RETENTION_NODE_CHANGES_DAYS: "+v+" is out of range [1, 3650]") {
			t.Errorf("RETENTION_NODE_CHANGES_DAYS=%s: %v", v, err)
		}
	}
	// The connect history and the devices' last location (ADR-0049):
	// 7-3650 days, never forever (personal data).
	for v, want := range map[string]int{"7": 7, "30": 30, "3650": 3650} {
		if cfg, err := load(map[string]string{"RETENTION_DEVICE_CONNECTIONS_DAYS": v}); err != nil || cfg.Retention.DeviceConnectionsDays != want {
			t.Errorf("RETENTION_DEVICE_CONNECTIONS_DAYS=%s: %+v %v", v, cfg.Retention, err)
		}
	}
	for _, v := range []string{"0", "6", "-1", "3651", "x"} {
		if _, err := load(map[string]string{"RETENTION_DEVICE_CONNECTIONS_DAYS": v}); err == nil ||
			!strings.Contains(err.Error(), "RETENTION_DEVICE_CONNECTIONS_DAYS") {
			t.Errorf("RETENTION_DEVICE_CONNECTIONS_DAYS=%s: %v", v, err)
		}
	}
	for k, v := range map[string]string{"RETENTION_USAGE_LEDGER_DAYS": "89", "RETENTION_PAYMENT_EVENTS_DAYS": "6",
		"RETENTION_VPN_SESSIONS_DAYS": "3651", "RETENTION_PEER_EVENTS_DAYS": "-1"} {
		if _, err := load(map[string]string{k: v}); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
}

// TestSystemSettings: the System page's sample retention (1-365 days, never
// forever) and where the worker reads the host (ADR-0044).
func TestSystemSettings(t *testing.T) {
	load := func(component Component, extra map[string]string) (Config, error) {
		env := baseEnv()
		for k, v := range extra {
			env[k] = v
		}
		return Load(testSource(t, env, nil), component)
	}
	cfg, err := load(ComponentWorker, nil)
	if err != nil || cfg.Retention.SystemSamplesDays != 30 ||
		cfg.System != (SystemConfig{OSReleasePath: "/host/os-release", DiskPath: "/var/lib/routevpn/disk"}) {
		t.Fatalf("defaults: %+v %+v %v", cfg.Retention, cfg.System, err)
	}
	cfg, err = load(ComponentWorker, map[string]string{"SYSTEM_SAMPLES_DAYS": "365", "SYSTEM_OS_RELEASE_PATH": "/etc/os-release",
		"SYSTEM_DISK_PATH": "/"})
	if err != nil || cfg.Retention.SystemSamplesDays != 365 || cfg.System != (SystemConfig{OSReleasePath: "/etc/os-release", DiskPath: "/"}) {
		t.Fatalf("overrides: %+v %+v %v", cfg.Retention, cfg.System, err)
	}
	if cfg, err := load(ComponentWorker, map[string]string{"SYSTEM_SAMPLES_DAYS": "1"}); err != nil || cfg.Retention.SystemSamplesDays != 1 {
		t.Fatalf("minimum: %+v %v", cfg.Retention, err)
	}
	for _, bad := range []map[string]string{
		{"SYSTEM_SAMPLES_DAYS": "0"}, {"SYSTEM_SAMPLES_DAYS": "366"}, {"SYSTEM_SAMPLES_DAYS": "x"},
		{"SYSTEM_OS_RELEASE_PATH": "etc/os-release"}, {"SYSTEM_DISK_PATH": "./disk"},
	} {
		if _, err := load(ComponentWorker, bad); err == nil {
			t.Errorf("%v accepted", bad)
		} else {
			for k := range bad {
				if !strings.Contains(err.Error(), k) {
					t.Errorf("%v: error does not name %s: %v", bad, k, err)
				}
			}
		}
	}
	// Only the worker samples.
	if cfg, err := load(ComponentAPI, map[string]string{"SYSTEM_SAMPLES_DAYS": "0"}); err != nil || cfg.System != (SystemConfig{}) {
		t.Fatalf("api: %+v %v", cfg.System, err)
	}
}

// TestSessionRetentionCoversIdleTTL: the idle sweep reads handshakes from
// vpn_sessions, so a session retention that is on and shorter than the idle
// TTL is refused.
func TestSessionRetentionCoversIdleTTL(t *testing.T) {
	load := func(extra map[string]string) (Config, error) {
		env := baseEnv()
		for k, v := range extra {
			env[k] = v
		}
		return Load(testSource(t, env, nil), ComponentWorker)
	}
	for name, extra := range map[string]map[string]string{
		"defaults":                  nil,
		"retention off":             {"RETENTION_VPN_SESSIONS_DAYS": "0", "VPN_PEER_IDLE_TTL": "2160h"},
		"equal":                     {"RETENTION_VPN_SESSIONS_DAYS": "30", "VPN_PEER_IDLE_TTL": "720h"},
		"bootstrap TTL, default":    {"VPN_PEER_IDLE_TTL": "720h"},
		"minimum retention, 7 days": {"RETENTION_VPN_SESSIONS_DAYS": "7", "VPN_PEER_IDLE_TTL": "168h"},
	} {
		if _, err := load(extra); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, extra := range map[string]map[string]string{
		"7 days with 720h": {"RETENTION_VPN_SESSIONS_DAYS": "7", "VPN_PEER_IDLE_TTL": "720h"},
		"one hour short":   {"RETENTION_VPN_SESSIONS_DAYS": "30", "VPN_PEER_IDLE_TTL": "721h"},
	} {
		_, err := load(extra)
		if err == nil || !strings.Contains(err.Error(), "RETENTION_VPN_SESSIONS_DAYS") || !strings.Contains(err.Error(), "VPN_PEER_IDLE_TTL") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValkeySentinelSettings(t *testing.T) {
	load := func(extra map[string]string) (Config, error) {
		env := baseEnv()
		for k, v := range extra {
			env[k] = v
		}
		return Load(testSource(t, env, nil), ComponentAPI)
	}
	cfg, err := load(map[string]string{"VALKEY_ADDRS": "sentinel-1:26379,sentinel-2:26379", "VALKEY_SENTINEL_MASTER": "routevpn",
		"VALKEY_SENTINEL_PASSWORD": "sentinel-secret-value"})
	if err != nil || cfg.Valkey.SentinelMaster != "routevpn" || len(cfg.Valkey.Addrs) != 2 || cfg.Valkey.SentinelPassword.Reveal() != "sentinel-secret-value" {
		t.Fatalf("sentinel: %+v %v", cfg.Valkey, err)
	}
	for name, extra := range map[string]map[string]string{
		"bad master name":          {"VALKEY_SENTINEL_MASTER": "a b"},
		"sentinel auth, no master": {"VALKEY_SENTINEL_PASSWORD": "sentinel-secret-value"},
	} {
		if _, err := load(extra); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "sentinel-secret-value") {
			t.Errorf("%s: the error echoes the secret", name)
		}
	}
}

// TestAuditRecordLocation (ADR-0049 §4): off by default for every component
// that writes audit records, the same switch for all of them, and a value
// that is not a boolean is refused.
func TestAuditRecordLocation(t *testing.T) {
	gwFiles := map[string]string{
		"/pki/server.crt": "cert", "/pki/server.key": "key", "/pki/root.crt": "root",
		"/pki/issuing.crt": "issuing", "/pki/issuing.key": "issuing-key",
	}
	gwEnv := map[string]string{
		"NODEGW_TLS_CERT_FILE": "/pki/server.crt", "NODEGW_TLS_KEY_FILE": "/pki/server.key",
		"NODEGW_CLIENT_CA_FILE": "/pki/root.crt", "NODEGW_ISSUING_CA_CERT_FILE": "/pki/issuing.crt",
		"NODEGW_ISSUING_CA_KEY_FILE": "/pki/issuing.key",
	}
	load := func(component Component, value string) (Config, error) {
		env := baseEnv()
		if value != "" {
			env["AUDIT_RECORD_LOCATION"] = value
		}
		if component == ComponentNodeGateway {
			for k, v := range gwEnv {
				env[k] = v
			}
			return Load(FromMap(env, gwFiles), component)
		}
		return Load(testSource(t, env, nil), component)
	}
	for _, component := range []Component{ComponentAPI, ComponentWorker, ComponentNodeGateway, ComponentAdmin} {
		c, err := load(component, "")
		if err != nil {
			t.Fatalf("component %d: %v", component, err)
		}
		if c.Audit.RecordLocation {
			t.Errorf("component %d: AUDIT_RECORD_LOCATION is on by default", component)
		}
		c, err = load(component, "true")
		if err != nil || !c.Audit.RecordLocation {
			t.Errorf("component %d: AUDIT_RECORD_LOCATION=true: %v %v", component, c.Audit.RecordLocation, err)
		}
		c, err = load(component, "false")
		if err != nil || c.Audit.RecordLocation {
			t.Errorf("component %d: AUDIT_RECORD_LOCATION=false: %v %v", component, c.Audit.RecordLocation, err)
		}
		if _, err := load(component, "sometimes"); err == nil || !strings.Contains(err.Error(), "AUDIT_RECORD_LOCATION") {
			t.Errorf("component %d: invalid value not reported: %v", component, err)
		}
	}
	// The migrator writes no audit records and ignores it.
	if _, err := load(ComponentMigrate, "sometimes"); err != nil {
		t.Errorf("migrate: %v", err)
	}
}
