package config

import "net/netip"

// VPNClientConfig holds deployment-wide values of the client configuration
// the API hands out (internal/vpn).
type VPNClientConfig struct {
	// DNS servers inside the tunnel.
	DNS []netip.Addr
	// MTU of the client interface.
	MTU int
	// PersistentKeepalive in seconds (0 disables it).
	PersistentKeepalive int
}

func loadVPNClient(l *loader, c *Config) {
	c.VPNClient = VPNClientConfig{
		MTU:                 l.intRange("VPN_CLIENT_MTU", 1280, 1280, 1420),
		PersistentKeepalive: l.intRange("VPN_CLIENT_KEEPALIVE", 25, 0, 120),
	}
	dns := l.list("VPN_CLIENT_DNS")
	if len(dns) == 0 {
		dns = []string{"1.1.1.1", "1.0.0.1"}
	}
	if len(dns) > 4 {
		l.errorf("VPN_CLIENT_DNS: at most 4 servers")
	}
	for _, s := range dns {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" || a.IsUnspecified() {
			l.errorf("VPN_CLIENT_DNS: %q is not an IP address", s)
			continue
		}
		if !a.Is4() {
			// Tunnels are IPv4-only and route ::/0 into the tunnel, so an
			// IPv6 resolver would be unreachable.
			l.errorf("VPN_CLIENT_DNS: %q is not an IPv4 address (tunnels are IPv4-only)", s)
			continue
		}
		c.VPNClient.DNS = append(c.VPNClient.DNS, a)
	}
}
