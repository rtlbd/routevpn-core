package vpn

import (
	"crypto/rand"
	"encoding/base64"
	"net/netip"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

func TestBuildWritesAmneziaWG31Params(t *testing.T) {
	// The AmneziaWG 3.1 fields come after I1..I5, in the order and the form
	// (switches as "on") 3x-ui v3.12.0 writes them into a client
	// configuration. The values are the engine's canonical ones (nodes).
	hpkRaw := make([]byte, 32)
	if _, err := rand.Read(hpkRaw); err != nil {
		t.Fatal(err)
	}
	hpk := base64.StdEncoding.EncodeToString(hpkRaw)
	srv := make([]byte, 32)
	srv[0] = 7
	eng := &nodes.Engine{ServerPublicKey: srv, Params: []nodes.EngineParam{
		{Key: "Jc", Value: "4"}, {Key: "Jmin", Value: "50"}, {Key: "Jmax", Value: "180"},
		{Key: "S1", Value: "40"}, {Key: "S2", Value: "77"}, {Key: "S3", Value: "30"}, {Key: "S4", Value: "16"},
		{Key: "H1", Value: "123456789"}, {Key: "H2", Value: "623456789"}, {Key: "H3", Value: "1123456789"}, {Key: "H4", Value: "1623456789"},
		{Key: "I1", Value: "<r 64>"},
		{Key: "HeaderProtectionKey", Value: hpk},
		{Key: "ContentPaddingAddition", Value: "12-40"},
		{Key: "RekeyAfterTime", Value: "110-130"}, {Key: "RekeyTimeout", Value: "4-6"},
		{Key: "RejectAfterTime", Value: "170-220"}, {Key: "KeepaliveTimeout", Value: "9-14"},
		{Key: "MaxHandshakeAttempts", Value: "18-30"},
		{Key: "RandomTrailers", Value: "on"}, {Key: "DisableCookies", Value: "on"},
	}}
	v6 := netip.MustParsePrefix("fd86::3/128")
	peer := &provisioning.Peer{Address: netip.MustParsePrefix("10.50.0.3/32"), AddressV6: &v6}
	cfg, err := DefaultClientSettings().Build(peer, "sg-1.vpn.example.net", 51820, eng)
	if err != nil {
		t.Fatal(err)
	}
	want := "[Interface]\n" +
		"Address = 10.50.0.3/32, fd86::3/128\n" +
		"DNS = 1.1.1.1, 1.0.0.1\n" +
		"MTU = 1280\n" +
		"Jc = 4\nJmin = 50\nJmax = 180\n" +
		"S1 = 40\nS2 = 77\nS3 = 30\nS4 = 16\n" +
		"H1 = 123456789\nH2 = 623456789\nH3 = 1123456789\nH4 = 1623456789\n" +
		"I1 = <r 64>\n" +
		"HeaderProtectionKey = " + hpk + "\n" +
		"ContentPaddingAddition = 12-40\n" +
		"RekeyAfterTime = 110-130\n" +
		"RekeyTimeout = 4-6\n" +
		"RejectAfterTime = 170-220\n" +
		"KeepaliveTimeout = 9-14\n" +
		"MaxHandshakeAttempts = 18-30\n" +
		"RandomTrailers = on\n" +
		"DisableCookies = on\n" +
		"\n[Peer]\n" +
		"PublicKey = " + base64.StdEncoding.EncodeToString(srv) + "\n" +
		"Endpoint = sg-1.vpn.example.net:51820\n" +
		"AllowedIPs = 0.0.0.0/0, ::/0\n" +
		"PersistentKeepalive = 25\n"
	if cfg.Text != want {
		t.Fatalf("configuration\n got:\n%s\nwant:\n%s", cfg.Text, want)
	}
	if len(cfg.Obfuscation) != len(eng.Params) {
		t.Fatalf("obfuscation has %d of %d params", len(cfg.Obfuscation), len(eng.Params))
	}
	withKey := WithPrivateKey(cfg.Text, "<device key>")
	if withKey[:len("[Interface]\nPrivateKey = <device key>\nAddress")] != "[Interface]\nPrivateKey = <device key>\nAddress" {
		t.Fatalf("private key line:\n%s", withKey)
	}
}
