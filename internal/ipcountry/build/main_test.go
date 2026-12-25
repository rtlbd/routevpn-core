package main

import (
	"fmt"
	"strings"
	"testing"
)

func show(rs []entry) string {
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "%x=%s ", r.start, r.country)
	}
	return strings.TrimSpace(b.String())
}

func TestRead(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
		bits           int
	}{
		{"gap and end", "0.0.0.2,0.0.0.3,AU\n0.0.0.6,0.0.0.7,CN\n", "0=-- 2=AU 4=-- 6=CN 8=--", 32},
		{"same country joined", "0.0.0.0,0.0.0.3,AU\n0.0.0.4,0.0.0.7,AU\n", "0=AU 8=--", 32},
		{"to the last address", "0.0.0.0,255.255.255.255,AU\n", "0=AU", 32},
		{"IPv6", "2000::,2000:0:0:1:ffff:ffff:ffff:ffff,CH\n", "0=-- 2000000000000000=CH 2000000000000002=--", 64},
		{"IPv6 inside one /64", "2000::,2000::5,CH\n2000::6,2000::7,AU\n2000::8,2000::ffff:ffff:ffff:ffff,CH\n",
			"0=-- 2000000000000000=CH 2000000000000001=--", 64},
		{"IPv6 border inside a /64", "2000::,2000:0:0:1::5,US\n2000:0:0:1::6,2000:0:0:3:ffff:ffff:ffff:ffff,AU\n",
			"0=-- 2000000000000000=US 2000000000000002=AU 2000000000000004=--", 64},
	} {
		got, err := read(strings.NewReader(tc.in), tc.bits)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if show(got) != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, show(got), tc.want)
		}
	}
	for name, in := range map[string]string{
		"overlap":      "0.0.0.0,0.0.0.3,AU\n0.0.0.3,0.0.0.7,CN\n",
		"backwards":    "0.0.0.3,0.0.0.0,AU\n",
		"not ordered":  "0.0.0.8,0.0.0.9,AU\n0.0.0.1,0.0.0.2,CN\n",
		"IPv6 in IPv4": "2000::,2000::1,AU\n",
		"bad address":  "x,0.0.0.3,AU\n",
		"bad country":  "0.0.0.0,0.0.0.3,au\n",
		"no country":   "0.0.0.0,0.0.0.3\n",
	} {
		if _, err := read(strings.NewReader(in), 32); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
