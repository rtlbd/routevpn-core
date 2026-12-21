package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net/netip"
)

// runFleetULA implements "admin fleet-ula": it prints a freshly generated
// unique local IPv6 /64 (RFC 4193) for VPN_FLEET_IPV6_CIDR (ADR-0048
// decision 7, owner decision D5). It needs no configuration or database
// and stores nothing: the API stores the range once at its next start, and
// it never changes afterwards, so generate it once per deployment.
func runFleetULA(args []string, random io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		_, _ = fmt.Fprint(stderr, "usage: admin fleet-ula\n")
		return 2
	}
	p, err := newFleetULA(random)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fleet-ula: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, p)
	return 0
}

// newFleetULA returns fdXX:XXXX:XXXX:0000::/64: the prefix fd00::/8 (L
// bit set, locally assigned), a 40-bit Global ID from random (RFC 4193
// section 3.2: pseudo-random, so that two deployments almost never
// collide) and Subnet ID 0, the first /64 of the site's /48.
func newFleetULA(random io.Reader) (netip.Prefix, error) {
	var a [16]byte
	a[0] = 0xfd
	if _, err := io.ReadFull(random, a[1:6]); err != nil {
		return netip.Prefix{}, fmt.Errorf("read random Global ID: %w", err)
	}
	return netip.PrefixFrom(netip.AddrFrom16(a), 64), nil
}

// defaultRandom is the source of the Global ID.
func defaultRandom() io.Reader { return rand.Reader }
