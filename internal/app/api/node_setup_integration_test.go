package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// nodeSetupEnv configures the one-command setup with a test root CA and
// an Agent release holding the AmneziaWG files (v0.3.1); it returns the
// release directory.
func nodeSetupEnv(t *testing.T) (map[string]string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "setup test root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "root.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range []string{"SHA256SUMS", "install.sh", "routevpn-agent.service", "routevpn-agent-linux-amd64", "routevpn-agent-linux-arm64",
		"amneziawg-go-linux-amd64", "amneziawg-go-linux-arm64", "routevpn-awg@.service", "routevpn-netbase.service", "routevpn-awg-helper.sh",
		"routevpn-awg.tmpfiles.conf"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("v0.3.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"PUBLIC_URL": "https://core.example.com", "NODE_SETUP_GATEWAY": "core.example.com:9443",
		"NODE_SETUP_CA_FILE": ca, "NODE_SETUP_AGENT_DIR": dir}, dir
}

// setupGet is a GET of a node-setup endpoint with the enrolment token
// (plain text answers).
func (s *stack) setupGet(path, token string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/node-setup/"+path, nil)
	req.RemoteAddr = s.ip + ":4321"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// TestNodeSetupFleetHTTP: POST /admin/nodes/setup with kind fleet (ADR-0048
// decision 55). 401 without a token; 403 for a customer, for support, for
// an admin without 2FA and for a role with nodes:enrol but not
// nodes:write; 422 for an unknown kind, max_peers or port 51820 with
// fleet; 201 with node.setup_kind fleet and the fleet range as ipv4_pool,
// no pool; the manifest and the AmneziaWG files with the node's token; 503
// once an AmneziaWG file is missing (setup, setup command, the file), and
// the standard setup is unaffected. A node created without the setup
// shows setup_kind null.
func TestNodeSetupFleetHTTP(t *testing.T) {
	env, release := nodeSetupEnv(t)
	s := newStack(t, env)
	ctx := context.Background()
	boss, bossID := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	noMFAEmail, noMFA, _ := s.signUp("nomfa")
	u, err := users.GetByEmail(ctx, s.pool, noMFAEmail)
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, admin.RoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := admin.Repository{}.CreateRole(ctx, tx, "node-enroller", "Enrols nodes, cannot create them",
			[]authctx.Permission{"nodes:read", "nodes:enrol"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	enroller, _ := s.staffWithMFA("enroller", "node-enroller")

	body := func(name string, extra map[string]any) map[string]any {
		b := map[string]any{"name": name, "country_code": "DE", "city": "Frankfurt", "region_code": "eu",
			"public_host": name + ".example.net", "kind": "fleet"}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	const path = "/api/v1/admin/nodes/setup"
	s.expect(s.do("POST", path, "", body("de-f1", nil)), 401, "unauthenticated")
	s.expect(s.do("POST", path, cust, body("de-f1", nil)), 403, "")
	s.expect(s.do("POST", path, support, body("de-f1", nil)), 403, "forbidden")
	s.expect(s.do("POST", path, noMFA, body("de-f1", nil)), 403, "mfa_enrollment_required")
	s.expect(s.do("POST", path, enroller, body("de-f1", nil)), 403, "forbidden")
	for name, c := range map[string]struct {
		extra map[string]any
		field string
	}{
		"unknown kind": {map[string]any{"kind": "mesh"}, "kind"},
		"kind number":  {map[string]any{"kind": 1}, ""},
		"max_peers":    {map[string]any{"max_peers": 500}, "max_peers"},
		"port 51820":   {map[string]any{"vpn_port": 51820}, "vpn_port"},
	} {
		r := s.do("POST", path, boss, body("de-f1", c.extra))
		s.expect(r, 422, "validation_failed")
		if c.field != "" && !strings.Contains(r.raw, `"field":"`+c.field+`"`) {
			t.Fatalf("%s: %s", name, r.raw)
		}
	}
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_nodes`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("%d nodes after refused setups: %v", count, err)
	}

	r := s.do("POST", path, boss, body("de-f1", map[string]any{"vpn_port": 8443}))
	s.expect(r, 201, "")
	node, _ := r.data()["node"].(map[string]any)
	if node["setup_kind"] != "fleet" || r.data()["ipv4_pool"] != "10.200.0.0/16" || node["max_peers"] != float64(1000) ||
		node["vpn_port"] != float64(8443) || node["auto_enable"] != true || node["fleet_enabled"] != false || node["created_by"] != bossID {
		t.Fatalf("fleet setup: %s", r.raw)
	}
	id, _ := node["id"].(string)
	token, _ := r.data()["token"].(string)
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM ip_pools WHERE node_id = $1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("the fleet node has %d pools: %v", count, err)
	}
	if g := s.do("GET", "/api/v1/admin/nodes/"+id, support, nil); g.code != 200 || g.data()["setup_kind"] != "fleet" {
		t.Fatalf("read back: %s", g.raw)
	}

	// The node's server.
	m := s.setupGet("manifest", token)
	if m.Code != 200 || !strings.Contains(m.Body.String(), "\nKIND=fleet\nVPN_PORT=8443\nFLEET_SUBNET=10.200.0.0/16\n") ||
		strings.Contains(m.Body.String(), "IPV4_POOL") {
		t.Fatalf("manifest %d: %s", m.Code, m.Body)
	}
	if f := s.setupGet("files/amneziawg-go-linux-amd64", token); f.Code != 200 || f.Body.String() != "amneziawg-go-linux-amd64\n" {
		t.Fatalf("AmneziaWG file %d: %s", f.Code, f.Body)
	}
	if f := s.setupGet("files/routevpn-awg@.service", token); f.Code != 200 {
		t.Fatalf("unit file %d: %s", f.Code, f.Body)
	}
	if f := s.setupGet("files/amneziawg-go-linux-amd64", ""); f.Code != 401 {
		t.Fatalf("AmneziaWG file without a token: %d", f.Code)
	}
	if f := s.setupGet("files/amneziawg-go-linux-amd64", "rvn_enrol_"+strings.Repeat("A", 43)); f.Code != 401 {
		t.Fatalf("AmneziaWG file with an unknown token: %d", f.Code)
	}

	// A standard setup next to it.
	r = s.do("POST", path, boss, body("de-s1", map[string]any{"kind": "standard", "max_peers": 500}))
	s.expect(r, 201, "")
	std, _ := r.data()["node"].(map[string]any)
	stdToken, _ := r.data()["token"].(string)
	if std["setup_kind"] != "standard" || r.data()["ipv4_pool"] == "10.200.0.0/16" || std["max_peers"] != float64(500) {
		t.Fatalf("standard setup: %s", r.raw)
	}
	if m := s.setupGet("manifest", stdToken); m.Code != 200 || !strings.Contains(m.Body.String(), "\nKIND=standard\nVPN_PORT=443\nIPV4_POOL=") {
		t.Fatalf("standard manifest %d: %s", m.Code, m.Body)
	}
	// Only a fleet setup installs the AmneziaWG engine: a standard node's
	// token does not get its files.
	if f := s.setupGet("files/amneziawg-go-linux-amd64", stdToken); f.Code != 404 {
		t.Fatalf("AmneziaWG file with a standard token: %d", f.Code)
	}
	if f := s.setupGet("files/install.sh", stdToken); f.Code != 200 {
		t.Fatalf("install.sh with a standard token: %d", f.Code)
	}

	// An AmneziaWG file goes missing: fleet answers 503, standard works.
	if err := os.Remove(filepath.Join(release, "routevpn-awg-helper.sh")); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", path, boss, body("de-f2", nil)), 503, "service_unavailable")
	r = s.do("POST", "/api/v1/admin/nodes/"+id+"/setup-command", boss, nil)
	s.expect(r, 503, "service_unavailable")
	if !strings.Contains(r.raw, "routevpn-awg-helper.sh") || !strings.Contains(r.raw, "v0.3.1") {
		t.Fatalf("503 message: %s", r.raw)
	}
	if m := s.setupGet("manifest", token); m.Code != 503 {
		t.Fatalf("manifest without the file: %d", m.Code)
	}
	if f := s.setupGet("files/routevpn-awg-helper.sh", token); f.Code != 503 {
		t.Fatalf("missing AmneziaWG file: %d %s", f.Code, f.Body)
	}
	if f := s.setupGet("files/routevpn-netbase.service", token); f.Code != 200 {
		t.Fatalf("present AmneziaWG file: %d", f.Code)
	}
	s.expect(s.do("POST", path, boss, body("de-s2", map[string]any{"kind": "standard"})), 201, "")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+std["id"].(string)+"/setup-command", boss, nil), 201, "")

	// Back: a new command for the fleet node; the old token stops.
	if err := os.WriteFile(filepath.Join(release, "routevpn-awg-helper.sh"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+id+"/setup-command", support, nil), 403, "forbidden")
	// While its automatic fleet opt-in is pending, a new command or token
	// also needs nodes:write, as the setup did (T71).
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+id+"/setup-command", enroller, nil), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+id+"/enrolment-token", enroller, nil), 403, "forbidden")
	if m := s.setupGet("manifest", token); m.Code != 200 {
		t.Fatalf("the old token stopped after a forbidden command: %d", m.Code)
	}
	r = s.do("POST", "/api/v1/admin/nodes/"+id+"/setup-command", boss, nil)
	s.expect(r, 201, "")
	if r.data()["ipv4_pool"] != "10.200.0.0/16" || r.data()["token"] == token {
		t.Fatalf("setup command: %s", r.raw)
	}
	if m := s.setupGet("manifest", token); m.Code != 401 {
		t.Fatalf("old token: %d", m.Code)
	}

	// A node created without the setup: setup_kind null, present.
	r = s.do("POST", "/api/v1/admin/nodes", boss, map[string]any{"name": "plain-1", "country_code": "DE", "city": "Berlin",
		"region_code": "eu", "public_host": "plain-1.example.net", "vpn_port": 51820, "max_peers": 100, "bandwidth_mbps": 100})
	s.expect(r, 201, "")
	if v, ok := r.data()["setup_kind"]; !ok || v != nil {
		t.Fatalf("created node: %s", r.raw)
	}
}
