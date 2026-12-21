package main

import (
	"bytes"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"testing/iotest"
)

func TestFleetULA(t *testing.T) {
	// The command line is split at run time: gosec (G602) otherwise
	// propagates a one-element literal through run into runPKI(args[1:]).
	cmd := strings.Fields("fleet-ula")
	var out, errOut bytes.Buffer
	if code := run(cmd, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	ula := netip.MustParsePrefix("fd00::/8")
	if !p.Addr().Is6() || p.Bits() != 64 || p != p.Masked() || !ula.Contains(p.Addr()) {
		t.Fatalf("not a unique local /64 network: %s", p)
	}
	// Two runs differ (40 random bits).
	var again bytes.Buffer
	if code := run(cmd, strings.NewReader(""), &again, &errOut); code != 0 || again.String() == out.String() {
		t.Fatalf("second run: exit %d, %q twice", code, out.String())
	}

	// The layout: fd, the Global ID (40 bits), Subnet ID 0, interface ID 0.
	p, err = newFleetULA(bytes.NewReader([]byte{0x12, 0x34, 0x56, 0x78, 0x9a, 0xff}))
	if err != nil || p.String() != "fd12:3456:789a::/64" {
		t.Fatalf("newFleetULA = %s, %v", p, err)
	}
	if _, err := newFleetULA(iotest.ErrReader(errors.New("no entropy"))); err == nil {
		t.Fatal("a failing random source was accepted")
	}
	errOut.Reset()
	if code := runFleetULA(nil, iotest.ErrReader(errors.New("no entropy")), &bytes.Buffer{}, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), "no entropy") {
		t.Fatalf("failing source: exit %d, %q", code, errOut.String())
	}
	if code := run(strings.Fields("fleet-ula extra"), strings.NewReader(""), &bytes.Buffer{}, &errOut); code != 2 {
		t.Fatalf("extra argument: exit %d", code)
	}
}
