package nodegw

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/ipcountry"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

func TestEndpointAddr(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.24":        "203.0.113.24",
		"2001:db8::7":         "2001:db8::7",
		"2001:DB8:0:0::7":     "2001:db8::7",
		"::ffff:203.0.113.24": "203.0.113.24",
		"0000:0000:0000:0000:0000:ffff:203.000.113.024": "", // leading zeros are refused
		"0000:0000:0000:0000:0000:ffff:203.100.113.124": "203.100.113.124",
		// Private networks are kept.
		"10.0.0.7":    "10.0.0.7",
		"192.168.1.9": "192.168.1.9",
		"100.64.3.2":  "100.64.3.2",
		"fd00::9":     "fd00::9",

		"":                     "",
		"203.0.113.24:51820":   "",
		"[2001:db8::7]:51820":  "",
		"[2001:db8::7]":        "",
		"203.0.113.0/24":       "",
		"203.0.113":            "",
		"203.0.113.256":        "",
		" 203.0.113.24":        "",
		"(none)":               "",
		"example.com":          "",
		"2001:db8::7%eth0":     "",
		"::ffff:1.2.3.4%eth0":  "",
		"0.0.0.0":              "",
		"::":                   "",
		"::ffff:0.0.0.0":       "",
		"127.0.0.1":            "",
		"::1":                  "",
		"::ffff:127.0.0.1":     "",
		"224.0.0.1":            "",
		"ff02::1":              "",
		"::ffff:239.1.1.1":     "",
		"169.254.10.10":        "",
		"fe80::1":              "",
		"fe80::1%eth0":         "",
		"::ffff:169.254.10.10": "",
		"203.0.113.24" + strings.Repeat(" ", 1<<20): "",
	} {
		got := endpointAddr(in)
		if got.IsValid() != (want != "") || got.IsValid() && got.String() != want {
			t.Errorf("%.60q: %v, want %q", in, got, want)
		}
	}
}

// TestHandshakeEndpoint: an address reported on the stream is stored with
// its country from the built-in list; an unusable one is dropped and its
// handshake counts all the same.
func TestHandshakeEndpoint(t *testing.T) {
	table, err := ipcountry.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := startGatewayWith(t, func(g *Gateway) {
		g.hub.sessions.(*sessions.Service).WithCountries(table)
	})
	nodeID, cert := h.enrolled("sg-1")
	good, bad, none := h.peerOn(nodeID), h.peerOn(nodeID), h.peerOn(nodeID)
	probe := uuid.New()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address)
		VALUES ($1, $2, 'default', $3, $4, '10.90.0.254/32')`, probe, nodeID, make([]byte, 32), make([]byte, 60)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	stream, err := h.client(cert, nil).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.waitStream(nodeID, true)
	at := timestamppb.Now()
	// One report is one transaction: the sessions appear together.
	if err := stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
		Event: &agentv1.Event_PeerHandshakes{PeerHandshakes: &agentv1.PeerHandshakes{Handshakes: []*agentv1.PeerHandshake{
			{PeerId: probe.String(), LatestHandshake: at, EndpointIp: "8.8.8.8"}, // the probe has no session
			{PeerId: good.String(), LatestHandshake: at, EndpointIp: "::ffff:8.8.8.8"},
			{PeerId: bad.String(), LatestHandshake: at, EndpointIp: "8.8.4.4:51820"},
			{PeerId: none.String(), LatestHandshake: at},
		}}}}}}); err != nil {
		t.Fatal(err)
	}
	var list []*sessions.Session
	for deadline := time.Now().Add(5 * time.Second); len(list) != 3; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions, want 3", len(list))
		}
		if list, err = sessions.List(h.ctx, h.pool, sessions.Filter{NodeID: nodeID}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range list {
		if s.PeerID != good {
			if s.FirstIP != nil || s.LastIP != nil || s.FirstCountry != nil || s.LastCountry != nil {
				t.Errorf("a peer without a usable address has one: %+v", s)
			}
			continue
		}
		if s.LastIP == nil || *s.LastIP != "8.8.8.8" || *s.FirstIP != "8.8.8.8" || s.LastCountry == nil || *s.LastCountry != "US" {
			t.Errorf("address %v country %v", s.LastIP, s.LastCountry)
		}
	}
}
