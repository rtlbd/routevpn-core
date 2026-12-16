package config

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// NodeSetupConfig configures the one-command node setup (ADR-0030) in the
// API: the command an administrator pastes on a new server, and what the
// server downloads with it.
type NodeSetupConfig struct {
	// PublicURL is the Core's public base URL (PUBLIC_URL): the setup
	// command downloads its script from it. Empty disables the setup
	// endpoints.
	PublicURL string
	// GatewayAddr is the node gateway's public host:port Agents dial
	// (NODE_SETUP_GATEWAY; default: PUBLIC_URL's host and NODEGW_PORT).
	GatewayAddr string
	// GatewayServerName is the name in the gateway's certificate, when it
	// is not GatewayAddr's host (NODE_SETUP_GATEWAY_SERVER_NAME).
	GatewayServerName string
	// GatewayCertFile is the gateway's server certificate (public; the
	// nodegw_tls_cert secret): the API checks it holds the gateway name
	// (NODE_SETUP_GATEWAY_CERT_FILE; empty: no check).
	GatewayCertFile string
	// CAFile is the RouteVPN root CA certificate (public), which the Agent
	// trusts the gateway with (NODE_SETUP_CA_FILE).
	CAFile string
	// AgentDir holds the files of one Agent release (NODE_SETUP_AGENT_DIR):
	// routevpn-agent-linux-amd64, routevpn-agent-linux-arm64,
	// routevpn-agent.service, install.sh and SHA256SUMS.
	AgentDir string
	// PoolSupernet is where node pools are chosen (NODE_SETUP_POOL_SUPERNET).
	PoolSupernet netip.Prefix
}

// NodeProbeConfig configures the worker's connection probe (ADR-0030).
type NodeProbeConfig struct {
	// URL is fetched through the probe's tunnel (NODE_PROBE_URL; default
	// PUBLIC_URL + "/healthz"). Empty disables the probe.
	URL              string
	HandshakeTimeout time.Duration
	TrafficTimeout   time.Duration
	// Interval is how often the worker looks for nodes to probe.
	Interval time.Duration
	// Every is how often each enabled, healthy node is probed
	// (NODE_PROBE_EVERY); 0 turns the routine probe off.
	Every time.Duration
}

// MinProbeEvery is the shortest NODE_PROBE_EVERY other than 0: every probe
// adds and removes a peer on the node.
const MinProbeEvery = 5 * time.Minute

// publicURL reads PUBLIC_URL: an absolute http(s) base URL without a query
// or fragment, https in production. The trailing slash is dropped.
func publicURL(l *loader, env Environment) string {
	raw := strings.TrimRight(l.str("PUBLIC_URL", ""), "/")
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		l.errorf("PUBLIC_URL: must be an absolute http or https URL without credentials, query or fragment")
		return ""
	}
	if env == EnvProduction && u.Scheme != "https" {
		l.errorf("PUBLIC_URL: must use https in production")
	}
	return raw
}

func loadNodeSetup(l *loader, c *Config) {
	s := NodeSetupConfig{
		PublicURL:         publicURL(l, c.Env),
		GatewayAddr:       l.str("NODE_SETUP_GATEWAY", ""),
		GatewayServerName: l.str("NODE_SETUP_GATEWAY_SERVER_NAME", ""),
		GatewayCertFile:   l.str("NODE_SETUP_GATEWAY_CERT_FILE", ""),
		CAFile:            l.str("NODE_SETUP_CA_FILE", ""),
		AgentDir:          l.str("NODE_SETUP_AGENT_DIR", ""),
	}
	if s.GatewayAddr == "" && s.PublicURL != "" {
		if u, err := url.Parse(s.PublicURL); err == nil {
			s.GatewayAddr = net.JoinHostPort(u.Hostname(), strconv.Itoa(l.intRange("NODEGW_PORT", 9443, 1, 65535)))
		}
	}
	if s.GatewayAddr != "" {
		host, port, err := net.SplitHostPort(s.GatewayAddr)
		if p, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || p < 1 || p > 65535 || !shellSafe(host) {
			l.errorf("NODE_SETUP_GATEWAY: must be host:port")
		}
	}
	if s.GatewayServerName != "" && !shellSafe(s.GatewayServerName) {
		l.errorf("NODE_SETUP_GATEWAY_SERVER_NAME: must be a DNS name")
	}
	s.PoolSupernet = netip.MustParsePrefix("10.64.0.0/10")
	if raw := l.str("NODE_SETUP_POOL_SUPERNET", ""); raw != "" {
		p, err := netip.ParsePrefix(raw)
		// ipam.ValidAutoSupernet repeats the full check at startup (config
		// does not import ipam).
		if err != nil || !p.Addr().Is4() || p != p.Masked() || p.Bits() > 16 {
			l.errorf("NODE_SETUP_POOL_SUPERNET: must be an IPv4 network of /16 or larger, e.g. 10.64.0.0/10")
		} else {
			s.PoolSupernet = p
		}
	}
	c.NodeSetup = s
}

func loadNodeProbe(l *loader, c *Config) {
	p := NodeProbeConfig{
		URL:              l.str("NODE_PROBE_URL", ""),
		HandshakeTimeout: l.duration("NODE_PROBE_HANDSHAKE_TIMEOUT", 30*time.Second, 2*time.Second, 5*time.Minute),
		TrafficTimeout:   l.duration("NODE_PROBE_TRAFFIC_TIMEOUT", 45*time.Second, time.Second, 5*time.Minute),
		Interval:         l.duration("NODE_PROBE_INTERVAL", 15*time.Second, time.Second, time.Hour),
		Every:            l.duration("NODE_PROBE_EVERY", 30*time.Minute, 0, 24*time.Hour),
	}
	if p.Every != 0 && p.Every < MinProbeEvery {
		l.errorf("NODE_PROBE_EVERY: %s is shorter than %s (0 turns the routine probe off)", p.Every, MinProbeEvery)
		p.Every = 30 * time.Minute
	}
	if p.URL == "" {
		if base := publicURL(l, c.Env); base != "" {
			p.URL = base + "/healthz"
		}
	}
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			l.errorf("NODE_PROBE_URL: must be an absolute http or https URL without credentials")
		}
	}
	c.NodeProbe = p
}

// shellSafe reports whether s is a host name or address that can be
// written into the setup script unquoted: letters, digits, dots, hyphens
// and the colons and brackets of an IPv6 address.
func shellSafe(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == ':', r == '[', r == ']':
		default:
			return false
		}
	}
	return true
}
