package config

import (
	"strings"
	"testing"
)

func TestFleetSettings(t *testing.T) {
	for _, comp := range []Component{ComponentAPI, ComponentWorker} {
		c, err := Load(testSource(t, baseEnv(), nil), comp)
		if err != nil {
			t.Fatal(err)
		}
		if c.Fleet.Mode != FleetModeOff || c.Fleet.Enabled() || c.Fleet.IPv6.IsValid() || c.Fleet.MaxAddressesPerUser != 0 {
			t.Fatalf("component %d defaults: %+v", comp, c.Fleet)
		}
	}
	for raw, want := range map[string]string{"off": FleetModeOff, "staff": FleetModeStaff, "ALL": FleetModeAll} {
		env := baseEnv()
		env["VPN_FLEET_MODE"] = raw
		env["VPN_FLEET_IPV6_CIDR"] = "fd12:3456:789a:1::/64"
		env["VPN_FLEET_ADDRESSES_PER_USER"] = "7"
		c, err := Load(testSource(t, env, nil), ComponentWorker)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if c.Fleet.Mode != want || c.Fleet.Enabled() != (want != FleetModeOff) || c.Fleet.IPv6.String() != "fd12:3456:789a:1::/64" ||
			c.Fleet.MaxAddressesPerUser != 7 {
			t.Fatalf("%s: %+v", raw, c.Fleet)
		}
	}
	for name, kv := range map[string][2]string{
		"unknown mode":     {"VPN_FLEET_MODE", "canary"},
		"empty-ish mode":   {"VPN_FLEET_MODE", "on"},
		"not a prefix":     {"VPN_FLEET_IPV6_CIDR", "fd12:3456:789a::"},
		"ipv4":             {"VPN_FLEET_IPV6_CIDR", "10.200.0.0/16"},
		"mapped ipv4":      {"VPN_FLEET_IPV6_CIDR", "::ffff:10.200.0.0/112"},
		"not a /64":        {"VPN_FLEET_IPV6_CIDR", "fd12:3456:789a::/48"},
		"too small":        {"VPN_FLEET_IPV6_CIDR", "fd12:3456:789a::/96"},
		"host bits set":    {"VPN_FLEET_IPV6_CIDR", "fd12:3456:789a:0:1::/64"},
		"global unicast":   {"VPN_FLEET_IPV6_CIDR", "2001:db8:1:2::/64"},
		"fc00 (L bit off)": {"VPN_FLEET_IPV6_CIDR", "fc12:3456:789a::/64"},
		"link local":       {"VPN_FLEET_IPV6_CIDR", "fe80::/64"},
		"negative cap":     {"VPN_FLEET_ADDRESSES_PER_USER", "-1"},
		"cap too large":    {"VPN_FLEET_ADDRESSES_PER_USER", "1001"},
		"cap not a number": {"VPN_FLEET_ADDRESSES_PER_USER", "many"},
	} {
		for _, comp := range []Component{ComponentAPI, ComponentWorker} {
			env := baseEnv()
			env[kv[0]] = kv[1]
			if _, err := Load(testSource(t, env, nil), comp); err == nil || !strings.Contains(err.Error(), kv[0]) {
				t.Errorf("%s (component %d): %v", name, comp, err)
			}
		}
	}
	// The node gateway and the admin CLI do not read them.
	env := baseEnv()
	env["VPN_FLEET_MODE"] = "bogus"
	env["VPN_FLEET_IPV6_CIDR"] = "bogus"
	if _, err := Load(testSource(t, env, nil), ComponentAdmin); err != nil {
		t.Fatalf("admin: %v", err)
	}
}
