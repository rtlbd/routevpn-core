//go:build load

package fleet_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// syncAgent is an in-process RouteVPN Agent on the peersync.v1 side of the
// Connect stream, kept in memory (the real Agent is in the routevpn-agent
// repository). It follows the contract the node gateway's own tests use
// (internal/app/nodegw/sync_test.go, fakeSyncAgent), without their fault
// switches:
//
//   - it sends sync_status first on the stream and every statusEvery
//     afterwards (the gateway checks the desired-set digest);
//   - it stores every PeerSync before it answers with a SyncAck: deltas
//     from its cursor, REMOVE_ONLY at any cursor, staged snapshot chunks
//     committed at SNAPSHOT_END;
//   - it reports engine results (PeerApplyStatus) from a separate goroutine,
//     at most provisioning.MaxApplyResults per message, paced below the
//     gateway's per-node peer_apply token bucket (applyBurst, applyRate),
//     as a real Agent paces its results. After a snapshot commit it reports
//     only what changed (an engine that already holds a peer at its
//     generation applies nothing);
//   - when the gateway closes the stream (io.EOF, or Unavailable after a
//     GOAWAY: the gateway's MaxConnectionAge is one hour), it reconnects
//     and sends sync_status first again, as a real Agent does; a result
//     message that could not be sent is queued again. Any other stream
//     error ends the Agent and fails the test.
//
// It keeps only peer IDs and generations, and the largest message it
// received per mode.
type syncAgent struct {
	node  uuid.UUID
	store string

	sendMu sync.Mutex // one sender at a time on the stream
	stream agentv1.AgentService_ConnectClient
	done   chan struct{}

	mu          sync.Mutex
	cursor      uint64
	peers       map[string]uint64 // the stored desired set
	tomb        map[string]uint64 // removes seen, by generation
	stageID     string
	stageTo     uint64
	stageCount  uint32
	stageChunks map[uint32]*agentv1.PeerSync
	committed   map[string]uint32
	streamErr   error
	reconnects  int    // streams the gateway closed and the Agent reopened
	lastClose   string // why the gateway last closed the stream

	// Results waiting to be reported, and those reported.
	pending  []*agentv1.PeerApplyResult
	inFlight int
	reported int64
	notify   chan struct{}

	// Statistics.
	maxBytes    map[string]int // largest message received, by mode
	messages    map[string]int // messages received, by mode
	snapBegunAt time.Time      // last SNAPSHOT_BEGIN received
	committedAt time.Time      // last snapshot commit
	commits     int
	refused     map[string]int // answers other than OK, by mode
}

// Pacing of PeerApplyStatus: the gateway allows a node 80,000 results at
// once, then 2,000 per second (nodegw eventRules). The Agent stays a little
// below both.
const (
	applyBurst  = 78_000
	applyRate   = 1_900.0
	statusEvery = time.Minute
)

func newSyncAgent(node uuid.UUID) *syncAgent {
	return &syncAgent{node: node, store: uuid.NewString(), peers: map[string]uint64{}, tomb: map[string]uint64{},
		committed: map[string]uint32{}, maxBytes: map[string]int{}, messages: map[string]int{}, refused: map[string]int{},
		notify: make(chan struct{}, 1), done: make(chan struct{})}
}

// reconnectAttempts bounds the Connect attempts after the gateway closed
// the stream (one a second).
const reconnectAttempts = 30

// run opens the Connect stream, sends sync_status first and serves the
// stream until ctx ends, reconnecting when the gateway closes it. The
// result reporter and the periodic cursor report run alongside.
func (a *syncAgent) run(ctx context.Context, c agentv1.AgentServiceClient) error {
	stream, err := c.Connect(ctx)
	if err != nil {
		return err
	}
	a.attach(stream)
	go a.reportResults(ctx)
	go func() {
		t := time.NewTicker(statusEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-a.done:
				return
			case <-t.C:
				a.sendStatus()
			}
		}
	}()
	go func() {
		defer close(a.done)
		for {
			err := a.serve(stream)
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(err, io.EOF) && status.Code(err) != codes.Unavailable {
				a.fail(err)
				return
			}
			a.mu.Lock()
			a.reconnects++
			a.lastClose = err.Error()
			a.mu.Unlock()
			if stream, err = a.reconnect(ctx, c); err != nil {
				if ctx.Err() == nil {
					a.fail(fmt.Errorf("reconnect after the gateway closed the stream: %w", err))
				}
				return
			}
			a.attach(stream)
		}
	}()
	return nil
}

// serve handles the stream's messages until it ends.
func (a *syncAgent) serve(stream agentv1.AgentService_ConnectClient) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		a.handle(msg)
	}
}

// reconnect opens a new Connect stream, once a second, up to
// reconnectAttempts times.
func (a *syncAgent) reconnect(ctx context.Context, c agentv1.AgentServiceClient) (agentv1.AgentService_ConnectClient, error) {
	var err error
	for range reconnectAttempts {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		var stream agentv1.AgentService_ConnectClient
		if stream, err = c.Connect(ctx); err == nil {
			return stream, nil
		}
	}
	return nil, err
}

// attach makes stream the Agent's stream and sends sync_status on it
// before any other message (the send lock is held across both), then wakes
// the result reporter for results a closed stream did not take.
func (a *syncAgent) attach(stream agentv1.AgentService_ConnectClient) {
	a.sendMu.Lock()
	a.mu.Lock()
	a.stream = stream
	st := a.statusLocked()
	a.mu.Unlock()
	_ = stream.Send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
		Event: &agentv1.Event_SyncStatus{SyncStatus: st}}}}) // a failed send ends the receive loop, which records why
	a.sendMu.Unlock()
	select {
	case a.notify <- struct{}{}:
	default:
	}
}

func (a *syncAgent) fail(err error) {
	a.mu.Lock()
	a.streamErr = err
	a.mu.Unlock()
}

// failure is the error that ended the stream early, if any.
func (a *syncAgent) failure() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.streamErr
}

// send sends msg on the current stream. An error means the stream is
// closed; the receive loop records why or reconnects.
func (a *syncAgent) send(msg *agentv1.ConnectRequest) error {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	a.mu.Lock()
	stream := a.stream
	a.mu.Unlock()
	return stream.Send(msg)
}

func (a *syncAgent) event(ev *agentv1.Event) error {
	return a.send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: ev}})
}

// digestLocked is the peersync.v1 desired-set digest: SHA-256 over the
// sorted lines "<peer_id> <generation>\n".
func (a *syncAgent) digestLocked() []byte {
	lines := make([]string, 0, len(a.peers))
	for id, gen := range a.peers {
		lines = append(lines, fmt.Sprintf("%s %d\n", id, gen))
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return h.Sum(nil)
}

func (a *syncAgent) statusLocked() *agentv1.SyncStatus {
	return &agentv1.SyncStatus{NodeId: a.node.String(), StoreId: a.store, DurableRevision: a.cursor, DesiredDigest: a.digestLocked(),
		DesiredCount: uint32(len(a.peers))}
}

func (a *syncAgent) sendStatus() {
	a.mu.Lock()
	st := a.statusLocked()
	a.mu.Unlock()
	_ = a.event(&agentv1.Event{Event: &agentv1.Event_SyncStatus{SyncStatus: st}}) // a new stream sends it again
}

// requestSnapshot sends a SyncRequest (STORE_CORRUPT), as an Agent that
// found its store unusable does.
func (a *syncAgent) requestSnapshot() {
	_ = a.event(&agentv1.Event{Event: &agentv1.Event_SyncRequest{SyncRequest: &agentv1.SyncRequest{
		Reason: agentv1.SyncRequestReason_SYNC_REQUEST_REASON_STORE_CORRUPT}}}) // the caller waits for the snapshot
}

func modeName(m agentv1.PeerSyncMode) string {
	return strings.ToLower(strings.TrimPrefix(m.String(), "PEER_SYNC_MODE_"))
}

func (a *syncAgent) contiguousLocked() uint32 {
	n := uint32(0)
	for a.stageChunks[n] != nil {
		n++
	}
	return n
}

// handle stores one PeerSync as the contract says, answers it, and queues
// the engine results.
func (a *syncAgent) handle(msg *agentv1.ConnectResponse) {
	ps := msg.GetPeerSync()
	if ps == nil {
		// A mailbox command: sync nodes never get peer commands, and
		// nothing else is sent in this test. Answer it as done.
		_ = a.send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: &agentv1.CommandResult{
			CommandId: msg.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}}}) // resent by the gateway on a new stream
		return
	}
	mode := modeName(ps.GetMode())
	size := proto.Size(msg)
	now := time.Now()
	a.mu.Lock()
	a.messages[mode]++
	a.maxBytes[mode] = max(a.maxBytes[mode], size)
	var results []*agentv1.PeerApplyResult
	upsert := func(id string, gen uint64) {
		if a.tomb[id] >= gen {
			return
		}
		a.peers[id] = gen
		results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true})
	}
	remove := func(id string, gen uint64) {
		if a.peers[id] <= gen {
			delete(a.peers, id)
		}
		a.tomb[id] = max(a.tomb[id], gen)
		results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true})
	}
	status := agentv1.CommandStatus_COMMAND_STATUS_OK
	ack := &agentv1.SyncAck{NodeId: a.node.String(), SnapshotId: ps.GetSnapshotId()}
	committed := false
	switch ps.GetMode() {
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA:
		switch {
		case ps.GetFromRevision() != a.cursor:
			status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
		case ps.GetToRevision() <= a.cursor:
		default:
			for _, p := range ps.GetUpsert() {
				upsert(p.GetPeerId(), p.GetGeneration())
			}
			for _, r := range ps.GetRemove() {
				remove(r.GetPeerId(), r.GetGeneration())
			}
			a.cursor = ps.GetToRevision()
		}
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY:
		for _, r := range ps.GetRemove() {
			remove(r.GetPeerId(), r.GetGeneration())
		}
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN, agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK,
		agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END:
		id := ps.GetSnapshotId()
		if n, ok := a.committed[id]; ok {
			ack.ChunksStored = n
			break
		}
		switch ps.GetMode() {
		case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN:
			a.snapBegunAt = now
			if a.stageID != id {
				a.stageID, a.stageTo, a.stageCount, a.stageChunks = id, ps.GetToRevision(), ps.GetChunkCount(), map[uint32]*agentv1.PeerSync{}
			}
			ack.ChunksStored = a.contiguousLocked()
		case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK:
			if a.stageID != id {
				status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
				break
			}
			a.stageChunks[ps.GetChunkIndex()] = ps
			ack.ChunksStored = a.contiguousLocked()
		default:
			if a.stageID != id || a.contiguousLocked() < a.stageCount {
				status = agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION
				if a.stageID == id {
					ack.ChunksStored = a.contiguousLocked()
				}
				break
			}
			old := a.peers
			a.peers = map[string]uint64{}
			for i := range a.stageCount {
				c := a.stageChunks[i]
				for _, p := range c.GetUpsert() {
					id, gen := p.GetPeerId(), p.GetGeneration()
					if a.tomb[id] >= gen {
						continue
					}
					a.peers[id] = gen
					if old[id] != gen {
						results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen,
							Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true})
					}
				}
				for _, r := range c.GetRemove() {
					remove(r.GetPeerId(), r.GetGeneration())
				}
			}
			for id, gen := range old {
				if _, ok := a.peers[id]; !ok {
					results = append(results, &agentv1.PeerApplyResult{PeerId: id, Generation: gen,
						Op: agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE, Ok: true})
				}
			}
			a.cursor = a.stageTo
			a.committed[id] = a.stageCount
			ack.ChunksStored = a.stageCount
			a.stageID, a.stageChunks = "", nil
			a.committedAt, committed = now, true
			a.commits++
		}
	default:
		status = agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT
		ack = nil
	}
	if ack != nil {
		ack.DurableRevision = a.cursor
	}
	if status != agentv1.CommandStatus_COMMAND_STATUS_OK {
		a.refused[mode]++
	}
	var st *agentv1.SyncStatus
	if committed {
		st = a.statusLocked()
	}
	a.pending = append(a.pending, results...)
	a.mu.Unlock()
	res := &agentv1.CommandResult{CommandId: msg.GetCommandId(), Status: status}
	if ack != nil {
		res.Result = &agentv1.CommandResult_SyncAck{SyncAck: ack}
	}
	_ = a.send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: res}}) // unacknowledged: resent from the cursor
	if len(results) > 0 {
		select {
		case a.notify <- struct{}{}:
		default:
		}
	}
	if st != nil {
		_ = a.event(&agentv1.Event{Event: &agentv1.Event_SyncStatus{SyncStatus: st}}) // a new stream sends it again
	}
}

// reportResults sends the queued engine results in messages of at most
// provisioning.MaxApplyResults, paced by a token bucket that mirrors the
// gateway's.
func (a *syncAgent) reportResults(ctx context.Context) {
	tokens, last := float64(applyBurst), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.done:
			return
		case <-a.notify:
		}
		for {
			a.mu.Lock()
			n := min(len(a.pending), provisioning.MaxApplyResults)
			batch := a.pending[:n:n]
			a.pending = a.pending[n:]
			a.inFlight = n
			a.mu.Unlock()
			if n == 0 {
				break
			}
			for {
				now := time.Now()
				tokens = min(applyBurst, tokens+now.Sub(last).Seconds()*applyRate)
				last = now
				if tokens >= float64(n) {
					tokens -= float64(n)
					break
				}
				wait := time.Duration((float64(n) - tokens) / applyRate * float64(time.Second))
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
			err := a.event(&agentv1.Event{Event: &agentv1.Event_PeerApply{PeerApply: &agentv1.PeerApplyStatus{NodeId: a.node.String(), Results: batch}}})
			a.mu.Lock()
			a.inFlight = 0
			if err != nil {
				// The stream is closed: keep the batch for the next stream
				// (attach wakes this loop).
				a.pending = slices.Concat(batch, a.pending)
			} else {
				a.reported += int64(n)
			}
			a.mu.Unlock()
			if err != nil {
				break
			}
		}
	}
}

// quiet reports whether every engine result has been sent.
func (a *syncAgent) quiet() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending) == 0 && a.inFlight == 0
}

// state returns the Agent's cursor and a copy of its desired set.
func (a *syncAgent) state() (uint64, map[string]uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := make(map[string]uint64, len(a.peers))
	for k, v := range a.peers {
		cp[k] = v
	}
	return a.cursor, cp
}

func (a *syncAgent) holds(id uuid.UUID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.peers[id.String()]
	return ok
}

// agentStats are an Agent's counters.
type agentStats struct {
	maxBytes, messages, refused map[string]int
	reported                    int64
	snapBegunAt, committedAt    time.Time
	commits, reconnects         int
	lastClose                   string
}

func (a *syncAgent) stats() agentStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := func(m map[string]int) map[string]int {
		out := make(map[string]int, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	return agentStats{maxBytes: cp(a.maxBytes), messages: cp(a.messages), refused: cp(a.refused), reported: a.reported,
		snapBegunAt: a.snapBegunAt, committedAt: a.committedAt, commits: a.commits, reconnects: a.reconnects, lastClose: a.lastClose}
}
