package v1

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

// testCA writes a self-signed CA certificate, followed by its private key,
// and returns the file and the certificate's PEM.
func testCA(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "RouteVPN test root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "root.crt")
	// A private key in the bundle must never reach the script.
	data := cert + string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}))
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, cert
}

func testAgentDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range agentFiles {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func testNodeSetup(t *testing.T) (NodeSetup, string) {
	t.Helper()
	ca, cert := testCA(t)
	return NodeSetup{
		PublicURL:   "https://vpn.example.com",
		GatewayAddr: "vpn.example.com:9443",
		CAFile:      ca,
		AgentDir:    testAgentDir(t),
	}, cert
}

func setupRouter(s NodeSetup) http.Handler {
	h := &handlers{Deps{Log: logger.Discard(), NodeSetup: s}}
	r := chi.NewRouter()
	r.Get("/script", h.wrap(h.nodeSetupScript))
	r.Get("/manifest", h.wrap(h.nodeSetupManifest))
	r.Get("/files/{name}", h.wrap(h.nodeSetupFile))
	return r
}

func get(t *testing.T, h http.Handler, path, auth string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestNodeSetupReady(t *testing.T) {
	ok, _ := testNodeSetup(t)
	if _, err := ok.ready(); err != nil {
		t.Fatalf("ready: %v", err)
	}
	missing := func(f func(*NodeSetup)) NodeSetup { s := ok; f(&s); return s }
	noBinary := testAgentDir(t)
	if err := os.Remove(filepath.Join(noBinary, "routevpn-agent-linux-arm64")); err != nil {
		t.Fatal(err)
	}
	notCA := filepath.Join(t.TempDir(), "x.pem")
	if err := os.WriteFile(notCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		s    NodeSetup
		want string
	}{
		"no public URL": {missing(func(s *NodeSetup) { s.PublicURL = "" }), "PUBLIC_URL"},
		"no gateway":    {missing(func(s *NodeSetup) { s.GatewayAddr = "" }), "NODE_SETUP_GATEWAY"},
		"no CA":         {missing(func(s *NodeSetup) { s.CAFile = "" }), "NODE_SETUP_CA_FILE"},
		"bad CA":        {missing(func(s *NodeSetup) { s.CAFile = notCA }), "no certificate"},
		"no agent dir":  {missing(func(s *NodeSetup) { s.AgentDir = "" }), "NODE_SETUP_AGENT_DIR"},
		"no binary":     {missing(func(s *NodeSetup) { s.AgentDir = noBinary }), "routevpn-agent-linux-arm64"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.s.ready()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("ready = %v, want an error naming %q", err, c.want)
			}
			rec := get(t, setupRouter(c.s), "/script", "")
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("script: status %d, want 503", rec.Code)
			}
		})
	}
}

func TestNodeSetupScript(t *testing.T) {
	s, cert := testNodeSetup(t)
	s.GatewayServerName = "gw.example.com"
	rec := get(t, setupRouter(s), "/script", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	script := rec.Body.String()
	for _, want := range []string{
		"#!/bin/sh\n",
		"CORE='https://vpn.example.com'\n",
		"GATEWAY='vpn.example.com:9443'\n",
		"SERVER_NAME='gw.example.com'\n",
		"HTTPS=true\n",
		strings.TrimSpace(cert),
		"\nmain \"$@\" </dev/null\n",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if strings.Contains(script, "PRIVATE KEY") {
		t.Fatal("the script holds a private key")
	}
	path := filepath.Join(t.TempDir(), "setup.sh")
	if err := os.WriteFile(path, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v\n%s", err, out)
	}
	if _, err := exec.LookPath("shellcheck"); err == nil {
		if out, err := exec.Command("shellcheck", "-s", "sh", path).CombinedOutput(); err != nil {
			t.Fatalf("shellcheck: %v\n%s", err, out)
		}
	}
	// A token that is not one stops the script before it does anything.
	out, err := exec.Command("sh", path, "rvn_enrol_x;reboot").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "malformed") {
		t.Fatalf("a malformed token: err %v, output %s", err, out)
	}
}

func TestNodeSetupScriptQuoting(t *testing.T) {
	s, _ := testNodeSetup(t)
	s.PublicURL = "http://core'$(id)"
	rec := get(t, setupRouter(s), "/script", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `CORE='http://core'\''$(id)'`+"\n") ||
		!strings.Contains(rec.Body.String(), "HTTPS=false\n") {
		t.Fatalf("the Core URL is not quoted:\n%s", rec.Body)
	}
	if got, want := s.command("rvn_enrol_abc"), `curl -fsSL 'http://core'\''$(id)/api/v1/node-setup/script' | sudo sh -s -- rvn_enrol_abc`; got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if got, want := s.rootCommand("rvn_enrol_abc"), `curl -fsSL 'http://core'\''$(id)/api/v1/node-setup/script' | sh -s -- rvn_enrol_abc`; got != want {
		t.Fatalf("root command = %q, want %q", got, want)
	}
}

// The setup response carries the command twice: with sudo, and for a root
// shell on a server without sudo.
func TestNodeSetupViewHasBothCommands(t *testing.T) {
	s, _ := testNodeSetup(t)
	v := s.view(&nodes.SetupResult{Node: &nodes.Node{}, Pool: &ipam.Pool{Prefix: netip.MustParsePrefix("10.64.0.0/16")},
		Token: &nodes.EnrolmentToken{Token: "rvn_enrol_abc", ExpiresAt: time.Now()}})
	if !strings.HasSuffix(v.Command, " | sudo sh -s -- rvn_enrol_abc") || !strings.HasSuffix(v.RootCommand, " | sh -s -- rvn_enrol_abc") ||
		strings.Contains(v.RootCommand, "sudo") || v.IPv4Pool != "10.64.0.0/16" || v.Token != "rvn_enrol_abc" {
		t.Fatalf("view: %+v", v)
	}
}

func TestNodeSetupNeedsToken(t *testing.T) {
	s, _ := testNodeSetup(t)
	h := setupRouter(s)
	for _, path := range []string{"/manifest", "/files/install.sh"} {
		for _, auth := range []string{"", "Basic abc", "Bearer "} {
			if rec := get(t, h, path, auth); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s with %q: status %d, want 401", path, auth, rec.Code)
			}
		}
	}
	// Only the release's files are served, whatever the token.
	for _, name := range []string{"..%2f..%2fetc%2fpasswd", "VERSION", "routevpn-agent-linux-386", "%2e%2e"} {
		if rec := get(t, h, "/files/"+name, "Bearer rvn_enrol_x"); rec.Code != http.StatusNotFound {
			t.Errorf("/files/%s: status %d, want 404", name, rec.Code)
		}
	}
}
