package ipam

import (
	"errors"
	"net/netip"
	"testing"
)

func TestProbeAddress(t *testing.T) {
	for prefix, want := range map[string]string{
		"10.64.0.0/16": "10.64.255.254", "10.8.0.0/29": "10.8.0.6", "192.168.4.0/24": "192.168.4.254",
		"fd00::/64": "fd00::ffff:ffff:ffff:ffff", "fd00:1::/120": "fd00:1::ff", "10.8.0.0/30": "invalid IP",
	} {
		if got := ProbeAddress(netip.MustParsePrefix(prefix)).String(); got != want {
			t.Errorf("%s: probe address %s, want %s", prefix, got, want)
		}
	}
}

func TestPickBlock(t *testing.T) {
	super := netip.MustParsePrefix("10.64.0.0/14") // four /16s
	p := func(s string) netip.Prefix { return netip.MustParsePrefix(s) }
	for name, tc := range map[string]struct {
		used []netip.Prefix
		want string
	}{
		"empty":                {nil, "10.64.0.0/16"},
		"first taken":          {[]netip.Prefix{p("10.64.0.0/16")}, "10.65.0.0/16"},
		"a small pool counts":  {[]netip.Prefix{p("10.64.9.0/24")}, "10.65.0.0/16"},
		"a large pool counts":  {[]netip.Prefix{p("10.64.0.0/15")}, "10.66.0.0/16"},
		"gaps are filled":      {[]netip.Prefix{p("10.64.0.0/16"), p("10.66.0.0/16")}, "10.65.0.0/16"},
		"all taken: least use": {[]netip.Prefix{p("10.64.0.0/16"), p("10.64.0.0/16"), p("10.65.0.0/16"), p("10.65.0.0/16"), p("10.66.0.0/16"), p("10.67.0.0/16"), p("10.67.0.0/16")}, "10.66.0.0/16"},
		"outside is ignored":   {[]netip.Prefix{p("10.0.0.0/16"), p("172.16.0.0/16")}, "10.64.0.0/16"},
	} {
		if got := pickBlock(super, 16, tc.used); got.String() != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestValidAutoSupernet(t *testing.T) {
	for _, s := range []string{"10.64.0.0/10", "10.0.0.0/8", "172.16.0.0/12", "100.64.0.0/10", "192.168.0.0/16"} {
		if err := ValidAutoSupernet(netip.MustParsePrefix(s), AutoPrefixBits); err != nil {
			t.Errorf("%s refused: %v", s, err)
		}
	}
	for _, s := range []string{"10.64.0.1/10", "8.0.0.0/8", "10.0.0.0/7", "fd00::/8", "10.64.0.0/17", "0.0.0.0/0"} {
		if err := ValidAutoSupernet(netip.MustParsePrefix(s), AutoPrefixBits); !errors.Is(err, ErrInvalidPrefix) {
			t.Errorf("%s accepted: %v", s, err)
		}
	}
	// More than 4096 blocks.
	if err := ValidAutoSupernet(netip.MustParsePrefix("10.0.0.0/8"), 24); !errors.Is(err, ErrInvalidPrefix) {
		t.Errorf("huge supernet accepted: %v", err)
	}
}
