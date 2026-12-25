package ipcountry

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/netip"
	"strings"
	"testing"
)

func TestBuiltInList(t *testing.T) {
	list, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if list.Version() == "" {
		t.Error("the list has no version")
	}
	// Addresses whose country does not change from one list to the next.
	for addr, want := range map[string]string{
		"103.4.144.1":          "BD", // APNIC, Bangladesh
		"203.112.192.1":        "BD",
		"::ffff:103.4.144.1":   "BD", // IPv4-mapped
		"133.11.0.1":           "JP", // University of Tokyo
		"2001:200::1":          "JP", // WIDE
		"2a02:6b8::1":          "RU", // Yandex
		"10.1.2.3":             "",
		"192.168.1.1":          "",
		"127.0.0.1":            "",
		"0.0.0.0":              "",
		"224.0.0.1":            "",
		"255.255.255.255":      "",
		"::1":                  "",
		"fd00::1":              "",
		"fe80::1":              "",
		"ffff:ffff:ffff::ffff": "",
	} {
		if got := list.Country(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Country(%s) = %q, want %q", addr, got, want)
		}
	}
	if got := list.Country(netip.Addr{}); got != "" {
		t.Errorf("Country(no address) = %q", got)
	}
}

func TestRangeBorders(t *testing.T) {
	r := ranges[uint32]{starts: []uint32{0, 10, 20}, countries: [][2]byte{{'-', '-'}, {'B', 'D'}, {'I', 'N'}}}
	for v, want := range map[uint32]string{0: "", 9: "", 10: "BD", 19: "BD", 20: "IN", 1<<32 - 1: "IN"} {
		if got := r.find(v); got != want {
			t.Errorf("find(%d) = %q, want %q", v, got, want)
		}
	}
	if got := (&ranges[uint32]{}).find(1); got != "" {
		t.Errorf("empty table: %q", got)
	}
}

func TestDamagedListIsRefused(t *testing.T) {
	const one = "\x02\x00\x05--BD" // two ranges: 0 unknown, 5 BD
	pack := func(s string) []byte {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		if _, err := io.WriteString(zw, s); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	good := Magic + "\x01x" + one + one
	if _, err := parse(pack(good)); err != nil {
		t.Fatalf("a good list: %v", err)
	}
	for name, packed := range map[string][]byte{
		"empty":            nil,
		"not gzip":         []byte(good),
		"other magic":      pack(strings.Replace(good, "RVIPC1", "RVIPC2", 1)),
		"cut":              pack(good[:len(good)-1]),
		"extra bytes":      pack(good + "x"),
		"cut archive":      pack(good)[:len(pack(good))-4],
		"no ranges":        pack(Magic + "\x01x\x00\x00"),
		"too many ranges":  pack(Magic + "\x01x\xff\xff\xff\xff\x0f"),
		"same start twice": pack(Magic + "\x01x\x02\x00\x00--BD" + one),
		"start overflows":  pack(Magic + "\x01x\x02\x01\xff\xff\xff\xff\x0f--BD" + one),
		"bad country":      pack(Magic + "\x01x\x02\x00\x05--b1" + one),
	} {
		if _, err := parse(packed); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func BenchmarkCountry(b *testing.B) {
	list, err := Load()
	if err != nil {
		b.Fatal(err)
	}
	a := netip.MustParseAddr("103.4.144.1")
	for b.Loop() {
		list.Country(a)
	}
}
