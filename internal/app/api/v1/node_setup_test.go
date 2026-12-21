package v1

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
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
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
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

// testFleetAgentDir is testAgentDir with the AmneziaWG files and VERSION
// (an Agent release that fleet setups can use).
func testFleetAgentDir(t *testing.T, version string) string {
	t.Helper()
	dir := testAgentDir(t)
	for _, f := range awgFiles {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if version != "" {
		if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version+"\n"), 0o600); err != nil {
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
	if v.Node.SetupKind != nil {
		t.Fatalf("setup_kind of a node without one: %v", *v.Node.SetupKind)
	}
	// A fleet node has no pool: ipv4_pool is the IPv4 fleet range, and
	// the node view says its kind.
	fleet := nodes.SetupFleet
	v = s.view(&nodes.SetupResult{Node: &nodes.Node{SetupKind: &fleet}, Token: &nodes.EnrolmentToken{Token: "rvn_enrol_abc", ExpiresAt: time.Now()}})
	if v.IPv4Pool != "10.200.0.0/16" || v.Node.SetupKind == nil || *v.Node.SetupKind != nodes.SetupFleet {
		t.Fatalf("fleet view: %+v", v)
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
	// The AmneziaWG files need the token too.
	for _, name := range awgFiles {
		if rec := get(t, h, "/files/"+name, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("/files/%s without a token: status %d, want 401", name, rec.Code)
		}
	}
	// Only the release's files are served, whatever the token.
	for _, name := range []string{"..%2f..%2fetc%2fpasswd", "VERSION", "routevpn-agent-linux-386", "%2e%2e", "amneziawg-go-linux-386",
		"routevpn-awg.conf", "awg-quick"} {
		if rec := get(t, h, "/files/"+name, "Bearer rvn_enrol_x"); rec.Code != http.StatusNotFound {
			t.Errorf("/files/%s: status %d, want 404", name, rec.Code)
		}
	}
}

// testGatewayCert writes a server certificate for the given DNS names and
// IP addresses, valid from notBefore to notAfter, and returns the file.
func testGatewayCert(t *testing.T, notBefore, notAfter time.Time, names ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "routevpn-nodegw"},
		NotBefore: notBefore, NotAfter: notAfter, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, n := range names {
		if ip, err := netip.ParseAddr(n); err == nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip.AsSlice())
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "server.crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The gateway's certificate must hold the name Agents check it against:
// NODE_SETUP_GATEWAY_SERVER_NAME, or NODE_SETUP_GATEWAY's host.
func TestNodeSetupGatewayCertName(t *testing.T) {
	base, _ := testNodeSetup(t)
	now := time.Now()
	valid := func(names ...string) string {
		return testGatewayCert(t, now.Add(-time.Hour), now.Add(time.Hour), names...)
	}
	gw := valid("nodegw.example.com")
	junk := filepath.Join(t.TempDir(), "junk.crt")
	if err := os.WriteFile(junk, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		addr, serverName, certFile string
		want                       string // "" means ready
	}{
		"no file, no check":       {addr: "vpn.example.com:9443"},
		"address host":            {addr: "nodegw.example.com:9443", certFile: gw},
		"server name":             {addr: "203.0.113.7:9443", serverName: "nodegw.example.com", certFile: gw},
		"IP address":              {addr: "203.0.113.7:9443", certFile: valid("203.0.113.7")},
		"wildcard":                {addr: "nodegw.example.com:9443", certFile: valid("*.example.com")},
		"wrong server name":       {addr: "nodegw.example.com:9443", serverName: "app.example.com", certFile: gw, want: "certificate is for nodegw.example.com, not app.example.com: Agents would refuse it; fix NODE_SETUP_GATEWAY_SERVER_NAME"},
		"wrong address host":      {addr: "vpn.example.com:9443", certFile: gw, want: "certificate is for nodegw.example.com, not vpn.example.com: Agents would refuse it; fix NODE_SETUP_GATEWAY "},
		"several names are shown": {addr: "x.example.net:9443", certFile: valid("a.example.com", "203.0.113.9"), want: "is for a.example.com, 203.0.113.9, not x.example.net"},
		"expired":                 {addr: "nodegw.example.com:9443", certFile: testGatewayCert(t, now.Add(-2*time.Hour), now.Add(-time.Hour), "nodegw.example.com"), want: "certificate expired on"},
		"not yet valid":           {addr: "nodegw.example.com:9443", certFile: testGatewayCert(t, now.Add(time.Hour), now.Add(2*time.Hour), "nodegw.example.com"), want: "is not valid before"},
		"unreadable":              {addr: "nodegw.example.com:9443", certFile: filepath.Join(t.TempDir(), "missing.crt"), want: "cannot read NODE_SETUP_GATEWAY_CERT_FILE"},
		"no certificate":          {addr: "nodegw.example.com:9443", certFile: junk, want: "NODE_SETUP_GATEWAY_CERT_FILE holds no certificate"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := base
			s.GatewayAddr, s.GatewayServerName, s.GatewayCertFile = c.addr, c.serverName, c.certFile
			_, err := s.ready()
			if c.want == "" {
				if err != nil {
					t.Fatalf("ready: %v", err)
				}
				return
			}
			var he *httpx.Error
			if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable || !strings.Contains(he.Message, c.want) {
				t.Fatalf("ready = %v, want 503 with %q", err, c.want)
			}
			if !strings.HasPrefix(he.Message, "node setup is not configured: ") {
				t.Fatalf("message: %q", he.Message)
			}
		})
	}
}

// Problem is nil when the setup is simply off, and says why a configured
// setup cannot work.
func TestNodeSetupProblem(t *testing.T) {
	s, _ := testNodeSetup(t)
	if err := s.Problem(); err != nil {
		t.Fatalf("ready setup: %v", err)
	}
	s.GatewayCertFile = testGatewayCert(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "nodegw.example.com")
	if err := s.Problem(); err == nil || !strings.Contains(err.Error(), "not vpn.example.com") {
		t.Fatalf("wrong name: %v", err)
	}
	s.PublicURL = ""
	if err := s.Problem(); err != nil {
		t.Fatalf("setup off: %v", err)
	}
}
