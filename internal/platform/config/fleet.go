package config

import (
	"net/netip"
	"strings"
)

// FleetConfig configures fleet-wide installations (ADR-0048 Phase 3): one
// peer per device on every eligible fleet node, with a stable fleet
// address. Loaded for the API and the worker.
type FleetConfig struct {
	// Mode is the rollout switch (VPN_FLEET_MODE; owner decision D4):
	// FleetModeOff (default) installs nothing, FleetModeStaff only staff
	// accounts' devices, FleetModeAll every eligible device.
	Mode string
	// IPv6 is the deployment's IPv6 fleet range, a unique local /64
	// (VPN_FLEET_IPV6_CIDR; owner decision D5); the zero Prefix when unset.
	// It is stored once in vpn_fleet_pools at the API's start and never
	// changed there. IPv6 fleet addresses are allocated only while it is
	// set, and installed only after the Debian 13 verification.
	IPv6 netip.Prefix
	// MaxAddressesPerUser caps the live IPv4 fleet addresses one account
	// holds (VPN_FLEET_ADDRESSES_PER_USER, 0-1000; security review S3):
	// 0 (default) means the active subscription's device limit, a positive
	// value is used as is. A connect of a device beyond the cap takes the
	// session path.
	MaxAddressesPerUser int
}

// MaxFleetAddressesPerUser is the upper bound of
// VPN_FLEET_ADDRESSES_PER_USER.
const MaxFleetAddressesPerUser = 1000

// Fleet modes (VPN_FLEET_MODE).
const (
	FleetModeOff   = "off"
	FleetModeStaff = "staff"
	FleetModeAll   = "all"
)

// Enabled reports whether fleet installations are written at all.
func (f FleetConfig) Enabled() bool { return f.Mode == FleetModeStaff || f.Mode == FleetModeAll }

func loadFleet(l *loader, c *Config) {
	f := FleetConfig{Mode: strings.ToLower(l.str("VPN_FLEET_MODE", FleetModeOff))}
	switch f.Mode {
	case FleetModeOff, FleetModeStaff, FleetModeAll:
	default:
		l.errorf("VPN_FLEET_MODE: %q is not off, staff or all", f.Mode)
		f.Mode = FleetModeOff
	}
	if raw := l.str("VPN_FLEET_IPV6_CIDR", ""); raw != "" {
		// ipam.ValidFleetIPv6 repeats the check when the API stores it
		// (config does not import ipam).
		p, err := netip.ParsePrefix(raw)
		switch {
		case err != nil || !p.Addr().Is6() || p.Addr().Is4In6() || p.Addr().Zone() != "":
			l.errorf("VPN_FLEET_IPV6_CIDR: must be an IPv6 prefix, e.g. the output of admin fleet-ula")
		case p.Bits() != 64 || p != p.Masked():
			l.errorf("VPN_FLEET_IPV6_CIDR: must be a /64 written as its network address (%s)", p.Masked())
		case !netip.MustParsePrefix("fd00::/8").Contains(p.Addr()): // RFC 4193, L bit set
			l.errorf("VPN_FLEET_IPV6_CIDR: must be a unique local /64 inside fd00::/8 (admin fleet-ula generates one)")
		default:
			f.IPv6 = p
		}
	}
	f.MaxAddressesPerUser = l.intRange("VPN_FLEET_ADDRESSES_PER_USER", 0, 0, MaxFleetAddressesPerUser)
	c.Fleet = f
}
