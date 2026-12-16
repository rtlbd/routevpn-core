package nodegw

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// enrolled registers a node over gRPC and returns its ID and client cert.
func (h *harness) enrolled(name string) (uuid.UUID, *tls.Certificate) {
	h.t.Helper()
	id := h.node(name)
	key := newKey(h.t)
	reg, err := h.client(nil, nil).RegisterNode(h.ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: h.token(id), CsrDer: csrDER(h.t, key),
		AgentVersion: "1.0.0", Capabilities: []string{"peers.v1"}})
	if err != nil {
		h.t.Fatal(err)
	}
	return id, tlsCert(reg.GetCertificate(), key)
}

func (h *harness) waitStream(nodeID uuid.UUID, want bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ok, err := provisioning.NodeConnected(h.ctx, h.pool, nodeID)
		if err != nil {
			h.t.Fatal(err)
		}
		if ok == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("stream connected=%v not reached", want)
}

// peerOn inserts a peer of a fresh device on the node (direct SQL).
func (h *harness) peerOn(nodeID uuid.UUID) uuid.UUID {
	h.t.Helper()
	var userID, deviceID, keyID, poolID, peerID uuid.UUID
	q := func(sql string, dst *uuid.UUID, args ...any) {
		h.t.Helper()
		if err := h.pool.QueryRow(h.ctx, sql, args...).Scan(dst); err != nil {
			h.t.Fatal(err)
		}
	}
	q(`INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, &userID, uuid.NewString()+"@example.com")
	q(`INSERT INTO devices (user_id, name, platform) VALUES ($1, 'd', 'linux') RETURNING id`, &deviceID, userID)
	q(`INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, &keyID, deviceID)
	q(`INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.90.0.0/24') ON CONFLICT (node_id, engine_id, family) DO UPDATE SET cidr = EXCLUDED.cidr RETURNING id`, &poolID, nodeID)
	q(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address, status, activated_at)
		VALUES ($1, $2, $3, $4, $5, ('10.90.0.' || (2 + floor(random() * 200))::int || '/32')::inet, 'active', now()) RETURNING id`,
		&peerID, userID, deviceID, keyID, nodeID, poolID)
	return peerID
}

func TestConnectStreamCommandsAndEvents(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sg-1")

	// Without a certificate the stream is refused.
	anonStream, err := h.client(nil, nil).Connect(h.ctx)
	if err == nil {
		_, err = anonStream.Recv()
	}
	wantCode(t, err, codes.Unauthenticated)

	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	stream, err := h.client(cert, nil).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The Agent side: answer every command with OK.
	agentErr := make(chan error, 1)
	go func() {
		for {
			cmd, err := stream.Recv()
			if err != nil {
				agentErr <- err
				return
			}
			res := &agentv1.CommandResult{CommandId: cmd.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
			if e := cmd.GetEnsurePeer(); e != nil {
				res.Result = &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: e.GetPeer().GetGeneration()}}
			}
			if err := stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: res}}); err != nil {
				agentErr <- err
				return
			}
		}
	}()
	h.waitStream(nodeID, true)
	// Opening the stream queues a reconciliation at the end of the window
	// (right after the stream marker is written).
	var runAt time.Time
	for deadline := time.Now().Add(5 * time.Second); ; {
		err := h.pool.QueryRow(h.ctx, `SELECT run_at FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'reason' = 'agent_connected'
			AND payload->>'node_id' = $1`, nodeID.String()).Scan(&runAt)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reconcile on connect: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if time.Until(runAt) > provisioning.ReconcileDebounce {
		t.Fatalf("reconcile on connect runs at %v", runAt)
	}

	// A command from a worker reaches the Agent and its result comes back.
	m := provisioning.NewMailbox(h.pool)
	res, err := m.Execute(h.ctx, nodeID, provisioning.CommandEnsurePeer, &agentv1.ConnectResponse{Command: &agentv1.ConnectResponse_EnsurePeer{
		EnsurePeer: &agentv1.EnsurePeer{Peer: &agentv1.Peer{PeerId: uuid.NewString(), PublicKey: make([]byte, 32), AllowedIps: []string{"10.90.0.9/32"}, Generation: 4}}}})
	if err != nil || res.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK || res.GetEnsurePeer().GetAppliedGeneration() != 4 {
		t.Fatalf("command round trip: %v %v", res, err)
	}

	// Handshake telemetry opens a session; engine restarts queue a reconcile.
	// The permanent probe peer's (ADR-0039) handshakes and usage are left
	// out: they are no customer's and no foreign peer's.
	peerID := h.peerOn(nodeID)
	probeID := uuid.New()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address)
		VALUES ($1, $2, 'default', $3, $4, '10.90.0.254/32')`, probeID, nodeID, make([]byte, 32), make([]byte, 60)); err != nil {
		t.Fatal(err)
	}
	send := func(ev *agentv1.Event) {
		t.Helper()
		if err := stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: ev}}); err != nil {
			t.Fatal(err)
		}
	}
	send(&agentv1.Event{Event: &agentv1.Event_PeerHandshakes{PeerHandshakes: &agentv1.PeerHandshakes{Handshakes: []*agentv1.PeerHandshake{
		{PeerId: peerID.String(), LatestHandshake: timestamppb.Now(), RxBytes: 10, TxBytes: 20, CounterEpoch: "e1"},
		{PeerId: "not-a-uuid", LatestHandshake: timestamppb.Now()},
		{PeerId: probeID.String(), LatestHandshake: timestamppb.Now(), RxBytes: 1, TxBytes: 1, CounterEpoch: "e1"},
	}}}})
	send(&agentv1.Event{Event: &agentv1.Event_EngineRestarted{EngineRestarted: &agentv1.EngineRestarted{CounterEpoch: "e2"}}})
	send(&agentv1.Event{Event: &agentv1.Event_PeerUsage{PeerUsage: &agentv1.PeerUsage{Samples: []*agentv1.PeerUsageSample{
		{PeerId: peerID.String(), RxBytes: 1000, TxBytes: 2000, Epoch: 1, Sequence: 1, ObservedAt: timestamppb.Now()},
		{PeerId: "not-a-uuid", RxBytes: 5},
		{PeerId: probeID.String(), RxBytes: 7, TxBytes: 7, Epoch: 1, Sequence: 1, ObservedAt: timestamppb.Now()},
	}}}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		open, _ := sessions.List(h.ctx, h.pool, sessions.Filter{PeerID: peerID, OpenOnly: true})
		var jobs, usageBytes int
		_ = h.pool.QueryRow(h.ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'reason' = 'engine_restarted'`).Scan(&jobs)
		_ = h.pool.QueryRow(h.ctx, `SELECT COALESCE(sum(rx_bytes + tx_bytes), 0) FROM usage_ledger WHERE peer_id = $1`, peerID).Scan(&usageBytes)
		if len(open) == 1 && jobs == 1 && usageBytes == 3000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("events not applied: sessions=%d reconcile jobs=%d usage=%d", len(open), jobs, usageBytes)
		}
		time.Sleep(20 * time.Millisecond)
	}
	foreign := map[string]string{"reason": "foreign_peer"}
	if n := counterValue(t, h.reg, "routevpn_vpn_handshakes_ignored_total", foreign) +
		counterValue(t, h.reg, "routevpn_usage_samples_ignored_total", foreign); n != 0 {
		t.Fatalf("the probe peer's telemetry counted as a foreign peer's: %v", n)
	}

	// A second stream from the same node replaces the first.
	ctx2, cancel2 := context.WithCancel(h.ctx)
	defer cancel2()
	stream2, err := h.client(cert, nil).Connect(ctx2)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-agentErr:
		wantCode(t, err, codes.Aborted)
	case <-time.After(5 * time.Second):
		t.Fatal("the first stream was not replaced")
	}
	h.waitStream(nodeID, true)

	// Revoking the certificate closes the open stream at the next refresh.
	certs, _ := h.svc.AdminCertificates(h.ctx, h.boss, nodeID)
	if _, err := h.svc.RevokeCertificate(h.ctx, h.boss, nodeID, certs[0].ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for {
			if _, err := stream2.Recv(); err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case err := <-done:
		wantCode(t, err, codes.Unauthenticated)
	case <-time.After(5 * time.Second):
		t.Fatal("stream with a revoked certificate stayed open")
	}
	h.waitStream(nodeID, false)
	if v := counterValue(t, h.reg, "routevpn_nodegw_stream_messages_total", map[string]string{"type": "result"}); v < 1 {
		t.Fatalf("stream message metric: %v", v)
	}
}

func TestShutdownClosesStreams(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sg-1")
	stream, err := h.client(cert, nil).Connect(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	recv := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		recv <- err
	}()
	h.waitStream(nodeID, true)
	start := time.Now()
	h.stop() // cancel the gateway's Serve context
	select {
	case err := <-recv:
		if status.Code(err) != codes.Unavailable && !errors.Is(err, io.EOF) {
			t.Fatalf("stream end on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not close the stream")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("shutdown waited for the stream")
	}
}

func TestSupersededStreamIsClosed(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sg-1")
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	stream, err := h.client(cert, nil).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.waitStream(nodeID, true)
	// The Agent connected to another gateway meanwhile.
	if _, err := h.pool.Exec(h.ctx, `UPDATE vpn_node_status SET stream_gateway = 'gw-other', stream_seen_at = now() WHERE node_id = $1`,
		nodeID); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				errc <- err
				return
			}
		}
	}()
	select {
	case err := <-errc:
		wantCode(t, err, codes.Aborted)
	case <-time.After(5 * time.Second):
		t.Fatal("superseded stream still open")
	}
	// The other gateway's marker is left alone.
	var gw string
	if err := h.pool.QueryRow(h.ctx, `SELECT stream_gateway FROM vpn_node_status WHERE node_id = $1`, nodeID).Scan(&gw); err != nil || gw != "gw-other" {
		t.Fatalf("marker: %q %v", gw, err)
	}
}
