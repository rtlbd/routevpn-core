package v1

import (
	"bytes"
	"cmp"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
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
//
// A fleet setup (kind fleet, ADR-0048 decision 55) runs install.sh
// --engine awg instead: the Agent with one AmneziaWG engine rvawg0 on the
// IPv4 fleet range and no 3x-ui, on Debian 13 only. It needs the release's
// AmneziaWG files (awgFiles, Agent v0.3.1 or later).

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

// awgFiles are the AmneziaWG files of an Agent release that a fleet setup
// downloads as well (install.sh --engine awg checks them against SHA256SUMS
// and the engine against the sha256 it pins).
var awgFiles = []string{"amneziawg-go-linux-amd64", "amneziawg-go-linux-arm64", "routevpn-awg@.service", "routevpn-netbase.service",
	"routevpn-awg-helper.sh", "routevpn-awg.tmpfiles.conf"}

// minFleetAgent is the oldest Agent release a fleet setup accepts: v0.3.0's
// engine unit cannot bind UDP ports below 1024 (the default port 443);
// v0.3.1 gives it CAP_NET_BIND_SERVICE.
var minFleetAgent = [3]int{0, 3, 1}

// releaseVersionPattern is VERSION as scripts/agent-release-from-image.sh
// and scripts/fetch-agent-release.sh write it: the release's tag.
var releaseVersionPattern = regexp.MustCompile(`^v?([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})([-+][0-9A-Za-z.+-]*)?$`)

// parseReleaseVersion parses a VERSION file's content (vX.Y.Z with an
// optional pre-release or build suffix, which is ignored).
func parseReleaseVersion(raw string) ([3]int, bool) {
	m := releaseVersionPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

// regularFile reports whether path is a regular file.
func regularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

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
		if !regularFile(filepath.Join(s.AgentDir, f)) {
			return nil, errSetupUnavailable("the Agent release in NODE_SETUP_AGENT_DIR is missing " + f + " (scripts/fetch-agent-release.sh)")
		}
	}
	return ca, nil
}

// errFleetUnavailable answers a fleet setup the Agent release cannot serve.
func errFleetUnavailable(why string) *httpx.Error {
	return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeServiceUnavailable,
		"fleet node setup is not available: "+why+"; fleet setups need Agent v0.3.1 or later in NODE_SETUP_AGENT_DIR (make agent-release)")
}

// fleetReady is ready for a fleet setup: the Agent release must also hold
// every AmneziaWG file and, if it says its version (VERSION), be v0.3.1 or
// later. A VERSION that is not a release tag is not checked.
func (s NodeSetup) fleetReady() ([]byte, error) {
	ca, err := s.ready()
	if err != nil {
		return nil, err
	}
	for _, f := range awgFiles {
		if !regularFile(filepath.Join(s.AgentDir, f)) {
			return nil, errFleetUnavailable("the Agent release has no " + f)
		}
	}
	// A release without VERSION (copied by hand) is not checked.
	if raw, err := os.ReadFile(filepath.Join(s.AgentDir, "VERSION")); err == nil {
		if v, ok := parseReleaseVersion(string(raw)); ok && compareVersion(v, minFleetAgent) < 0 {
			return nil, errFleetUnavailable(fmt.Sprintf("the Agent release is v%d.%d.%d", v[0], v[1], v[2]))
		}
	}
	return ca, nil
}

// compareVersion compares two release versions like cmp.Compare.
func compareVersion(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			return cmp.Compare(a[i], b[i])
		}
	}
	return 0
}

// readyFor is ready, or fleetReady for a fleet setup.
func (s NodeSetup) readyFor(kind nodes.SetupKind) ([]byte, error) {
	if kind == nodes.SetupFleet {
		return s.fleetReady()
	}
	return s.ready()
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

// FleetProblem says why fleet setups cannot work while standard ones can
// (nil when they can, or when Problem is not nil).
func (s NodeSetup) FleetProblem() error {
	if s.Problem() != nil || s.PublicURL == "" {
		return nil
	}
	_, err := s.fleetReady()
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

// view is the setup answer; ipv4_pool is the subnet the server's engine
// gets (the IPv4 fleet range for a fleet node, which has no pool).
func (s NodeSetup) view(res *nodes.SetupResult) nodeSetupView {
	return nodeSetupView{Node: newNodeView(res.Node), IPv4Pool: res.Subnet().String(), Token: res.Token.Token,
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
	AutoEnable *bool   `json:"auto_enable"`
	Kind       *string `json:"kind"`
}

// kind is the request's setup kind (standard when absent), or a 422.
func (q nodeSetupRequest) kind() (nodes.SetupKind, error) {
	if q.Kind == nil {
		return nodes.SetupStandard, nil
	}
	k := nodes.SetupKind(*q.Kind)
	if !nodes.ValidSetupKind(k) {
		return "", httpx.ErrValidation(httpx.FieldError{Field: "kind", Reason: "must be standard or fleet"})
	}
	return k, nil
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
	kind, err := req.kind()
	if err != nil {
		return err
	}
	if _, err := h.NodeSetup.readyFor(kind); err != nil {
		return err
	}
	auto := req.AutoEnable == nil || *req.AutoEnable
	res, err := h.Nodes.Setup(r.Context(), p, req.fields(),
		nodes.SetupOptions{Kind: kind, Supernet: h.NodeSetup.PoolSupernet, AutoEnable: auto})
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
	// A fleet node's command also needs the AmneziaWG files; checked before
	// the earlier token is revoked.
	res, err := h.Nodes.SetupToken(r.Context(), p, id, func(kind nodes.SetupKind) error {
		_, err := h.NodeSetup.readyFor(kind)
		return err
	})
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
	if _, err := h.NodeSetup.readyFor(t.Kind); err != nil {
		return err
	}
	return writeText(w, "text/plain; charset=utf-8", []byte(manifest(t)))
}

// manifest is a node's settings for the script: NODE_ID, KIND, VPN_PORT,
// then IPV4_POOL (standard) or FLEET_SUBNET (fleet), and EXPIRES_AT.
func manifest(t *nodes.InstallTarget) string {
	subnet := "IPV4_POOL"
	if t.Kind == nodes.SetupFleet {
		subnet = "FLEET_SUBNET"
	}
	return fmt.Sprintf("NODE_ID=%s\nKIND=%s\nVPN_PORT=%d\n%s=%s\nEXPIRES_AT=%s\n", t.NodeID, t.Kind, t.VPNPort, subnet, t.Subnet,
		t.ExpiresAt.UTC().Format(time.RFC3339))
}

// nodeSetupFile serves one file of the configured Agent release.
func (h *handlers) nodeSetupFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := h.NodeSetup.ready(); err != nil {
		return err
	}
	name := chiURLParam(r, "name")
	awg := slices.Contains(awgFiles, name)
	if !awg && !slices.Contains(agentFiles, name) {
		return httpx.ErrNotFound()
	}
	t, err := h.setupTarget(r)
	if err != nil {
		return err
	}
	if awg && t.Kind != nodes.SetupFleet {
		// Only a fleet setup installs the AmneziaWG engine.
		return httpx.ErrNotFound()
	}
	f, err := os.Open(filepath.Join(h.NodeSetup.AgentDir, name)) //nolint:gosec // name is one of agentFiles or awgFiles
	if awg && errors.Is(err, fs.ErrNotExist) {
		return errFleetUnavailable("the Agent release has no " + name)
	}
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
#
# A fleet node (Debian 13 only) gets no 3x-ui: install.sh --engine awg
# installs the Agent with one AmneziaWG engine, rvawg0, on the node's UDP
# port and the fleet subnet 10.200.0.0/16 (the release's pinned
# amneziawg-go). nftables, iproute2 and kmod are installed with apt-get if
# nft, ip or modprobe is missing. The host firewall is not changed. After a
# passing test the Core also adds the node to the fleet.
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
kind=$(setting KIND)
case "$kind" in
  ''|standard) kind=standard ;;
  fleet) ;;
  *) die "the Core asked for a kind of setup this script does not know: create a new setup command" ;;
esac
port=$(setting VPN_PORT)
case "$port" in ''|*[!0-9]*) die "the Core sent an invalid VPN port" ;; esac
if [ "$kind" = standard ]; then
  pool=$(setting IPV4_POOL)
  case "$pool" in ''|*[!0-9./]*) die "the Core sent an invalid address pool" ;; esac
  say "VPN port $port/udp, tunnel subnet $pool"
  files=''
else
  subnet=$(setting FLEET_SUBNET)
  [ "$subnet" = 10.200.0.0/16 ] || die "the Core sent an invalid fleet subnet (a fleet node uses 10.200.0.0/16)"
  [ "$port" != 51820 ] || die "UDP port 51820 is reserved on a fleet node (WireGuard and 3x-ui use it): create the node with another port"
  os_id=$(sed -n 's/^ID=//p' /etc/os-release 2>/dev/null | tr -d '"')
  os_ver=$(sed -n 's/^VERSION_ID=//p' /etc/os-release 2>/dev/null | tr -d '"')
  [ "$os_id $os_ver" = "debian 13" ] || die "a fleet node needs Debian 13 (this is ${os_id:-unknown} ${os_ver:-}): nothing was changed"
  missing=''
  for c in nft ip modprobe; do
    command -v "$c" >/dev/null 2>&1 || missing="$missing $c"
  done
  if [ -n "$missing" ]; then
    say "Installing nftables, iproute2 and kmod with apt-get (missing:$missing)"
    DEBIAN_FRONTEND=noninteractive apt-get -q update || die "apt-get update failed: install nftables, iproute2 and kmod, then run the command again"
    DEBIAN_FRONTEND=noninteractive apt-get -q install -y --no-install-recommends nftables iproute2 kmod ||
      die "apt-get could not install nftables, iproute2 and kmod: install them, then run the command again"
    for c in nft ip modprobe; do
      command -v "$c" >/dev/null 2>&1 || die "$c is still missing after apt-get: install nftables, iproute2 and kmod, then run the command again"
    done
  fi
  say "Fleet node: AmneziaWG engine rvawg0 on VPN port $port/udp, fleet subnet $subnet"
  files="amneziawg-go-linux-$arch routevpn-awg@.service routevpn-netbase.service routevpn-awg-helper.sh routevpn-awg.tmpfiles.conf"
fi

say "Downloading the RouteVPN Agent ($arch)"
# shellcheck disable=SC2086 # $files is a list of file names
for f in SHA256SUMS install.sh routevpn-agent.service "routevpn-agent-linux-$arch" $files; do
  fetch "files/$f" "$work/release/$f" || die "could not download $f"
done
# install.sh checks the binary and the unit; this checks install.sh itself.
want=$(awk '$2 == "install.sh" && $1 ~ /^[0-9a-f]+$/ { n++; h = $1 } END { if (n == 1) print h }' "$work/release/SHA256SUMS")
got=$(sha256sum "$work/release/install.sh" | awk '{ print $1 }')
if [ -z "$want" ] || [ "$got" != "$want" ]; then die "install.sh does not match SHA256SUMS"; fi

cat > "$work/core-ca.pem" <<'ROUTEVPN_CA'
{{.CA}}
ROUTEVPN_CA

if [ "$kind" = standard ]; then
  say "Installing 3x-ui and the RouteVPN Agent"
  set -- --core "$GATEWAY" --ca-file "$work/core-ca.pem" --token-file "$work/token" \
    --install-xui --secure-panel --inbound "$port:$pool" --open-firewall
else
  # install.sh checks the AmneziaWG files against SHA256SUMS and the engine
  # against the sha256 it pins; it never changes another firewall.
  say "Installing the RouteVPN Agent and its AmneziaWG engine"
  set -- --engine awg --core "$GATEWAY" --ca-file "$work/core-ca.pem" --token-file "$work/token" \
    --awg "rvawg0:$port:$subnet"
fi
if [ -n "$SERVER_NAME" ]; then set -- "$@" --server-name "$SERVER_NAME"; fi
sh "$work/release/install.sh" "$@"

if [ "$kind" = standard ]; then
  say "Done. The Core now tests a real VPN connection through this node and enables it when the test passes."
else
  say "Done. The Core now tests a real VPN connection through this node; when the test passes it enables the node and adds it to the fleet (if the setup asked for automatic enabling)."
fi
say "If the test fails, the admin panel shows why (most often: UDP port $port is closed in a cloud firewall)."
}

main "$@" </dev/null
`))
