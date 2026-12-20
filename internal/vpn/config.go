package vpn

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// ClientSettings are deployment-wide client configuration values.
type ClientSettings struct {
	// DNS servers the client uses inside the tunnel.
	DNS []netip.Addr
	// MTU of the client interface.
	MTU int
	// PersistentKeepalive in seconds (keeps NAT mappings open).
	PersistentKeepalive int
}

// DefaultClientSettings are used when the deployment sets none.
func DefaultClientSettings() ClientSettings {
	return ClientSettings{
		DNS:                 []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("1.0.0.1")},
		MTU:                 1280,
		PersistentKeepalive: 25,
	}
}

// ClientConfig is what the client needs to bring the tunnel up, except its
// private key: the device's own (ADR-0007), or the one the Core holds,
// which only DeviceConfig adds (ADR-0034).
type ClientConfig struct {
	// Address is the interface address list: the IPv4 /32 and, on a
	// dual-stack engine, the IPv6 /128 ("10.8.1.2/32, fd86::2/128").
	Address             string
	DNS                 []string
	MTU                 int
	Obfuscation         []nodes.EngineParam
	ServerPublicKey     string
	Endpoint            string
	AllowedIPs          []string
	PersistentKeepalive int
	// Text is the same configuration in wg-quick / AmneziaWG format, without
	// the PrivateKey line (the app inserts it).
	Text string
}

// ErrEngineUnknown means the node has not reported its engine yet.
var ErrEngineUnknown = errors.New("vpn: the node has not reported its VPN engine")

func loadEngine(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string) (*nodes.Engine, error) {
	e, err := nodes.GetEngine(ctx, db, nodeID, engineID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, ErrEngineUnknown
	}
	return e, nil
}

// clientAllowedIPs are a client's tunnel routes: everything, IPv6 too, so
// that IPv6 does not leak outside a tunnel without an IPv6 address.
func clientAllowedIPs() []string { return []string{"0.0.0.0/0", "::/0"} }

// Build renders the configuration of an active peer.
func (c ClientSettings) Build(peer *provisioning.Peer, host string, port int, eng *nodes.Engine) (*ClientConfig, error) {
	if len(eng.ServerPublicKey) != 32 {
		return nil, ErrEngineUnknown
	}
	cfg := &ClientConfig{
		Address:             strings.Join(peer.AllowedIPs(), ", "),
		MTU:                 c.MTU,
		Obfuscation:         eng.Params,
		ServerPublicKey:     base64.StdEncoding.EncodeToString(eng.ServerPublicKey),
		Endpoint:            net.JoinHostPort(host, strconv.Itoa(port)),
		AllowedIPs:          clientAllowedIPs(),
		PersistentKeepalive: c.PersistentKeepalive,
	}
	for _, d := range c.DNS {
		cfg.DNS = append(cfg.DNS, d.String())
	}
	var b strings.Builder
	b.WriteString("[Interface]\n")
	fmt.Fprintf(&b, "Address = %s\n", cfg.Address)
	if len(cfg.DNS) > 0 {
		fmt.Fprintf(&b, "DNS = %s\n", strings.Join(cfg.DNS, ", "))
	}
	if cfg.MTU > 0 {
		fmt.Fprintf(&b, "MTU = %d\n", cfg.MTU)
	}
	for _, p := range cfg.Obfuscation {
		fmt.Fprintf(&b, "%s = %s\n", p.Key, p.Value)
	}
	b.WriteString("\n[Peer]\n")
	fmt.Fprintf(&b, "PublicKey = %s\n", cfg.ServerPublicKey)
	fmt.Fprintf(&b, "Endpoint = %s\n", cfg.Endpoint)
	fmt.Fprintf(&b, "AllowedIPs = %s\n", strings.Join(cfg.AllowedIPs, ", "))
	if cfg.PersistentKeepalive > 0 {
		fmt.Fprintf(&b, "PersistentKeepalive = %d\n", cfg.PersistentKeepalive)
	}
	cfg.Text = b.String()
	return cfg, nil
}

// WithPrivateKey inserts the PrivateKey line as the first line of the
// [Interface] section of a rendered configuration.
func WithPrivateKey(text, private string) string {
	return strings.Replace(text, "[Interface]\n", "[Interface]\nPrivateKey = "+private+"\n", 1)
}
