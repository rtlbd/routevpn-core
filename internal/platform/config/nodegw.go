package config

import (
	"net/netip"
	"regexp"
	"time"
)

// NodeGatewayConfig configures the node gateway (cmd/nodegw): the gRPC
// endpoint RouteVPN Agents dial, its TLS material and the issuing CA.
type NodeGatewayConfig struct {
	// Addr is the gRPC listen address (TLS 1.3, mutual TLS for nodes).
	Addr string
	// TLSCertFile and TLSKeyFile hold the gateway's server certificate
	// chain and key (PEM). They are re-read when the files change, so the
	// certificate can be rotated without a restart.
	TLSCertFile string
	TLSKeyFile  string
	// ClientCA is the PEM trust bundle (the RouteVPN root CA) that node
	// client certificates must chain to.
	ClientCA []byte
	// IssuingCACert is the issuing CA certificate (PEM, then any further
	// intermediates, never the root); IssuingCAKey its PKCS#8 key.
	IssuingCACert []byte
	IssuingCAKey  Secret
	// CertificateTTL is the lifetime of issued node certificates.
	CertificateTTL time.Duration
	// MinAgentVersion is the oldest Agent version accepted.
	MinAgentVersion string
	ShutdownTimeout time.Duration
	DrainDelay      time.Duration
	// ProxyProtocolFrom lists the layer-4 load balancers (CIDRs) that send
	// a PROXY protocol header; empty means none (NODEGW_PROXY_PROTOCOL_FROM).
	ProxyProtocolFrom []netip.Prefix
	// SyncEnabled is the rollout switch of revision sync (ADR-0048,
	// NODE_SYNC_ENABLED, default off). Off, the gateway joins no node to
	// revision sync and moves a node that has a sync row back to the
	// mailbox path on its next stream, so turning it off is the rollback.
	SyncEnabled bool
}

func loadNodeGateway(l *loader, c *Config) {
	c.NodeGateway = NodeGatewayConfig{
		Addr:            l.str("NODEGW_GRPC_ADDR", ":9443"),
		TLSCertFile:     l.str("NODEGW_TLS_CERT_FILE", ""),
		TLSKeyFile:      l.str("NODEGW_TLS_KEY_FILE", ""),
		CertificateTTL:  l.duration("NODEGW_NODE_CERT_TTL", 30*24*time.Hour, 2*time.Hour, 90*24*time.Hour),
		MinAgentVersion: l.str("NODEGW_MIN_AGENT_VERSION", "0.1.0"),
		ShutdownTimeout: l.duration("NODEGW_SHUTDOWN_TIMEOUT", 20*time.Second, time.Second, 10*time.Minute),
		DrainDelay:      l.duration("NODEGW_DRAIN_DELAY", 0, 0, 5*time.Minute),

		ProxyProtocolFrom: l.prefixes("NODEGW_PROXY_PROTOCOL_FROM"),
		SyncEnabled:       l.boolean("NODE_SYNC_ENABLED", false),
	}
	g := &c.NodeGateway
	validateListenAddr(l, "NODEGW_GRPC_ADDR", g.Addr)
	if _, port, err := splitHostPort(g.Addr); err == nil && port != "0" && g.Addr == c.Ops.Addr {
		l.errorf("NODEGW_GRPC_ADDR and OPS_ADDR must differ")
	}
	readable := func(key, path string) {
		if path == "" {
			l.errorf("%s is required", key)
			return
		}
		if _, err := l.src.ReadFile(path); err != nil {
			l.errorf("%s: cannot read %s: %v", key, path, err)
		}
	}
	readable("NODEGW_TLS_CERT_FILE", g.TLSCertFile)
	readable("NODEGW_TLS_KEY_FILE", g.TLSKeyFile)
	g.ClientCA = l.file("NODEGW_CLIENT_CA_FILE")
	g.IssuingCACert = l.file("NODEGW_ISSUING_CA_CERT_FILE")
	g.IssuingCAKey = l.secret("NODEGW_ISSUING_CA_KEY", true)
	if !semverPattern.MatchString(g.MinAgentVersion) {
		l.errorf("NODEGW_MIN_AGENT_VERSION: %q is not a version such as 1.2.3", g.MinAgentVersion)
	}
}

// file reads a required non-secret file named by key (a path).
func (l *loader) file(key string) []byte {
	path, ok := l.raw(key)
	if !ok {
		l.errorf("%s is required", key)
		return nil
	}
	b, err := l.src.ReadFile(path)
	if err != nil {
		l.errorf("%s: cannot read %s: %v", key, path, err)
		return nil
	}
	if len(b) == 0 {
		l.errorf("%s: %s is empty", key, path)
	}
	return b
}

// semverPattern is the Agent version format the nodes module enforces.
var semverPattern = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}(-[0-9A-Za-z.-]{1,32})?$`)
