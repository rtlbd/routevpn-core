package nodegw

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// The whole path of the idle clocks through the gateway, as an Agent uses
// it (mutual TLS, the Heartbeat call, handshakes on the Connect stream): the
// heartbeat that ends a time in which the node could not report starts the
// idle clocks of the node's peers again, the idle sweep revokes nothing
// before, and a handshake reported afterwards counts as it always did
// (ADR-0028, amendment of 2026-12-13). The outage is made by moving the
// stored heartbeat back; nothing waits for real time.
func TestHeartbeatAfterAnOutageRestartsIdleClocks(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sg-1")
	agent := h.client(cert, nil)
	const ttl = time.Hour
	heartbeat := func() {
		t.Helper()
		r, err := agent.Heartbeat(h.ctx, beat())
		if err != nil || r.GetHealth() != agentv1.HealthState_HEALTH_STATE_HEALTHY {
			t.Fatalf("heartbeat: %v %v", r, err)
		}
	}
	restarts := func() float64 {
		t.Helper()
		return counterValue(t, h.reg, "routevpn_node_events_total", map[string]string{"event": "idle_clocks_restarted"})
	}
	sweep := func() int {
		t.Helper()
		n, err := provisioning.SweepIdlePeers(h.ctx, h.pool, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	clockAge := func(peerID uuid.UUID) time.Duration {
		t.Helper()
		var secs float64
		if err := h.pool.QueryRow(h.ctx, `SELECT extract(epoch FROM now() - last_used_at)::float8 FROM vpn_peers WHERE id = $1`, peerID).Scan(&secs); err != nil {
			t.Fatal(err)
		}
		return time.Duration(secs * float64(time.Second))
	}
	status := func(peerID uuid.UUID) string {
		t.Helper()
		var s string
		if err := h.pool.QueryRow(h.ctx, `SELECT status || COALESCE(':' || revoke_reason, '') FROM vpn_peers WHERE id = $1`, peerID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	// The node enrols, reports and keeps its stream open. No peer exists
	// yet, so the first heartbeat has no clock to restart.
	heartbeat()
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	stream, err := agent.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				return
			}
		}
	}()
	h.waitStream(nodeID, true)
	if n := restarts(); n != 0 {
		t.Fatalf("%v restarts on a node without peers", n)
	}

	// Two customers with saved configurations; neither opened the app for
	// two TTLs. (peerOn picks addresses at random: move the first one out
	// of its range so that the second cannot collide.)
	quiet := h.peerOn(nodeID)
	exec(`UPDATE vpn_peers SET address = '10.90.0.250/32' WHERE id = $1`, quiet)
	used := h.peerOn(nodeID)
	exec(`UPDATE vpn_peers SET last_used_at = now() - make_interval(secs => $2) WHERE node_id = $1`, nodeID, (2 * ttl).Seconds())

	// Heartbeats stopped half an hour ago (the Core was down; nobody marked
	// the node, so it is still "healthy"). The sweep must not read the
	// silence as "not used".
	exec(`UPDATE vpn_node_status SET last_heartbeat_at = now() - interval '30 minutes' WHERE node_id = $1`, nodeID)
	if n := sweep(); n != 0 {
		t.Fatalf("the sweep revoked %d peers of a node whose heartbeats had stopped", n)
	}

	// The first heartbeat after the outage restarts both clocks, once.
	heartbeat()
	if n := restarts(); n != 1 {
		t.Fatalf("%v restarts after the outage, want 1", n)
	}
	for _, p := range []uuid.UUID{quiet, used} {
		if age := clockAge(p); age > time.Minute {
			t.Fatalf("idle clock of %s after the outage: %v", p, age)
		}
	}
	if n := sweep(); n != 0 {
		t.Fatalf("the sweep revoked %d peers right after the outage", n)
	}
	heartbeat()
	if n := restarts(); n != 1 {
		t.Fatalf("an ordinary heartbeat restarted clocks: %v restarts", n)
	}

	// A full TTL later one of the two has used the VPN: the Agent reports
	// its handshake on the stream. Only the other one is idle.
	exec(`UPDATE vpn_peers SET last_used_at = now() - make_interval(secs => $2) WHERE node_id = $1`, nodeID, (ttl + time.Minute).Seconds())
	if err := stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
		Event: &agentv1.Event_PeerHandshakes{PeerHandshakes: &agentv1.PeerHandshakes{Handshakes: []*agentv1.PeerHandshake{
			{PeerId: used.String(), LatestHandshake: timestamppb.Now()},
		}}}}}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		open, err := sessions.List(h.ctx, h.pool, sessions.Filter{PeerID: used, OpenOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(open) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the handshake opened no session")
		}
	}
	// The heartbeat is fresh again for the sweep (the test's node sends
	// none on its own).
	heartbeat()
	if n := sweep(); n != 1 {
		t.Fatalf("the sweep revoked %d peers a full TTL after the outage, want 1", n)
	}
	if got := status(quiet); got != "revoking:idle" {
		t.Fatalf("the unused peer: %s", got)
	}
	if got := status(used); got != "active" {
		t.Fatalf("the peer with a handshake: %s", got)
	}
	if n := restarts(); n != 1 {
		t.Fatalf("%v restarts in the end, want 1", n)
	}
}
