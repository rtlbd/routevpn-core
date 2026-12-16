package v1

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// One-command node setup (ADR-0030, docs/modules/nodes.md#one-command-setup).
//
// An administrator creates a node with POST /admin/nodes/setup and gets a
// command to paste on the new server:
//
//	curl -fsSL https://core.example.com/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_...
//
// The script (GET /node-setup/script) is the same for every node: it holds
// the Core's addresses and root CA. With the node's enrolment token it
// fetches the node's settings (GET /node-setup/manifest) and the Agent
// release (GET /node-setup/files/{name}), checks the release against its
// SHA256SUMS, and runs the release's install.sh, which installs 3x-ui,
// creates the AmneziaWG inbound with the node's pool, opens the firewall,
// enrols and starts the Agent. The token authorises the downloads until
// the Agent consumes it by enrolling.

// NodeSetup configures the setup endpoints (config.NodeSetupConfig).
type NodeSetup struct {
	PublicURL         string
	GatewayAddr       string
	GatewayServerName string
	// GatewayCertFile is the gateway's own server certificate (public): if
	// set, ready refuses a setup whose gateway name it does not hold, so a
	// wrong NODE_SETUP_GATEWAY(_SERVER_NAME) shows in the panel instead of
	// failing on the new server.
	GatewayCertFile string
	CAFile          string
	AgentDir        string
	PoolSupernet    netip.Prefix
}

// agentFiles are the files of an Agent release the script downloads.
var agentFiles = []string{"SHA256SUMS", "install.sh", "routevpn-agent.service", "routevpn-agent-linux-amd64", "routevpn-agent-linux-arm64"}

// errSetupUnavailable answers when the setup is not configured.
func errSetupUnavailable(why string) *httpx.Error {
	return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "node setup is not configured: "+why)
}

// ready checks the configuration and returns the root CA (PEM).
func (s NodeSetup) ready() ([]byte, error) {
	switch {
	case s.PublicURL == "":
		return nil, errSetupUnavailable("PUBLIC_URL is not set")
	case s.GatewayAddr == "":
		return nil, errSetupUnavailable("NODE_SETUP_GATEWAY is not set")
	case s.CAFile == "":
		return nil, errSetupUnavailable("NODE_SETUP_CA_FILE is not set")
	case s.AgentDir == "":
		return nil, errSetupUnavailable("NODE_SETUP_AGENT_DIR is not set")
	}
	ca, err := readCA(s.CAFile)
	if err != nil {
		return nil, errSetupUnavailable(err.Error())
	}
	if s.GatewayCertFile != "" {
		if err := s.checkGatewayCert(time.Now()); err != nil {
			return nil, errSetupUnavailable(err.Error())
		}
	}
	for _, f := range agentFiles {
		if st, err := os.Stat(filepath.Join(s.AgentDir, f)); err != nil || !st.Mode().IsRegular() {
			return nil, errSetupUnavailable("the Agent release in NODE_SETUP_AGENT_DIR is missing " + f + " (scripts/fetch-agent-release.sh)")
		}
	}
	return ca, nil
}

// Problem says why a configured node setup cannot work (nil when it can,
// or when PUBLIC_URL is not set and the setup is simply off).
func (s NodeSetup) Problem() error {
	if s.PublicURL == "" {
		return nil
	}
	_, err := s.ready()
	return err
}

// gatewayName is the name Agents check the gateway's certificate against:
// NODE_SETUP_GATEWAY_SERVER_NAME, or else NODE_SETUP_GATEWAY's host.
func (s NodeSetup) gatewayName() (name, setting string) {
	if s.GatewayServerName != "" {
		return s.GatewayServerName, "NODE_SETUP_GATEWAY_SERVER_NAME"
	}
	host, _, err := net.SplitHostPort(s.GatewayAddr)
	if err != nil {
		host = s.GatewayAddr
	}
	return host, "NODE_SETUP_GATEWAY"
}

// checkGatewayCert checks that the gateway's certificate (its first
// CERTIFICATE block) holds gatewayName and is valid at now: the checks an
// Agent makes, besides the chain, before it enrols.
func (s NodeSetup) checkGatewayCert(now time.Time) error {
	raw, err := os.ReadFile(s.GatewayCertFile)
	if err != nil {
		return errors.New("cannot read NODE_SETUP_GATEWAY_CERT_FILE")
	}
	var cert *x509.Certificate
	for cert == nil {
		var b *pem.Block
		if b, raw = pem.Decode(raw); b == nil {
			return errors.New("NODE_SETUP_GATEWAY_CERT_FILE holds no certificate")
		}
		if b.Type == "CERTIFICATE" {
			if cert, err = x509.ParseCertificate(b.Bytes); err != nil {
				return errors.New("NODE_SETUP_GATEWAY_CERT_FILE holds an invalid certificate")
			}
		}
	}
	name, setting := s.gatewayName()
	if err := cert.VerifyHostname(name); err != nil {
		held := append([]string{}, cert.DNSNames...)
		for _, ip := range cert.IPAddresses {
			held = append(held, ip.String())
		}
		return fmt.Errorf("the node gateway's certificate is for %s, not %s: Agents would refuse it; fix %s (docs/operations/node-setup.md)",
			strings.Join(held, ", "), name, setting)
	}
	if now.After(cert.NotAfter) {
		return fmt.Errorf("the node gateway's certificate expired on %s: renew it (docs/operations/pki.md)", cert.NotAfter.UTC().Format(time.DateOnly))
	}
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("the node gateway's certificate is not valid before %s: check the server's clock", cert.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
}

// readCA reads PEM certificates and returns them re-encoded (nothing but
// CERTIFICATE blocks can reach the script).
func readCA(path string) ([]byte, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // operator configuration
	if err != nil {
		return nil, errors.New("cannot read NODE_SETUP_CA_FILE")
	}
	var out bytes.Buffer
	for {
		var b *pem.Block
		b, raw = pem.Decode(raw)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(b.Bytes); err != nil {
			return nil, errors.New("NODE_SETUP_CA_FILE holds an invalid certificate")
		}
		_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: b.Bytes})
	}
	if out.Len() == 0 {
		return nil, errors.New("NODE_SETUP_CA_FILE holds no certificate")
	}
	return out.Bytes(), nil
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// command is what the administrator pastes on the server as a user with
// sudo; rootCommand is the same without sudo, for a root shell on a server
// that has no sudo (minimal Debian images).
func (s NodeSetup) command(token string) string {
	return "curl -fsSL " + shellQuote(s.PublicURL+"/api/v1/node-setup/script") + " | sudo sh -s -- " + token
}

func (s NodeSetup) rootCommand(token string) string {
	return "curl -fsSL " + shellQuote(s.PublicURL+"/api/v1/node-setup/script") + " | sh -s -- " + token
}

func (s NodeSetup) view(res *nodes.SetupResult) nodeSetupView {
	return nodeSetupView{Node: newNodeView(res.Node), IPv4Pool: res.Pool.Prefix.String(), Token: res.Token.Token,
		ExpiresAt: res.Token.ExpiresAt, Command: s.command(res.Token.Token), RootCommand: s.rootCommand(res.Token.Token)}
}

type nodeSetupView struct {
	Node        nodeView  `json:"node"`
	IPv4Pool    string    `json:"ipv4_pool"`
	Token       string    `json:"token"`
	ExpiresAt   time.Time `json:"expires_at"`
	Command     string    `json:"command"`
	RootCommand string    `json:"root_command"`
}

type nodeSetupRequest struct {
	nodeRequest
	AutoEnable *bool `json:"auto_enable"`
}

func (h *handlers) adminSetupNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req nodeSetupRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := req.check(); err != nil {
		return err
	}
	if _, err := h.NodeSetup.ready(); err != nil {
		return err
	}
	auto := req.AutoEnable == nil || *req.AutoEnable
	res, err := h.Nodes.Setup(r.Context(), p, req.fields(), nodes.SetupOptions{Supernet: h.NodeSetup.PoolSupernet, AutoEnable: auto})
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/nodes/"+res.Node.ID.String())
	// The token is in this response only (Cache-Control: no-store), as for
	// POST .../enrolment-token; the endpoint is not idempotent for that
	// reason.
	return writeData(w, r, http.StatusCreated, h.NodeSetup.view(res))
}

func (h *handlers) adminNodeSetupCommand(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	if _, err := h.NodeSetup.ready(); err != nil {
		return err
	}
	res, err := h.Nodes.SetupToken(r.Context(), p, id)
	if errors.Is(err, ipam.ErrNoPool) {
		return conflict("the node's default engine has no IPv4 pool: set one with PUT .../engines/default/ip-pools/ipv4 first")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, h.NodeSetup.view(res))
}

func (h *handlers) adminProbeNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	n, err := h.Nodes.RequestProbe(r.Context(), p, id)
	if errors.Is(err, nodes.ErrNotEnrolled) {
		return conflict("the node must complete enrolment before it can be probed")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, newNodeView(n))
}

// --- endpoints for the server being set up -------------------------------------

// setupToken returns the bearer token of a setup request.
func setupToken(r *http.Request) (string, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		return "", httpx.NewError(http.StatusUnauthorized, httpx.CodeUnauthenticated, "missing setup token")
	}
	return strings.TrimSpace(tok), nil
}

func (h *handlers) setupTarget(r *http.Request) (*nodes.InstallTarget, error) {
	tok, err := setupToken(r)
	if err != nil {
		return nil, err
	}
	t, err := h.Nodes.InstallTarget(r.Context(), tok)
	switch {
	case errors.Is(err, nodes.ErrInvalidSetupToken):
		return nil, httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidToken,
			"the setup token is unknown, used or expired: create a new setup command in the Core")
	case errors.Is(err, ipam.ErrNoPool):
		return nil, conflict("the node has no IPv4 pool")
	}
	return t, err
}

func writeText(w http.ResponseWriter, contentType string, body []byte) error {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(body)
	return err
}

// nodeSetupScript serves the setup script. It holds nothing secret: the
// Core's public addresses and its (public) root CA.
func (h *handlers) nodeSetupScript(w http.ResponseWriter, _ *http.Request) error {
	ca, err := h.NodeSetup.ready()
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := setupScript.Execute(&b, map[string]string{
		"Core": shellQuote(h.NodeSetup.PublicURL), "Gateway": shellQuote(h.NodeSetup.GatewayAddr),
		"ServerName": shellQuote(h.NodeSetup.GatewayServerName), "CA": strings.TrimSpace(string(ca)),
		"HTTPS": strconv.FormatBool(strings.HasPrefix(h.NodeSetup.PublicURL, "https://")),
	}); err != nil {
		return err
	}
	return writeText(w, "text/x-shellscript; charset=utf-8", b.Bytes())
}

// nodeSetupManifest serves the node's settings as KEY=VALUE lines, which
// the script reads without evaluating them.
func (h *handlers) nodeSetupManifest(w http.ResponseWriter, r *http.Request) error {
	if _, err := h.NodeSetup.ready(); err != nil {
		return err
	}
	t, err := h.setupTarget(r)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("NODE_ID=%s\nVPN_PORT=%d\nIPV4_POOL=%s\nEXPIRES_AT=%s\n", t.NodeID, t.VPNPort, t.IPv4Pool,
		t.ExpiresAt.UTC().Format(time.RFC3339))
	return writeText(w, "text/plain; charset=utf-8", []byte(body))
}

// nodeSetupFile serves one file of the configured Agent release.
func (h *handlers) nodeSetupFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := h.NodeSetup.ready(); err != nil {
		return err
	}
	name := chiURLParam(r, "name")
	if !slices.Contains(agentFiles, name) {
		return httpx.ErrNotFound()
	}
	if _, err := h.setupTarget(r); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(h.NodeSetup.AgentDir, name)) //nolint:gosec // name is one of agentFiles
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	// A binary over a slow link can outlast the server's write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeContent(w, r, name, st.ModTime(), f)
	return nil
}

// setupScript is the script the setup command runs as root on the new
// server. Its inputs are quoted by nodeSetupScript; the manifest's values
// are checked before use.
var setupScript = template.Must(template.New("setup").Parse(`#!/bin/sh
# RouteVPN node setup, served by the RouteVPN Core (ADR-0030).
#
#   curl -fsSL {{.Core}}/api/v1/node-setup/script | sudo sh -s -- rvn_enrol_...
#
# With the node's one-time setup token (from the Core's admin panel) it:
#   1. downloads the node's settings and the RouteVPN Agent release from the
#      Core, and checks the release against its SHA256SUMS;
#   2. runs the release's install.sh, which installs 3x-ui (a pinned,
#      checksummed release), creates the AmneziaWG inbound with the node's
#      port and subnet, opens the port in the host firewall, enrols the
#      node and starts the Agent.
# The Core then tests a real VPN connection through the node and enables it.
set -eu

CORE={{.Core}}
GATEWAY={{.Gateway}}
SERVER_NAME={{.ServerName}}
HTTPS={{.HTTPS}}

say() { printf '==> %s\n' "$*"; }
die() { printf 'routevpn-setup: %s\n' "$*" >&2; exit 1; }

# Everything runs in main, which "sh" reads whole before running it: a
# download cut short runs nothing, and a command reading standard input
# cannot swallow the rest of the script.
main() {
token=${1:-}
case "$token" in
  rvn_enrol_*) ;;
  *) die "usage (as root): curl -fsSL $CORE/api/v1/node-setup/script | sh -s -- SETUP_TOKEN" ;;
esac
case "$token" in *[!A-Za-z0-9_-]*) die "the setup token is malformed: copy the command again" ;; esac

[ "$(id -u)" -eq 0 ] || die "run as root: ... | sh -s -- TOKEN in a root shell, or ... | sudo sh -s -- TOKEN"
[ "$(uname -s)" = Linux ] || die "the node must run Linux"
command -v systemctl >/dev/null 2>&1 || die "systemd is required"
for c in curl sha256sum awk sed; do
  command -v "$c" >/dev/null 2>&1 || die "$c is required"
done
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) die "unsupported CPU $(uname -m) (amd64 and arm64 are)" ;;
esac

umask 077
work=$(mktemp -d /tmp/routevpn-setup.XXXXXX)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT TERM
mkdir "$work/release"
# The token goes to curl in a header file, never on its command line.
printf 'Authorization: Bearer %s\n' "$token" > "$work/auth"
printf '%s\n' "$token" > "$work/token"

fetch() { # path output
  if [ "$HTTPS" = true ]; then
    curl -fsS --proto '=https' --tlsv1.2 --retry 3 --retry-delay 2 -H @"$work/auth" -o "$2" "$CORE/api/v1/node-setup/$1"
  else
    curl -fsS --retry 3 --retry-delay 2 -H @"$work/auth" -o "$2" "$CORE/api/v1/node-setup/$1"
  fi
}

say "Fetching this node's settings from $CORE"
fetch manifest "$work/manifest" || die "the Core refused the setup token (used or expired?): create a new setup command in the admin panel"
setting() { sed -n "s/^$1=//p" "$work/manifest" | head -n 1; }
port=$(setting VPN_PORT)
pool=$(setting IPV4_POOL)
case "$port" in ''|*[!0-9]*) die "the Core sent an invalid VPN port" ;; esac
case "$pool" in ''|*[!0-9./]*) die "the Core sent an invalid address pool" ;; esac
say "VPN port $port/udp, tunnel subnet $pool"

say "Downloading the RouteVPN Agent ($arch)"
for f in SHA256SUMS install.sh routevpn-agent.service "routevpn-agent-linux-$arch"; do
  fetch "files/$f" "$work/release/$f" || die "could not download $f"
done
# install.sh checks the binary and the unit; this checks install.sh itself.
want=$(awk '$2 == "install.sh" && $1 ~ /^[0-9a-f]+$/ { n++; h = $1 } END { if (n == 1) print h }' "$work/release/SHA256SUMS")
got=$(sha256sum "$work/release/install.sh" | awk '{ print $1 }')
if [ -z "$want" ] || [ "$got" != "$want" ]; then die "install.sh does not match SHA256SUMS"; fi

cat > "$work/core-ca.pem" <<'ROUTEVPN_CA'
{{.CA}}
ROUTEVPN_CA

say "Installing 3x-ui and the RouteVPN Agent"
set -- --core "$GATEWAY" --ca-file "$work/core-ca.pem" --token-file "$work/token" \
  --install-xui --secure-panel --inbound "$port:$pool" --open-firewall
if [ -n "$SERVER_NAME" ]; then set -- "$@" --server-name "$SERVER_NAME"; fi
sh "$work/release/install.sh" "$@"

say "Done. The Core now tests a real VPN connection through this node and enables it when the test passes."
say "If the test fails, the admin panel shows why (most often: UDP port $port is closed in a cloud firewall)."
}

main "$@" </dev/null
`))
