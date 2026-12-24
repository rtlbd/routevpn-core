package nodegw

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/usage"
)

// Revision sync on the Connect stream (sync.go) against a fake Agent that
// follows the peersync.v1 contract: it keeps a cursor and a desired set,
// stages snapshot chunks, answers every PeerSync with a SyncAck, reports
// engine apply results and sends sync_status first on every stream.

// syncEligible makes the node report peersync.v1 with the awg backend.
func (h *harness) syncEligible(nodeID uuid.UUID) {
	h.t.Helper()
	if _, err := h.pool.Exec(h.ctx, `UPDATE vpn_node_status SET capabilities = ARRAY['peers.v1', 'peersync.v1'], engine_backend = 'awg'
		WHERE node_id = $1`, nodeID); err != nil {
		h.t.Fatal(err)
	}
}

var peerHost atomic.Int32

// createPeer creates a peer of a fresh device on the node through
// provisioning.CreatePeer (state provisioning; a change row if the node
// syncs).
func (h *harness) createPeer(nodeID uuid.UUID) uuid.UUID {
	h.t.Helper()
	host := 10 + peerHost.Add(1)
	n := provisioning.NewPeer{NodeID: nodeID, Address: netip.MustParsePrefix(fmt.Sprintf("10.91.0.%d/32", host))}
	if err := h.pool.QueryRow(h.ctx, `INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.91.0.0/24')
		ON CONFLICT (node_id, engine_id, family) DO UPDATE SET cidr = EXCLUDED.cidr RETURNING id`, nodeID).Scan(&n.PoolID); err != nil {
		h.t.Fatal(err)
	}
	if err := h.pool.QueryRow(h.ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($1) || md5($1), 'hex') FROM d RETURNING id, device_id)
		SELECT d.user_id, d.id, k.id FROM d JOIN k ON k.device_id = d.id`, uuid.NewString()+"@example.com").
		Scan(&n.UserID, &n.DeviceID, &n.DeviceKeyID); err != nil {
		h.t.Fatal(err)
	}
	var id uuid.UUID
	if err := pgx.BeginFunc(h.ctx, h.pool, func(tx pgx.Tx) error {
		p, err := provisioning.CreatePeer(h.ctx, tx, n)
		if err == nil {
			id = p.ID
		}
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) revokePeer(id uuid.UUID, reason string) {
	h.t.Helper()
	if err := pgx.BeginFunc(h.ctx, h.pool, func(tx pgx.Tx) error {
		ok, err := provisioning.RequestRevoke(h.ctx, tx, id, reason)
		if err == nil && !ok {
			err = fmt.Errorf("peer %s not live", id)
		}
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) peerStatus(id uuid.UUID) string {
	h.t.Helper()
	var st string
	if err := h.pool.QueryRow(h.ctx, `SELECT status FROM vpn_peers WHERE id = $1`, id).Scan(&st); err != nil {
		h.t.Fatal(err)
	}
	return st
}

func (h *harness) syncRow(nodeID uuid.UUID) *provisioning.SyncRow {
	h.t.Helper()
	r, err := provisioning.GetSyncRow(h.ctx, h.pool, nodeID)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// legacyCommand queues a mailbox EnsurePeer for the node, as a job would.
func (h *harness) legacyCommand(nodeID uuid.UUID) uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	msg, err := proto.Marshal(&agentv1.ConnectResponse{CommandId: id.String(), Command: &agentv1.ConnectResponse_EnsurePeer{
		EnsurePeer: &agentv1.EnsurePeer{Peer: &agentv1.Peer{PeerId: uuid.NewString(), PublicKey: make([]byte, 32),
			AllowedIps: []string{"10.91.0.250/32"}, Generation: 1}}}})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO agent_commands (id, node_id, kind, message, status, expires_at)
		VALUES ($1, $2, 'ensure_peer', $3, 'pending', now() + interval '20 seconds')`, id, nodeID, msg); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) commandStatus(id uuid.UUID) string {
	h.t.Helper()
	var st string
	if err := h.pool.QueryRow(h.ctx, `SELECT status FROM agent_commands WHERE id = $1`, id).Scan(&st); err != nil {
		h.t.Fatal(err)
	}
	return st
}

// second starts another gateway (ID gwID) on the same database and returns
// a harness that dials it.
func (h *harness) second(gwID string) *harness {
	h.t.Helper()
	roots, _, err := loadTrust(h.pki.rootPEM)
	if err != nil {
		h.t.Fatal(err)
	}
	reg := prometheus.NewRegistry()
	sess, err := sessions.NewService(h.pool, reg)
	if err != nil {
		h.t.Fatal(err)
	}
	use, err := usage.NewService(h.pool, logger.Discard(), reg)
	if err != nil {
		h.t.Fatal(err)
	}
	g, _, err := New(Options{Addr: "127.0.0.1:0", CertFile: h.pki.certFile, KeyFile: h.pki.keyFile, ClientCAs: roots,
		Nodes: h.svc, Limiter: h.limiter, Log: logger.Discard(), Registerer: reg, Pool: h.pool, Sessions: sess, Usage: use, ID: gwID,
		SyncEnabled: true})
	if err != nil {
		h.t.Fatal(err)
	}
	g.hub.refreshEvery = 200 * time.Millisecond
	if h.mod != nil {
		h.mod(g)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Serve(ctx, 5*time.Second) }()
	h.t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			h.t.Errorf("serve %s: %v", gwID, err)
		}
	})
	h2 := *h
	h2.addr, h2.reg, h2.gw, h2.stop = g.Addr().String(), reg, g, cancel
	return &h2
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("not reached: %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func metric(h *harness, name string, labels map[string]string) float64 {
	h.t.Helper()
	return counterValue(h.t, h.reg, name, labels)
}

// fakeSyncAgent is the Agent side of peersync.v1, kept in memory across
// streams (as the real Agent keeps its store).
type fakeSyncAgent struct {
	t     *testing.T
	node  uuid.UUID
	store string

	sendMu sync.Mutex // one sender at a time on a stream

	mu          sync.Mutex
	stream      agentv1.AgentService_ConnectClient
	cursor      uint64
	peers       map[string]uint64 // the stored desired set
	tomb        map[string]uint64 // removes seen, by generation
	stageID     string
	stageTo     uint64
	stageCount  uint32
	stageChunks map[uint32]*agentv1.PeerSync
	committed   map[string]uint32
	modes       []string // every PeerSync received, by mode
	beginIDs    []string
	legacy      int
	hold        func(*agentv1.PeerSync) bool
	held        []*agentv1.ConnectResponse
	silent      bool // send no sync_status on connect (a pre-2B Agent)
	badDigest   bool
	// failNext: the next PeerSync is answered with this status and no
	// SyncAck (a store write that failed: INTERNAL).
	failNext agentv1.CommandStatus
	// busyEnd: this many SNAPSHOT_ENDs are answered UNAVAILABLE with the
	// chunks stored (the Agent runs its local engine reconcile).
	busyEnd int
	// lieDelta: every DELTA is answered without storing it, with a SyncAck
	// at its from_revision and this status (FAILED_PRECONDITION: "not my
	// cursor" at the cursor; OK: success without progress).
	lieDelta agentv1.CommandStatus
	// lieAhead: the lying SyncAck reports to_revision + 1 instead.
	lieAhead bool
	// lieChunks: SNAPSHOT_BEGIN is answered OK with no chunk stored and
	// every SNAPSHOT_CHUNK with this status and no chunk stored, without
	// storing anything.
	lieChunks agentv1.CommandStatus
	// lieEnd: every SNAPSHOT_END is answered OK with all chunks stored and
	// a cursor 1000 above the target, without committing.
	lieEnd bool
	// dropStaging: this many SNAPSHOT_ENDs find the staging dropped (the
	// Agent left sync meanwhile) and are answered FAILED_PRECONDITION.
	dropStaging int
}

func newFakeSyncAgent(t *testing.T, node uuid.UUID) *fakeSyncAgent {
	return &fakeSyncAgent{t: t, node: node, store: uuid.NewString(), peers: map[string]uint64{}, tomb: map[string]uint64{},
		committed: map[string]uint32{}}
}

// connect opens a stream, sends sync_status first (unless silent) and
// serves it until it ends; the returned channel gets the end's error.
func (f *fakeSyncAgent) connect(ctx context.Context, c agentv1.AgentServiceClient) (agentv1.AgentService_ConnectClient, <-chan error) {
	f.t.Helper()
	stream, err := c.Connect(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.stream = stream
	silent := f.silent
	f.mu.Unlock()
	if !silent {
		f.sendStatus(f.node.String())
	}
	done := make(chan error, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			if err != nil {
				done <- err
				return
			}
			f.handle(stream, msg)
		}
	}()
	return stream, done
}

// send sends the messages in order, with none of another sender's between
// them.
func (f *fakeSyncAgent) send(stream agentv1.AgentService_ConnectClient, msgs ...*agentv1.ConnectRequest) {
	f.sendMu.Lock()
	defer f.sendMu.Unlock()
	for _, msg := range msgs {
		_ = stream.Send(msg) // a closed stream ends the receive loop
	}
}

func (f *fakeSyncAgent) event(ev *agentv1.Event) {
	f.mu.Lock()
	stream := f.stream
	f.mu.Unlock()
	f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: ev}})
}

// digestLocked is the peersync.v1 desired-set digest: SHA-256 over the
// sorted lines "<peer_id> <generation>\n".
func (f *fakeSyncAgent) digestLocked() []byte {
	lines := make([]string, 0, len(f.peers))
	for id, gen := range f.peers {
		lines = append(lines, fmt.Sprintf("%s %d\n", id, gen))
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return h.Sum(nil)
}

func (f *fakeSyncAgent) statusLocked(nodeID string) *agentv1.SyncStatus {
	d := f.digestLocked()
	if f.badDigest {
		d[0] ^= 0xff
	}
	return &agentv1.SyncStatus{NodeId: nodeID, StoreId: f.store, DurableRevision: f.cursor, DesiredDigest: d,
		DesiredCount: uint32(len(f.peers))}
}

func (f *fakeSyncAgent) sendStatus(nodeID string) {
	f.mu.Lock()
	st := f.statusLocked(nodeID)
	f.mu.Unlock()
	f.event(&agentv1.Event{Event: &agentv1.Event_SyncStatus{SyncStatus: st}})
}

func (f *fakeSyncAgent) sendRequest(reason agentv1.SyncRequestReason) {
	f.event(&agentv1.Event{Event: &agentv1.Event_SyncRequest{SyncRequest: &agentv1.SyncRequest{Reason: reason}}})
}

func (f *fakeSyncAgent) handle(stream agentv1.AgentService_ConnectClient, msg *agentv1.ConnectResponse) {
	ps := msg.GetPeerSync()
	if ps == nil {
		f.mu.Lock()
		f.legacy++
		f.mu.Unlock()
		res := &agentv1.CommandResult{CommandId: msg.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
		if e := msg.GetEnsurePeer(); e != nil {
			res.Result = &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: e.GetPeer().GetGeneration()}}
		}
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: res}})
		return
	}
	f.mu.Lock()
	f.modes = append(f.modes, modeLabel(ps.GetMode()))
	if ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN {
		f.beginIDs = append(f.beginIDs, ps.GetSnapshotId())
	}
	if f.hold != nil && f.hold(ps) {
		f.held = append(f.held, msg)
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	f.answer(stream, msg)
}

// release answers the held messages on the current stream.
func (f *fakeSyncAgent) release() {
	f.mu.Lock()
	held, stream := f.held, f.stream
	f.held, f.hold = nil, nil
	f.mu.Unlock()
	for _, m := range held {
		f.answer(stream, m)
	}
}

func (f *fakeSyncAgent) contiguousLocked() uint32 {
	n := uint32(0)
	for f.stageChunks[n] != nil {
		n++
	}
	return n
}

// answer applies one PeerSync as the contract says and sends its result,
// then the engine apply results and (after a snapshot commit) a status.
func (f *fakeSyncAgent) answer(stream agentv1.AgentService_ConnectClient, msg *agentv1.ConnectResponse) {
	ps := msg.GetPeerSync()
	f.mu.Lock()
	if fail := f.failNext; fail != agentv1.CommandStatus_COMMAND_STATUS_UNSPECIFIED {
		f.failNext = agentv1.CommandStatus_COMMAND_STATUS_UNSPECIFIED
		f.mu.Unlock()
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: fail, Message: "store write failed\n\x00"}}})
		return
	}
	if lie := f.lieDelta; lie != agentv1.CommandStatus_COMMAND_STATUS_UNSPECIFIED && ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA {
		ack := &agentv1.SyncAck{NodeId: f.node.String(), DurableRevision: ps.GetFromRevision()}
		if f.lieAhead {
			ack.DurableRevision = ps.GetToRevision() + 1
		}
		f.mu.Unlock()
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: lie, Result: &agentv1.CommandResult_SyncAck{SyncAck: ack}}}})
		return
	}
	if lie := f.lieChunks; lie != agentv1.CommandStatus_COMMAND_STATUS_UNSPECIFIED &&
		(ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN || ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK) {
		if ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN {
			lie = agentv1.CommandStatus_COMMAND_STATUS_OK
		}
		ack := &agentv1.SyncAck{NodeId: f.node.String(), SnapshotId: ps.GetSnapshotId(), DurableRevision: f.cursor}
		f.mu.Unlock()
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: lie, Result: &agentv1.CommandResult_SyncAck{SyncAck: ack}}}})
		return
	}
	if ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END && f.lieEnd {
		ack := &agentv1.SyncAck{NodeId: f.node.String(), SnapshotId: ps.GetSnapshotId(), DurableRevision: ps.GetToRevision() + 1000,
			ChunksStored: ps.GetChunkCount()}
		f.mu.Unlock()
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK,
			Result: &agentv1.CommandResult_SyncAck{SyncAck: ack}}}})
		return
	}
	if ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END && f.dropStaging > 0 {
		f.dropStaging--
		f.stageID, f.stageChunks = "", nil
	}
	if ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END && f.busyEnd > 0 && f.stageID == ps.GetSnapshotId() {
		f.busyEnd--
		ack := &agentv1.SyncAck{NodeId: f.node.String(), SnapshotId: ps.GetSnapshotId(), DurableRevision: f.cursor,
			ChunksStored: f.contiguousLocked()}
		f.mu.Unlock()
		f.send(stream, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_UNAVAILABLE, Message: "engine reconcile running",
			Result: &agentv1.CommandResult_SyncAck{SyncAck: ack}}}})
		return
	}
	var results []*agentv1.PeerApplyResult
	upsert := func(id string, gen uint64) {
		if f.tomb[id] >= gen {
			return
		}
		f.peers[id] = gen
		results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true})
	}
	remove := func(id string, gen uint64) {
		if f.peers[id] <= gen {
			delete(f.peers, id)
		}
		f.tomb[id] = max(f.tomb[id], gen)
		results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true})
	}
	status := agentv1.CommandStatus_COMMAND_STATUS_OK
	ack := &agentv1.SyncAck{NodeId: f.node.String(), SnapshotId: ps.GetSnapshotId()}
	committed := false
	switch ps.GetMode() {
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA:
		switch {
		case ps.GetFromRevision() != f.cursor:
			status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
		case ps.GetToRevision() <= f.cursor:
		default:
			for _, p := range ps.GetUpsert() {
				upsert(p.GetPeerId(), p.GetGeneration())
			}
			for _, r := range ps.GetRemove() {
				remove(r.GetPeerId(), r.GetGeneration())
			}
			f.cursor = ps.GetToRevision()
		}
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY:
		for _, r := range ps.GetRemove() {
			remove(r.GetPeerId(), r.GetGeneration())
		}
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN, agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK,
		agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END:
		id := ps.GetSnapshotId()
		if n, ok := f.committed[id]; ok {
			ack.ChunksStored = n
			break
		}
		switch ps.GetMode() {
		case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN:
			if f.stageID != id {
				f.stageID, f.stageTo, f.stageCount, f.stageChunks = id, ps.GetToRevision(), ps.GetChunkCount(), map[uint32]*agentv1.PeerSync{}
			}
			ack.ChunksStored = f.contiguousLocked()
		case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK:
			if f.stageID != id {
				status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
				break
			}
			f.stageChunks[ps.GetChunkIndex()] = ps
			ack.ChunksStored = f.contiguousLocked()
		default:
			if f.stageID != id || f.contiguousLocked() < f.stageCount {
				status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
				if f.stageID == id {
					ack.ChunksStored = f.contiguousLocked()
				}
				break
			}
			old := f.peers
			f.peers = map[string]uint64{}
			for i := range f.stageCount {
				c := f.stageChunks[i]
				for _, p := range c.GetUpsert() {
					upsert(p.GetPeerId(), p.GetGeneration())
				}
				for _, r := range c.GetRemove() {
					remove(r.GetPeerId(), r.GetGeneration())
				}
			}
			for id, gen := range old {
				if _, ok := f.peers[id]; !ok {
					results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true})
				}
			}
			f.cursor = f.stageTo
			f.committed[id] = f.stageCount
			ack.ChunksStored = f.stageCount
			f.stageID, f.stageChunks = "", nil
			committed = true
		}
	default:
		status = agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT
		ack = nil
	}
	if ack != nil {
		ack.DurableRevision = f.cursor
	}
	var st *agentv1.SyncStatus
	if committed {
		st = f.statusLocked(f.node.String())
	}
	f.mu.Unlock()
	res := &agentv1.CommandResult{CommandId: msg.GetCommandId(), Status: status}
	if ack != nil {
		res.Result = &agentv1.CommandResult_SyncAck{SyncAck: ack}
	}
	// Sent as one: a test that saw the result must not get its own status in
	// before this older one.
	msgs := []*agentv1.ConnectRequest{{Body: &agentv1.ConnectRequest_Result{Result: res}}}
	if len(results) > 0 {
		msgs = append(msgs, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{Event: &agentv1.Event_PeerApply{
			PeerApply: &agentv1.PeerApplyStatus{NodeId: f.node.String(), Results: results}}}}})
	}
	if st != nil {
		msgs = append(msgs, &agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{Event: &agentv1.Event_SyncStatus{SyncStatus: st}}}})
	}
	f.send(stream, msgs...)
}

func (f *fakeSyncAgent) state() (cursor uint64, peers map[string]uint64, modes []string, legacy int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make(map[string]uint64, len(f.peers))
	for k, v := range f.peers {
		cp[k] = v
	}
	return f.cursor, cp, slices.Clone(f.modes), f.legacy
}

// inSync: the Agent's cursor is the node's desired revision and the Core
// recorded it as durable.
func (f *fakeSyncAgent) inSync(h *harness) bool {
	row := h.syncRow(f.node)
	cursor, _, _, _ := f.state()
	return row != nil && row.FullRequestedAt == nil && row.DesiredRevision >= 1 && row.DurableRevision == row.DesiredRevision &&
		cursor == uint64(row.DesiredRevision)
}

// TestSyncSnapshotDeltaAndResults: a node joins revision sync on its
// first sync_status, gets a snapshot, then deltas; engine apply results
// activate and revoke its peers; the digest check matches; mailbox peer
// commands are expired instead of sent.
func TestSyncSnapshotDeltaAndResults(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-1")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID) // before the join: in the snapshot

	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f := newFakeSyncAgent(t, nodeID)
	f.connect(ctx, h.client(cert, nil))

	eventually(t, "the first snapshot", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })
	if v := metric(h, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "joined"}); v != 1 {
		t.Fatalf("joined: %v", v)
	}
	if v := metric(h, "routevpn_nodegw_sync_snapshots_total", map[string]string{"reason": provisioning.SyncReasonCursorUnknown}); v != 1 {
		t.Fatalf("cursor_unknown snapshots: %v", v)
	}
	if row := h.syncRow(nodeID); row.LastFullReason == nil || *row.LastFullReason != provisioning.SyncReasonCursorUnknown ||
		row.SnapshotRevision != row.DesiredRevision {
		t.Fatalf("row after the snapshot: %+v", row)
	}

	// A new peer and a revocation go out as deltas; a delta the Agent
	// could not store (INTERNAL, no SyncAck) is sent again.
	f.mu.Lock()
	f.failNext = agentv1.CommandStatus_COMMAND_STATUS_INTERNAL
	f.mu.Unlock()
	b := h.createPeer(nodeID)
	eventually(t, "the new peer by delta", func() bool { return f.inSync(h) && h.peerStatus(b) == "active" })
	h.revokePeer(a, provisioning.RevokeIdle)
	eventually(t, "the revocation by delta", func() bool { return f.inSync(h) && h.peerStatus(a) == "revoked" })
	if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "unavailable"}); v != 1 {
		t.Fatalf("unavailable answers: %v", v)
	}
	_, peers, modes, _ := f.state()
	if _, ok := peers[a.String()]; ok || peers[b.String()] != 1 || len(peers) != 1 {
		t.Fatalf("agent set: %v", peers)
	}
	if !slices.Contains(modes, "delta") || metric(h, "routevpn_nodegw_sync_messages_total", map[string]string{"mode": "delta"}) < 2 {
		t.Fatalf("modes: %v", modes)
	}
	for outcome, want := range map[string]float64{"activated": 2, "revoked": 1} {
		if v := metric(h, "routevpn_nodegw_sync_results_total", map[string]string{"outcome": outcome}); v != want {
			t.Fatalf("results %s: %v", outcome, v)
		}
	}

	// The periodic cursor report: the digests match.
	f.sendStatus(nodeID.String())
	eventually(t, "a digest match", func() bool {
		return metric(h, "routevpn_nodegw_sync_digest_checks_total", map[string]string{"outcome": "match"}) >= 1
	})

	// A mailbox peer command for a sync node is expired, never sent.
	cmd := h.legacyCommand(nodeID)
	eventually(t, "the legacy command expired", func() bool { return h.commandStatus(cmd) == "expired" })
	if _, _, _, legacy := f.state(); legacy != 0 {
		t.Fatalf("legacy commands reached the Agent: %d", legacy)
	}
	if v := counterValue(t, h.reg, "routevpn_nodegw_sync_legacy_commands_dropped_total", nil); v != 1 {
		t.Fatalf("legacy dropped: %v", v)
	}

	// Results resent on a new stream change nothing (idempotent).
	before := metric(h, "routevpn_nodegw_sync_results_total", map[string]string{"outcome": "revoked"})
	f.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: nodeID.String(),
		Results: []*agentv1.PeerApplyResult{{PeerId: a.String(), Generation: 2, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true}}}}})
	eventually(t, "a stale result dropped", func() bool {
		return metric(h, "routevpn_nodegw_sync_results_dropped_total", map[string]string{"reason": "stale"}) >= 1
	})
	if metric(h, "routevpn_nodegw_sync_results_total", map[string]string{"outcome": "revoked"}) != before {
		t.Fatal("a repeated result counted again")
	}
}

// TestSyncRemoveOnlyDuringSnapshot: an enforcement removal sealed while a
// snapshot is on the way goes out as REMOVE_ONLY before the snapshot ends.
func TestSyncRemoveOnlyDuringSnapshot(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-2")
	h.syncEligible(nodeID)
	c := h.createPeer(nodeID)
	d := h.createPeer(nodeID)

	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f := newFakeSyncAgent(t, nodeID)
	f.hold = func(ps *agentv1.PeerSync) bool {
		return ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN
	}
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the held SNAPSHOT_BEGIN", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.held) == 1
	})
	h.revokePeer(c, provisioning.ReasonDeviceRevoked)
	f.release()

	eventually(t, "the snapshot and the removal", func() bool {
		return f.inSync(h) && h.peerStatus(c) == "revoked" && h.peerStatus(d) == "active"
	})
	_, peers, modes, _ := f.state()
	begin, removeOnly, end := slices.Index(modes, "snapshot_begin"), slices.Index(modes, "remove_only"), slices.Index(modes, "snapshot_end")
	if begin < 0 || removeOnly < begin || end < removeOnly {
		t.Fatalf("modes: %v", modes)
	}
	if _, ok := peers[c.String()]; ok || len(peers) != 1 {
		t.Fatalf("agent set: %v", peers)
	}
}

// TestSyncTakeover: the Agent moves to another gateway while a snapshot is
// staged; the new gateway resumes the same snapshot ID from the chunks the
// Agent stored, and the old gateway's stream is closed.
func TestSyncTakeover(t *testing.T) {
	// The new gateway resumes the transfer at once (no build limit here;
	// TestSyncSnapshotBuildLimit covers it).
	h := startGatewayWith(t, noBuildLimit)
	nodeID, cert := h.enrolled("sy-3")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)

	ctx1, cancel1 := context.WithCancel(h.ctx)
	defer cancel1()
	f := newFakeSyncAgent(t, nodeID)
	f.hold = func(ps *agentv1.PeerSync) bool {
		return ps.GetMode() == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END
	}
	_, done1 := f.connect(ctx1, h.client(cert, nil))
	eventually(t, "the held SNAPSHOT_END", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.held) == 1
	})
	f.mu.Lock()
	first := f.beginIDs[0]
	f.held, f.hold, f.modes = nil, nil, nil // never answered on the old stream
	f.mu.Unlock()

	h2 := h.second("gw-test-2")
	ctx2, cancel2 := context.WithCancel(h.ctx)
	defer cancel2()
	f.connect(ctx2, h2.client(cert, nil))
	select {
	case err := <-done1:
		wantCode(t, err, codes.Aborted)
	case <-time.After(10 * time.Second):
		t.Fatal("the old gateway kept the stream")
	}
	eventually(t, "the snapshot on the new gateway", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })
	f.mu.Lock()
	ids, modes := slices.Clone(f.beginIDs), slices.Clone(f.modes)
	f.mu.Unlock()
	if len(ids) != 2 || ids[1] != first {
		t.Fatalf("snapshot IDs: %v", ids)
	}
	if !slices.Equal(modes, []string{"snapshot_begin", "snapshot_end"}) {
		t.Fatalf("the new gateway sent %v (stored chunks are not sent again)", modes)
	}
	if v := metric(h2, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "resumed"}); v != 1 {
		t.Fatalf("resumed: %v", v)
	}
	// The old gateway may write nothing for the node any more.
	if err := provisioning.MarkSent(h.ctx, h.pool, "gw-test", nodeID, 1); err == nil {
		t.Fatal("the old gateway still writes")
	}
}

// noBuildLimit lifts the per-node snapshot build limit.
func noBuildLimit(g *Gateway) { g.hub.snapshotEvery = 0 }

// TestSyncResumeDecisions: a digest mismatch, an Agent's snapshot request
// (rate-limited), a changed store and a cursor above the desired revision
// each lead to a snapshot; a cursor report for another node is a contract
// violation and leads to none.
func TestSyncResumeDecisions(t *testing.T) {
	h := startGatewayWith(t, noBuildLimit)
	nodeID, cert := h.enrolled("sy-4")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f := newFakeSyncAgent(t, nodeID)
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })

	snapshots := func(reason string) float64 {
		return metric(h, "routevpn_nodegw_sync_snapshots_total", map[string]string{"reason": reason})
	}
	done := func(reason string) func() bool {
		return func() bool {
			row := h.syncRow(nodeID)
			return f.inSync(h) && row.LastFullReason != nil && *row.LastFullReason == reason
		}
	}

	// Digest mismatch, in this one report only: the status after the
	// repair's commit must match, or it counts a second mismatch.
	f.mu.Lock()
	f.badDigest = true
	f.mu.Unlock()
	f.sendStatus(nodeID.String())
	f.mu.Lock()
	f.badDigest = false
	f.mu.Unlock()
	eventually(t, "a digest mismatch", func() bool {
		return metric(h, "routevpn_nodegw_sync_digest_checks_total", map[string]string{"outcome": "mismatch"}) == 1
	})
	eventually(t, "the digest_mismatch snapshot", done(provisioning.SyncReasonDigestMismatch))
	if v := snapshots(provisioning.SyncReasonDigestMismatch); v != 1 {
		t.Fatalf("digest_mismatch snapshots: %v", v)
	}

	// The Agent's request, then a second one within the interval.
	f.sendRequest(agentv1.SyncRequestReason_SYNC_REQUEST_REASON_STORE_CORRUPT)
	eventually(t, "the agent_request snapshot", done(provisioning.SyncReasonAgentRequest))
	f.sendRequest(agentv1.SyncRequestReason_SYNC_REQUEST_REASON_STORE_CORRUPT)
	eventually(t, "the second request rate-limited", func() bool {
		return metric(h, "routevpn_nodegw_sync_requests_total", map[string]string{"outcome": "rate_limited"}) == 1
	})
	if v := metric(h, "routevpn_nodegw_sync_requests_total", map[string]string{"outcome": "accepted"}); v != 1 {
		t.Fatalf("accepted requests: %v", v)
	}

	// A store restored or recreated under a new store_id: cursor_regressed.
	f.mu.Lock()
	f.store = uuid.NewString()
	f.mu.Unlock()
	f.sendStatus(nodeID.String())
	eventually(t, "the cursor_regressed snapshot", done(provisioning.SyncReasonCursorRegressed))
	if row := h.syncRow(nodeID); row.StoreID == nil || row.StoreID.String() != f.store {
		t.Fatalf("store_id not adopted: %+v", row.StoreID)
	}

	// A cursor above the desired revision (the Core restored from a
	// backup): node_mismatch.
	f.mu.Lock()
	f.cursor += 5
	f.mu.Unlock()
	f.sendStatus(nodeID.String())
	eventually(t, "the node_mismatch snapshot", done(provisioning.SyncReasonNodeMismatch))
	if v := metric(h, "routevpn_nodegw_sync_resume_total", map[string]string{"decision": provisioning.SyncReasonNodeMismatch}); v != 1 {
		t.Fatalf("node_mismatch decisions: %v", v)
	}
	if _, peers, _, _ := f.state(); peers[a.String()] != 1 || len(peers) != 1 {
		t.Fatalf("agent set: %v", peers)
	}

	// A cursor report for another node: a contract violation, counted;
	// no resume decision, no snapshot, nothing recorded.
	before := h.syncRow(nodeID)
	f.sendStatus(uuid.NewString())
	eventually(t, "the violation counted", func() bool {
		return metric(h, "routevpn_nodegw_sync_violations_total", map[string]string{"message": "sync_status"}) == 1
	})
	time.Sleep(300 * time.Millisecond)
	after := h.syncRow(nodeID)
	if metric(h, "routevpn_nodegw_sync_resume_total", map[string]string{"decision": provisioning.SyncReasonNodeMismatch}) != 1 ||
		after.FullRequestedAt != nil || after.LastFullAt == nil || !after.LastFullAt.Equal(*before.LastFullAt) {
		t.Fatalf("a foreign report had an effect: %+v", after)
	}
}

// TestSyncMembership: a node without peersync.v1 stays on the mailbox
// path even if its Agent sends sync_status; a sync node whose Agent sends
// none leaves revision sync and is reconciled by the mailbox.
func TestSyncMembership(t *testing.T) {
	h := startGateway(t)

	// Not eligible: no row, commands flow as before.
	legacyNode, legacyCert := h.enrolled("sy-5")
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f := newFakeSyncAgent(t, legacyNode)
	f.connect(ctx, h.client(legacyCert, nil))
	h.waitStream(legacyNode, true)
	time.Sleep(1500 * time.Millisecond) // two join attempts
	if h.syncRow(legacyNode) != nil {
		t.Fatal("an ineligible node joined")
	}
	cmd := h.legacyCommand(legacyNode)
	eventually(t, "the mailbox command completed", func() bool { return h.commandStatus(cmd) == "completed" })
	if _, _, modes, legacy := f.state(); legacy != 1 || len(modes) != 0 {
		t.Fatalf("legacy %d, sync %v", legacy, modes)
	}

	// A sync node whose Agent no longer syncs (a downgrade): it leaves.
	node, cert := h.enrolled("sy-6")
	h.syncEligible(node)
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision) VALUES ($1, 1)`, node); err != nil {
		t.Fatal(err)
	}
	g := newFakeSyncAgent(t, node)
	g.silent = true
	g.connect(ctx, h.client(cert, nil))
	eventually(t, "the node left revision sync", func() bool {
		return h.syncRow(node) == nil && metric(h, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "left"}) == 1
	})
	cmd = h.legacyCommand(node)
	eventually(t, "the mailbox command completed", func() bool { return h.commandStatus(cmd) == "completed" })
	var jobs int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'node_id' = $1`,
		node.String()).Scan(&jobs); err != nil || jobs == 0 {
		t.Fatalf("reconcile jobs: %d %v", jobs, err)
	}
}

func modeCount(modes []string, mode string) int {
	n := 0
	for _, m := range modes {
		if m == mode {
			n++
		}
	}
	return n
}

// TestSyncContactDelta: a stream that resumes by delta with nothing to send
// gets one empty DELTA at the cursor (the Agent's first sync contact); its
// ack moves nothing.
func TestSyncContactDelta(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-7")
	h.syncEligible(nodeID)
	h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx1, cancel1 := context.WithCancel(h.ctx)
	f.connect(ctx1, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) })
	cancel1()
	h.waitStream(nodeID, false)
	before := h.syncRow(nodeID)
	f.mu.Lock()
	f.modes = nil
	f.mu.Unlock()

	ctx2, cancel2 := context.WithCancel(h.ctx)
	defer cancel2()
	f.connect(ctx2, h.client(cert, nil))
	eventually(t, "the contact delta answered", func() bool {
		return metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "ok"}) >= 1 &&
			metric(h, "routevpn_nodegw_sync_resume_total", map[string]string{"decision": provisioning.ResumeDelta}) == 1
	})
	time.Sleep(300 * time.Millisecond)
	cursor, _, modes, _ := f.state()
	if !slices.Equal(modes, []string{"delta"}) || cursor != uint64(before.DesiredRevision) {
		t.Fatalf("modes %v, cursor %d", modes, cursor)
	}
	if after := h.syncRow(nodeID); after.DurableRevision != before.DurableRevision || after.DesiredRevision != before.DesiredRevision {
		t.Fatalf("the contact delta moved the cursor: %+v -> %+v", before, after)
	}
}

// TestSyncSnapshotEndBusy: SNAPSHOT_END answered UNAVAILABLE (the Agent
// runs its local engine reconcile) is transient: after a backoff the
// gateway sends SNAPSHOT_BEGIN of the same snapshot again, then END.
func TestSyncSnapshotEndBusy(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-8")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	f.busyEnd = 1
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the snapshot after the busy answer", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })
	f.mu.Lock()
	ids, modes := slices.Clone(f.beginIDs), slices.Clone(f.modes)
	f.mu.Unlock()
	if len(ids) != 2 || ids[0] != ids[1] || modeCount(modes, "snapshot_end") != 2 || modeCount(modes, "snapshot_chunk") != 1 {
		t.Fatalf("snapshot IDs %v, modes %v", ids, modes)
	}
	for _, outcome := range []string{"invalid", "invalid_argument"} {
		if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": outcome}); v != 0 {
			t.Fatalf("%s answers: %v", outcome, v)
		}
	}
	if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "unavailable"}); v != 1 {
		t.Fatalf("unavailable answers: %v", v)
	}
}

// TestSyncDisabled: with NODE_SYNC_ENABLED off no node joins, even one that
// sends sync_status and reports peersync.v1 with awg, and a node that has a
// sync row is moved back to the mailbox path on its stream (the rollback);
// engine apply results from it change nothing.
func TestSyncDisabled(t *testing.T) {
	h := startGatewayWith(t, func(g *Gateway) { g.hub.syncEnabled = false })
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()

	node, cert := h.enrolled("sy-9")
	h.syncEligible(node)
	p := h.createPeer(node)
	f := newFakeSyncAgent(t, node)
	f.connect(ctx, h.client(cert, nil))
	h.waitStream(node, true)
	time.Sleep(1500 * time.Millisecond)
	if h.syncRow(node) != nil {
		t.Fatal("a node joined with revision sync disabled")
	}
	cmd := h.legacyCommand(node)
	eventually(t, "the mailbox command completed", func() bool { return h.commandStatus(cmd) == "completed" })
	if _, _, modes, legacy := f.state(); legacy != 1 || len(modes) != 0 {
		t.Fatalf("legacy %d, sync %v", legacy, modes)
	}
	f.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: node.String(),
		Results: []*agentv1.PeerApplyResult{{PeerId: p.String(), Generation: 1, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true}}}}})
	eventually(t, "the result dropped", func() bool {
		return metric(h, "routevpn_nodegw_sync_results_dropped_total", map[string]string{"reason": provisioning.DropNotSyncNode}) == 1
	})
	if h.peerStatus(p) != "provisioning" {
		t.Fatal("a result of a node on the mailbox path changed its peer")
	}

	// A node that synced: it leaves on its next stream, at once, and is
	// reconciled by the mailbox.
	synced, scert := h.enrolled("sy-10")
	h.syncEligible(synced)
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision) VALUES ($1, 1)`, synced); err != nil {
		t.Fatal(err)
	}
	g := newFakeSyncAgent(t, synced)
	g.connect(ctx, h.client(scert, nil))
	eventually(t, "the node left revision sync", func() bool {
		return h.syncRow(synced) == nil && metric(h, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "left"}) == 1
	})
	var jobs int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'node_id' = $1`,
		synced.String()).Scan(&jobs); err != nil || jobs == 0 {
		t.Fatalf("reconcile jobs: %d %v", jobs, err)
	}
	cmd = h.legacyCommand(synced)
	eventually(t, "the mailbox command completed", func() bool { return h.commandStatus(cmd) == "completed" })
	if v := metric(h, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "joined"}); v != 0 {
		t.Fatalf("joined: %v", v)
	}
}

// TestSyncSnapshotBuildLimit: an Agent that keeps changing its store_id
// (each report a cursor_regressed snapshot) while the desired revision
// moves gets few snapshot reads: one per node and minute, in the database.
func TestSyncSnapshotBuildLimit(t *testing.T) {
	h := startGateway(t) // the production limit
	nodeID, cert := h.enrolled("sy-11")
	h.syncEligible(nodeID)
	h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) })

	for range 20 {
		h.createPeer(nodeID) // a new desired revision: no resend of the last read
		f.mu.Lock()
		f.store = uuid.NewString()
		f.mu.Unlock()
		f.sendStatus(nodeID.String())
		time.Sleep(50 * time.Millisecond)
	}
	eventually(t, "a build held back", func() bool {
		return metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "rate_limited"}) >= 1
	})
	time.Sleep(time.Second)
	if v := metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "built"}); v > 2 {
		t.Fatalf("snapshot builds: %v", v)
	}
	if row := h.syncRow(nodeID); row.FullRequestedAt == nil || row.FullRequestedReason == nil ||
		*row.FullRequestedReason != provisioning.SyncReasonCursorRegressed {
		t.Fatalf("the snapshot should wait, requested: %+v", row)
	}
}

// TestSyncApplyFailureResend: engine apply results that cannot be
// recorded end the stream (UNAVAILABLE); the Agent reconnects, sends them
// again, and the peer still reaches revoked.
func TestSyncApplyFailureResend(t *testing.T) {
	var fails atomic.Int32
	h := startGatewayWith(t, func(g *Gateway) {
		g.hub.applyResults = func(ctx context.Context, pool *pgxpool.Pool, gw string, node uuid.UUID,
			st *agentv1.PeerApplyStatus) (provisioning.ApplyOutcome, error) {
			for _, r := range st.GetResults() {
				if r.GetOp() == agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE && fails.Add(1) == 1 {
					return provisioning.ApplyOutcome{}, errors.New("injected database failure")
				}
			}
			return provisioning.ApplyResults(ctx, pool, gw, node, st)
		}
	})
	nodeID, cert := h.enrolled("sy-12")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx1, cancel1 := context.WithCancel(h.ctx)
	defer cancel1()
	_, done1 := f.connect(ctx1, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })

	h.revokePeer(a, provisioning.ReasonAccountSuspended)
	select {
	case err := <-done1:
		wantCode(t, err, codes.Unavailable)
	case <-time.After(15 * time.Second):
		t.Fatal("the stream was not ended after the failed results")
	}
	if h.peerStatus(a) != "revoking" {
		t.Fatalf("status after the failure: %s", h.peerStatus(a))
	}
	if v := counterValue(t, h.reg, "routevpn_nodegw_sync_apply_failures_total", nil); v != 1 {
		t.Fatalf("apply failures: %v", v)
	}
	// The Agent reconnects and sends its unconfirmed result again.
	ctx2, cancel2 := context.WithCancel(h.ctx)
	defer cancel2()
	f.connect(ctx2, h.client(cert, nil))
	f.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: nodeID.String(),
		Results: []*agentv1.PeerApplyResult{{PeerId: a.String(), Generation: 2, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true}}}}})
	eventually(t, "revoked after the resend", func() bool { return h.peerStatus(a) == "revoked" })
}

// TestSyncEventLimits: peer_apply is limited in results: the legitimate
// resend of a full 65,536-peer node after a reconnect passes, a flood of
// results beyond it is cut (dropped, counted), and a reconnect does not
// refill the node's buckets; a flood of sync_request events is cut too.
func TestSyncEventLimits(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-13")
	h.syncEligible(nodeID)
	h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) })

	// 66 events of 1000 results (the Agent's resend of a node with 65,536
	// peers after a reconnect): none dropped.
	results := make([]*agentv1.PeerApplyResult, 1000)
	for i := range results {
		results[i] = &agentv1.PeerApplyResult{PeerId: uuid.NewString(), Generation: 1, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true}
	}
	for range 66 {
		f.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: nodeID.String(), Results: results}}})
	}
	eventually(t, "the resent results handled", func() bool {
		return metric(h, "routevpn_nodegw_sync_results_dropped_total", map[string]string{"reason": provisioning.DropForeignPeer}) == 66000
	})
	if v := metric(h, "routevpn_nodegw_sync_events_dropped_total", map[string]string{"event": "peer_apply"}); v != 0 {
		t.Fatalf("legitimate peer_apply dropped: %v", v)
	}
	// A flood right after it (another node's results: refused without a
	// database read once admitted) is cut by the result budget.
	flood := func(n int) {
		for range n {
			f.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: uuid.NewString(), Results: results}}})
		}
	}
	waitHandled := func(want float64) {
		t.Helper()
		eventually(t, "the flood handled", func() bool {
			return metric(h, "routevpn_nodegw_sync_events_dropped_total", map[string]string{"event": "peer_apply"})+
				metric(h, "routevpn_nodegw_sync_results_dropped_total", map[string]string{"reason": "foreign_node"})/1000 == want
		})
	}
	flood(100)
	waitHandled(100)
	cut := metric(h, "routevpn_nodegw_sync_events_dropped_total", map[string]string{"event": "peer_apply"})
	if cut < 30 {
		t.Fatalf("a flood of 100,000 results after a full resend: %v of 100 events dropped", cut)
	}
	// A new stream does not refill the node's buckets.
	cancel()
	h.waitStream(nodeID, false)
	ctx2, cancel2 := context.WithCancel(h.ctx)
	defer cancel2()
	f.connect(ctx2, h.client(cert, nil))
	h.waitStream(nodeID, true)
	flood(60)
	waitHandled(160)
	again := metric(h, "routevpn_nodegw_sync_events_dropped_total", map[string]string{"event": "peer_apply"}) - cut
	t.Logf("flood events dropped: %v of 100, then %v of 60 after a reconnect", cut, again)
	if again < 20 {
		t.Fatalf("after a reconnect, %v of 60 flood events dropped", again)
	}

	for range 50 {
		f.sendRequest(agentv1.SyncRequestReason_SYNC_REQUEST_REASON_SNAPSHOT_INVALID)
	}
	eventually(t, "requests over the limit dropped", func() bool {
		return metric(h, "routevpn_nodegw_sync_events_dropped_total", map[string]string{"event": "sync_request"}) >= 40
	})
	if v := metric(h, "routevpn_nodegw_sync_requests_total", map[string]string{"outcome": "accepted"}) +
		metric(h, "routevpn_nodegw_sync_requests_total", map[string]string{"outcome": "rate_limited"}); v > 10 {
		t.Fatalf("requests served: %v", v)
	}
}

// TestSyncRefusedJoinKeepsMailbox: a node that sends sync_status but is not
// eligible never has its mailbox peer commands held back: RevokePeer
// commands reach its Agent at once while it keeps reporting.
func TestSyncRefusedJoinKeepsMailbox(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-14") // peers.v1 only
	f := newFakeSyncAgent(t, nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	h.waitStream(nodeID, true)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				f.sendStatus(nodeID.String())
			}
		}
	}()
	defer func() { close(stop); wg.Wait() }()
	m := provisioning.NewMailbox(h.pool)
	for i := range 5 {
		start := time.Now()
		res, err := m.Execute(h.ctx, nodeID, provisioning.CommandRevokePeer, &agentv1.ConnectResponse{
			Command: &agentv1.ConnectResponse_RevokePeer{RevokePeer: &agentv1.RevokePeer{PeerId: uuid.NewString(), Generation: 2}}})
		if err != nil || res.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK {
			t.Fatalf("command %d: %v %v", i, res, err)
		}
		if el := time.Since(start); el > 3*time.Second {
			t.Fatalf("command %d took %v", i, el)
		}
	}
	if v := counterValue(t, h.reg, "routevpn_nodegw_sync_legacy_commands_dropped_total", nil); v != 0 {
		t.Fatalf("commands held back: %v", v)
	}
	if h.syncRow(nodeID) != nil {
		t.Fatal("an ineligible node joined")
	}
}

// TestSyncLyingDeltaAcks: an Agent that answers every DELTA at the Core's
// cursor, either "not my cursor" (FAILED_PRECONDITION) or OK without
// progress, breaks the contract; the gateway backs off a minute instead of
// resuming and resending at round-trip speed. One that answers OK with a
// cursor beyond the delta (and beyond the desired revision) makes the
// gateway decide again after a backoff: a node_mismatch snapshot, held by
// the build limit.
func TestSyncLyingDeltaAcks(t *testing.T) {
	for i, tc := range []struct {
		lie     agentv1.CommandStatus
		ahead   bool
		invalid bool
	}{
		{agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION, false, true},
		{agentv1.CommandStatus_COMMAND_STATUS_OK, false, true},
		{agentv1.CommandStatus_COMMAND_STATUS_OK, true, false},
	} {
		lie := tc.lie
		t.Run(fmt.Sprintf("%s/ahead=%v", lie, tc.ahead), func(t *testing.T) {
			h := startGateway(t)
			nodeID, cert := h.enrolled(fmt.Sprintf("sy-lie-%d", i))
			h.syncEligible(nodeID)
			h.createPeer(nodeID)
			f := newFakeSyncAgent(t, nodeID)
			ctx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			f.connect(ctx, h.client(cert, nil))
			eventually(t, "the first snapshot", func() bool { return f.inSync(h) })
			before := h.syncRow(nodeID)
			f.mu.Lock()
			f.modes = nil
			f.lieDelta = lie
			f.lieAhead = tc.ahead
			f.mu.Unlock()
			h.createPeer(nodeID) // a new revision: one DELTA
			eventually(t, "the DELTA", func() bool {
				_, _, modes, _ := f.state()
				return modeCount(modes, "delta") >= 1
			})
			time.Sleep(3 * time.Second)
			_, _, modes, _ := f.state()
			// Unthrottled, this loop sends thousands of DELTAs in 3 s; a
			// minute's backoff allows one (and a contact never comes first).
			if len(modes) > 2 || modeCount(modes, "delta") < 1 {
				t.Fatalf("%d PeerSyncs in 3 s after a lying answer", len(modes))
			}
			if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "invalid"}); (v >= 1) != tc.invalid {
				t.Fatalf("invalid answers: %v", v)
			}
			if after := h.syncRow(nodeID); after.DurableRevision != before.DurableRevision {
				t.Fatalf("a lying answer moved the cursor: %d -> %d", before.DurableRevision, after.DurableRevision)
			}
		})
	}
}

// TestSyncStateFailureEndsStream: when the node's sync membership cannot
// be read at stream open, or a leave fails, the stream ends UNAVAILABLE
// (nothing would retry it on that stream); the next stream reads and leaves
// again.
func TestSyncStateFailureEndsStream(t *testing.T) {
	ended := func(t *testing.T, done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			wantCode(t, err, codes.Unavailable)
		case <-time.After(10 * time.Second):
			t.Fatal("the stream did not end")
		}
	}
	t.Run("read", func(t *testing.T) {
		var fails atomic.Int32
		fails.Store(1)
		h := startGatewayWith(t, func(g *Gateway) {
			g.hub.nodeSyncs = func(ctx context.Context, db database.DBTX, node uuid.UUID) (bool, error) {
				if fails.Add(-1) >= 0 {
					return false, errors.New("injected")
				}
				return provisioning.NodeSyncs(ctx, db, node)
			}
		})
		node, cert := h.enrolled("sy-st-1")
		h.syncEligible(node)
		h.createPeer(node)
		f := newFakeSyncAgent(t, node)
		ctx1, cancel1 := context.WithCancel(h.ctx)
		defer cancel1()
		_, done := f.connect(ctx1, h.client(cert, nil))
		ended(t, done)
		if h.syncRow(node) != nil {
			t.Fatal("a node joined although its sync state was unknown")
		}
		if v := metric(h, "routevpn_nodegw_sync_state_failures_total", nil); v != 1 {
			t.Fatalf("state failures: %v", v)
		}
		h.waitStream(node, false)
		ctx2, cancel2 := context.WithCancel(h.ctx)
		defer cancel2()
		f.connect(ctx2, h.client(cert, nil))
		eventually(t, "the next stream syncs", func() bool { return f.inSync(h) })
	})
	t.Run("leave", func(t *testing.T) {
		var fails atomic.Int32
		fails.Store(1)
		h := startGatewayWith(t, func(g *Gateway) {
			g.hub.syncEnabled = false
			g.hub.leaveSync = func(ctx context.Context, pool *pgxpool.Pool, gw string, node uuid.UUID) (bool, error) {
				if fails.Add(-1) >= 0 {
					return false, errors.New("injected")
				}
				return provisioning.LeaveSync(ctx, pool, gw, node)
			}
		})
		node, cert := h.enrolled("sy-st-2")
		h.syncEligible(node)
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision) VALUES ($1, 1)`, node); err != nil {
			t.Fatal(err)
		}
		f := newFakeSyncAgent(t, node)
		ctx1, cancel1 := context.WithCancel(h.ctx)
		defer cancel1()
		_, done := f.connect(ctx1, h.client(cert, nil))
		ended(t, done)
		if h.syncRow(node) == nil {
			t.Fatal("the injected failure left anyway")
		}
		h.waitStream(node, false)
		ctx2, cancel2 := context.WithCancel(h.ctx)
		defer cancel2()
		f.connect(ctx2, h.client(cert, nil))
		eventually(t, "the next stream left", func() bool { return h.syncRow(node) == nil })
	})
}

// TestSyncLeaveRejoinKeepsBuildLimit: a node whose streams alternate with
// and without sync_status leaves and joins again each time; the new sync
// row does not bring a new unlimited snapshot (the limit is kept on the
// node status row), and the leaves queue debounced reconciliations.
func TestSyncLeaveRejoinKeepsBuildLimit(t *testing.T) {
	h := startGateway(t) // the production limit
	nodeID, cert := h.enrolled("sy-rejoin")
	h.syncEligible(nodeID)
	h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	stream := func(silent bool) context.CancelFunc {
		f.mu.Lock()
		f.silent = silent
		f.mu.Unlock()
		ctx, cancel := context.WithCancel(h.ctx)
		f.connect(ctx, h.client(cert, nil))
		return cancel
	}
	cancel := stream(false)
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) })
	for i := range 2 {
		cancel()
		h.waitStream(nodeID, false)
		cancel = stream(true)
		eventually(t, "the node left", func() bool {
			return h.syncRow(nodeID) == nil &&
				metric(h, "routevpn_nodegw_sync_membership_total", map[string]string{"event": "left"}) == float64(i+1)
		})
		cancel()
		h.waitStream(nodeID, false)
		cancel = stream(false)
		eventually(t, "the node joined again, its snapshot held back", func() bool {
			return metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "rate_limited"}) >= float64(i+1)
		})
	}
	defer cancel()
	if v := metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "built"}); v != 1 {
		t.Fatalf("snapshot builds in two leave/join cycles: %v", v)
	}
	if row := h.syncRow(nodeID); row == nil || row.FullRequestedAt == nil {
		t.Fatalf("the rejoined node's snapshot should wait: %+v", row)
	}
	// Both leaves fell into at most two debounce windows, and every
	// reconciliation they queued runs at the end of its window.
	var jobs, immediate int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*), count(*) FILTER (WHERE run_at <= created_at)
		FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'node_id' = $1`, nodeID.String()).Scan(&jobs, &immediate); err != nil {
		t.Fatal(err)
	}
	if jobs == 0 || immediate != 0 {
		t.Fatalf("reconcile jobs %d, %d not debounced", jobs, immediate)
	}
}

// TestSyncRemoveOnlyWhileSnapshotHeld: while a snapshot waits for the
// per-node build limit and the Agent's cursor is unusable (a restored
// store), an enforcement removal still goes out at once, as REMOVE_ONLY,
// and the node's result revokes the peer before the snapshot.
func TestSyncRemoveOnlyWhileSnapshotHeld(t *testing.T) {
	h := startGateway(t) // the production limit
	nodeID, cert := h.enrolled("sy-held")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	b := h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })

	// The Agent restored an old store: a new store identity at cursor 1
	// (and a new desired revision, so the last snapshot read is not simply
	// sent again).
	h.createPeer(nodeID)
	f.mu.Lock()
	f.store = uuid.NewString()
	f.cursor = 1
	f.modes = nil
	f.mu.Unlock()
	f.sendStatus(nodeID.String())
	eventually(t, "the snapshot held back", func() bool {
		return metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "rate_limited"}) >= 1
	})
	h.revokePeer(a, provisioning.ReasonDeviceRevoked)
	eventually(t, "the removal confirmed while the snapshot waits", func() bool { return h.peerStatus(a) == "revoked" })
	_, peers, modes, _ := f.state()
	if modeCount(modes, "remove_only") < 1 || modeCount(modes, "snapshot_begin") != 0 || modeCount(modes, "delta") != 0 {
		t.Fatalf("modes while the snapshot waits: %v", modes)
	}
	if _, ok := peers[a.String()]; ok {
		t.Fatal("the revoked key is still in the Agent's set")
	}
	if _, ok := peers[b.String()]; !ok || h.peerStatus(b) != "active" {
		t.Fatal("another peer was removed")
	}
	if row := h.syncRow(nodeID); row.FullRequestedAt == nil {
		t.Fatalf("the snapshot should still wait: %+v", row)
	}
}

// TestSyncLyingChunkAcks: an Agent that answers SNAPSHOT_BEGIN with no
// chunk stored and every SNAPSHOT_CHUNK OK without counting it stored
// breaks the contract: the gateway backs off a minute instead of resending
// chunk 0 at round-trip speed. One that answers every chunk
// FAILED_PRECONDITION gets SNAPSHOT_BEGIN again after a backoff that
// doubles, because a BEGIN that reports no more chunks than before is no
// progress.
func TestSyncLyingChunkAcks(t *testing.T) {
	for i, tc := range []struct {
		lie     agentv1.CommandStatus
		window  time.Duration
		max     int
		invalid bool
	}{
		{agentv1.CommandStatus_COMMAND_STATUS_OK, 3 * time.Second, 4, true},
		{agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION, 8 * time.Second, 10, false},
	} {
		t.Run(tc.lie.String(), func(t *testing.T) {
			h := startGateway(t)
			nodeID, cert := h.enrolled(fmt.Sprintf("sy-liechunk-%d", i))
			h.syncEligible(nodeID)
			h.createPeer(nodeID)
			f := newFakeSyncAgent(t, nodeID)
			f.lieChunks = tc.lie
			ctx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			f.connect(ctx, h.client(cert, nil))
			eventually(t, "the first chunk", func() bool {
				_, _, modes, _ := f.state()
				return modeCount(modes, "snapshot_chunk") >= 1
			})
			time.Sleep(tc.window)
			_, _, modes, _ := f.state()
			// Unthrottled, chunk 0 goes out again at round-trip speed.
			t.Logf("PeerSyncs in %v: %d", tc.window, len(modes))
			if len(modes) > tc.max {
				t.Fatalf("%d PeerSyncs in %v of lying chunk answers", len(modes), tc.window)
			}
			if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "invalid"}); (v >= 1) != tc.invalid {
				t.Fatalf("invalid answers: %v", v)
			}
			if row := h.syncRow(nodeID); row.DurableRevision != 0 {
				t.Fatalf("a lying answer moved the cursor: %+v", row)
			}
		})
	}
}

// TestSyncRemovesDuringBackoff: while the runner backs off a minute after
// a contract violation, an enforcement removal still goes out as
// REMOVE_ONLY within syncBackoffRemoveEvery, and its answer neither ends
// the backoff nor lets anything else out.
func TestSyncRemovesDuringBackoff(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-backoff-rm")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first snapshot", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })
	f.mu.Lock()
	f.modes = nil
	f.lieDelta = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
	f.mu.Unlock()
	h.createPeer(nodeID) // a DELTA, answered with a violation: a minute's backoff
	eventually(t, "the violation", func() bool {
		return metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "invalid"}) >= 1
	})
	h.revokePeer(a, provisioning.ReasonDeviceRevoked)
	start := time.Now()
	eventually(t, "the removal during the backoff", func() bool { return h.peerStatus(a) == "revoked" })
	if d := time.Since(start); d > syncBackoffRemoveEvery+3*time.Second {
		t.Fatalf("the removal took %v", d)
	}
	time.Sleep(2 * time.Second)
	_, peers, modes, _ := f.state()
	if _, ok := peers[a.String()]; ok {
		t.Fatal("the revoked key is still in the Agent's set")
	}
	if modeCount(modes, "remove_only") < 1 || modeCount(modes, "delta") != 1 || len(modes) > 3 {
		t.Fatalf("modes during the backoff: %v", modes)
	}
}

// TestSyncLyingEndAcks: an Agent that answers every SNAPSHOT_END OK with a
// cursor other than the target breaks the contract (a committed snapshot
// is answered at its target): the gateway backs off a minute instead of
// starting the same snapshot again about once a second (each start writes
// last_full_at), and a fresh transfer's chunk progress never resets the
// resume backoff.
func TestSyncLyingEndAcks(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-lie-end")
	h.syncEligible(nodeID)
	h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	f.lieEnd = true
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the first SNAPSHOT_END", func() bool {
		_, _, modes, _ := f.state()
		return modeCount(modes, "snapshot_end") >= 1
	})
	starts := func() float64 {
		return metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "built"}) +
			metric(h, "routevpn_nodegw_sync_snapshot_builds_total", map[string]string{"result": "reused"})
	}
	s0 := starts()
	time.Sleep(15 * time.Second)
	_, _, modes, _ := f.state()
	begins, ends, again := modeCount(modes, "snapshot_begin"), modeCount(modes, "snapshot_end"), starts()-s0
	t.Logf("in 15 s: SNAPSHOT_BEGIN %d, SNAPSHOT_END %d, snapshot starts after the first %v", begins, ends, again)
	if begins > 4 || ends > 4 || again > 3 {
		t.Fatalf("a lying SNAPSHOT_END answer looped: %d BEGIN, %d END, %v more starts in 15 s", begins, ends, again)
	}
	if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": "invalid"}); v < 1 {
		t.Fatalf("invalid answers: %v", v)
	}
	if row := h.syncRow(nodeID); row.DurableRevision != 0 {
		t.Fatalf("a lying answer recorded the snapshot: %+v", row)
	}
}

// TestSyncSnapshotStagingDropped: an Agent that dropped its staging during
// the transfer (it left sync meanwhile) answers SNAPSHOT_END
// FAILED_PRECONDITION and then reports no chunk stored to SNAPSHOT_BEGIN;
// that is not a violation, and the transfer completes.
func TestSyncSnapshotStagingDropped(t *testing.T) {
	h := startGateway(t)
	nodeID, cert := h.enrolled("sy-staging-drop")
	h.syncEligible(nodeID)
	a := h.createPeer(nodeID)
	f := newFakeSyncAgent(t, nodeID)
	f.dropStaging = 1
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	f.connect(ctx, h.client(cert, nil))
	eventually(t, "the snapshot after the dropped staging", func() bool { return f.inSync(h) && h.peerStatus(a) == "active" })
	_, _, modes, _ := f.state()
	if modeCount(modes, "snapshot_begin") != 2 || modeCount(modes, "snapshot_chunk") != 2 || modeCount(modes, "snapshot_end") != 2 {
		t.Fatalf("modes: %v", modes)
	}
	for _, outcome := range []string{"invalid", "invalid_argument"} {
		if v := metric(h, "routevpn_nodegw_sync_acks_total", map[string]string{"outcome": outcome}); v != 0 {
			t.Fatalf("%s answers: %v", outcome, v)
		}
	}
}

// TestSyncMetricsPreinitialised: the fixed label values of the sync
// counters exist at 0 from the start, so an alert on increase() sees the
// first event after a restart (remove_failed included).
func TestSyncMetricsPreinitialised(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newSyncMetrics()
	for _, c := range m.collectors() {
		if err := reg.Register(c); err != nil {
			t.Fatal(err)
		}
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, mf := range mfs {
		for _, s := range mf.GetMetric() {
			for _, l := range s.GetLabel() {
				have[mf.GetName()+"/"+l.GetValue()] = true
			}
		}
	}
	want := []string{"routevpn_nodegw_sync_acks_total/invalid", "routevpn_nodegw_sync_events_dropped_total/peer_apply",
		"routevpn_nodegw_sync_results_dropped_total/foreign_node", "routevpn_nodegw_sync_results_dropped_total/too_many"}
	for _, r := range provisioning.ApplyDropReasons() {
		want = append(want, "routevpn_nodegw_sync_results_dropped_total/"+r)
	}
	for _, w := range want {
		if !have[w] {
			t.Errorf("series %s is not pre-initialised", w)
		}
	}
	if !slices.Contains(provisioning.ApplyDropReasons(), provisioning.DropRemoveFailed) {
		t.Fatal("remove_failed is not a listed drop reason")
	}
}
