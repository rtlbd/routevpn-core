package nodegw

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/ipcountry"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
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

// messages is an Agent stream that delivers its messages, then ends.
type messages struct {
	grpc.BidiStreamingServer[agentv1.ConnectRequest, agentv1.ConnectResponse]
	left []*agentv1.ConnectRequest
}

func (m *messages) Recv() (*agentv1.ConnectRequest, error) {
	if len(m.left) == 0 {
		return nil, io.EOF
	}
	next := m.left[0]
	m.left = m.left[1:]
	return next, nil
}

// TestEndpointIsNeverLogged (ADR-0058 §8): at debug level, neither an
// address a device connects from nor a value the gateway drops reaches the
// log, also when the report fails: refused by the database (whose error
// detail quotes the row) or larger than a report may be.
func TestEndpointIsNeverLogged(t *testing.T) {
	h := startGateway(t)
	nodeID, _ := h.enrolled("sg-1")
	stored, refused := h.peerOn(nodeID), h.peerOn(nodeID)
	if _, err := dbtest.OwnerPool(t, h.pool.Config().ConnString()).Exec(h.ctx,
		`ALTER TABLE vpn_sessions ADD CONSTRAINT refuse_one CHECK (last_ip <> '198.51.100.77')`); err != nil {
		t.Fatal(err)
	}
	at := timestamppb.Now()
	report := func(hs ...*agentv1.PeerHandshake) *agentv1.ConnectRequest {
		return &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
			Event: &agentv1.Event_PeerHandshakes{PeerHandshakes: &agentv1.PeerHandshakes{Handshakes: hs}}}}}
	}
	from := func(peer uuid.UUID, ip string) *agentv1.PeerHandshake {
		return &agentv1.PeerHandshake{PeerId: peer.String(), LatestHandshake: at, EndpointIp: ip}
	}
	tooMany := make([]*agentv1.PeerHandshake, sessions.MaxBatch+1)
	for i := range tooMany {
		tooMany[i] = from(uuid.New(), "203.0.113.24")
	}
	var out bytes.Buffer
	log := logger.New(&out, logger.Options{Level: slog.LevelDebug})
	srv := &server{log: log, metrics: h.gw.hub.metrics, hub: h.gw.hub}
	if err := srv.receive(&streamSession{nodeID: nodeID, ctx: h.ctx}, &messages{left: []*agentv1.ConnectRequest{
		report(from(stored, "203.0.113.24")),
		report(from(stored, "203.0.113.24:51820"), from(stored, "fe80::24%eth0"), from(uuid.New(), "203.0.113.24")),
		report(from(refused, "198.51.100.77")),
		report(tooMany...),
	}}); err != io.EOF { //nolint:errorlint // the stream's own value
		t.Fatal(err)
	}
	list, err := sessions.List(h.ctx, h.pool, sessions.Filter{NodeID: nodeID})
	if err != nil || len(list) != 1 || list[0].PeerID != stored || list[0].LastIP == nil {
		t.Fatalf("sessions: %+v, %v", list, err)
	}
	// Both failures are logged, so the check below reads a log that speaks.
	if n := strings.Count(out.String(), "agent message rejected"); n != 2 || !strings.Contains(out.String(), "refuse_one") {
		t.Fatalf("%d rejected messages in the log, want 2:\n%s", n, out.String())
	}
	for _, part := range []string{"203.0.113", "198.51.100", "fe80::24", "51820"} {
		if strings.Contains(out.String(), part) {
			t.Errorf("the log holds %s:\n%s", part, out.String())
		}
	}
}
