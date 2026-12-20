package nodegw

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Revision sync on the Connect stream (ADR-0048 Phase 2B, peersync.v1).
//
// Each stream has one sync runner goroutine, started and awaited by
// Connect and stopped by the stream's context. It waits for the Agent's
// Event.sync_status (sent first on every stream), joins the node to
// revision sync (provisioning.JoinSync: peersync.v1 with the awg backend),
// decides from the reported cursor how to resume (provisioning.ResumeSync)
// and then sends the node's revisions as PeerSync messages: deltas, or a
// staged snapshot during which (and while it waits for its build limit)
// enforcement removes still go out as REMOVE_ONLY; a node more than one
// delta behind also gets them as REMOVE_ONLY ahead of its next delta. One
// PeerSync is in flight per node (window 1); its SyncAck
// moves the node's durable cursor. A node that has a sync row but whose
// Agent sends no sync_status within syncLeaveAfter (a downgrade, or a
// reinstall with the 3x-ui backend) leaves revision sync and is reconciled
// by the mailbox. Engine apply results (Event.peer_apply) are applied by
// the receive goroutine (provisioning.ApplyResults).
//
// The hub's dispatch tick (every 250 ms) pokes the runners of the nodes
// with something to send (provisioning.GatewaySyncDue); a runner seals its
// node's pending changes itself before it reads them.
//
// Revision sync is off unless NODE_SYNC_ENABLED is set (hub.syncEnabled):
// then no node joins, and a node that has a sync row leaves it on its next
// stream (the rollback switch). Snapshot builds are rate-limited per node
// in the database (provisioning.SnapshotWait, kept across leaves), and a
// built snapshot is sent again without a new read while the desired
// revision is unchanged. The revision sync events a node sends are bounded
// per node by token buckets kept across its streams (eventLimits,
// peer_apply in results); a cursor report for another node, and an answer
// that claims no disagreement or no progress, is a contract violation
// (counted, one-minute backoff), never a resume reason, and every resume
// after an answer without progress backs off; only real progress resets a
// backoff, and enforcement removes still go out while it runs (one
// REMOVE_ONLY per syncBackoffRemoveEvery). If the node's membership
// cannot be read or a leave fails, the stream ends UNAVAILABLE.

// Sync timing.
const (
	// syncAckTimeout: a PeerSync without an answer is sent again (with a
	// new command ID) from the durable cursor.
	syncAckTimeout = 20 * time.Second
	// syncLeaveAfter: a sync node whose Agent sends no sync_status this
	// long after the stream opened leaves revision sync.
	syncLeaveAfter = 5 * time.Second
	// syncJoinWait: how long a node that sent sync_status may take to be
	// eligible (its first heartbeat after a restart carries the
	// capability and the engine backend).
	syncJoinWait = 30 * time.Second
	// syncRetryMin and syncRetryMax bound the backoff after transient
	// failures (the Agent's UNAVAILABLE or INTERNAL, database errors).
	syncRetryMin = time.Second
	syncRetryMax = 30 * time.Second
	// syncInvalidBackoff follows an answer that should never happen
	// (INVALID_ARGUMENT, a malformed SyncAck): a bug, never looped hot.
	syncInvalidBackoff = time.Minute
	// syncBackoffRemoveEvery: while the runner backs off, enforcement
	// removes still go out as REMOVE_ONLY, at most one message this often.
	syncBackoffRemoveEvery = 10 * time.Second
	// syncTimerTick checks timeouts and backoff.
	syncTimerTick = time.Second
	// maxSnapshotAttempts bounds the seal-and-read rounds of a snapshot
	// while changes keep arriving.
	maxSnapshotAttempts = 5
	// recentSyncCommands: late answers to this many earlier PeerSyncs are
	// recognised and dropped.
	recentSyncCommands = 16
	// maxLoggedAgentText bounds node-supplied text in debug logs.
	maxLoggedAgentText = 120
)

// Per-node limits of the revision sync events (token buckets: a burst,
// then a sustained rate), kept by the gateway for the node across its
// streams, so reconnecting does not refill them. A correct Agent stays
// below them: it sends sync_status first, after each snapshot commit and
// every 60 s, and sync_request only when its store or a snapshot is
// unusable. peer_apply is counted in results, not messages (a message
// costs its result count, at least 1): the Agent paces its PeerApplyStatus
// at 80 messages, then 16 per second, of up to 1000 results each, and sends
// all its results again on every stream and its unconfirmed ones every
// 60 s for 10 minutes. The burst holds the full result set of a node at
// the 65,536-peer address limit (65,536 results) with room to spare; the
// rate refills it in about 33 s, so a full resend after every reconnect or
// every minute passes, while a node cannot make the gateway process more
// than 2000 results per second for long. Events above the limit are
// dropped whole and counted (routevpn_nodegw_sync_events_dropped_total);
// the Agent sends the results again.
var eventRules = [eventKinds]struct {
	burst float64
	rate  float64 // tokens per second
}{
	eventPeerApply:   {burst: 80_000, rate: 2_000},
	eventSyncStatus:  {burst: 10, rate: 0.2},
	eventSyncRequest: {burst: 5, rate: 0.1},
}

type eventKind int

const (
	eventPeerApply eventKind = iota
	eventSyncStatus
	eventSyncRequest
	eventKinds
)

func (k eventKind) String() string {
	switch k {
	case eventPeerApply:
		return "peer_apply"
	case eventSyncStatus:
		return "sync_status"
	case eventSyncRequest, eventKinds:
	}
	return "sync_request"
}

// eventLimits are a node's token buckets on this gateway, one per event
// kind, shared by the node's streams (hub.limitsFor).
type eventLimits struct {
	mu     sync.Mutex
	tokens [eventKinds]float64
	last   [eventKinds]time.Time
}

func newEventLimits(now time.Time) *eventLimits {
	l := &eventLimits{}
	for k := range eventKinds {
		l.tokens[k], l.last[k] = eventRules[k].burst, now
	}
	return l
}

// allow takes cost tokens for an event of kind k at now; false: over the
// limit (nothing is taken).
func (l *eventLimits) allow(k eventKind, now time.Time, cost float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	rule := eventRules[k]
	if el := now.Sub(l.last[k]).Seconds(); el > 0 {
		l.tokens[k] = min(rule.burst, l.tokens[k]+el*rule.rate)
	}
	l.last[k] = now
	if l.tokens[k] < cost {
		return false
	}
	l.tokens[k] -= cost
	return true
}

// allowEvent applies the node's limit for an event of cost tokens; a
// dropped event is counted.
func (s *server) allowEvent(sess *streamSession, k eventKind, cost int) bool {
	if sess.limits.allow(k, time.Now(), float64(max(cost, 1))) {
		return true
	}
	s.metrics.sync.eventsDropped.WithLabelValues(k.String()).Inc()
	return false
}

// syncInput is one message for the runner, in stream order: an answer to a
// PeerSync, a cursor report or a snapshot request. Order matters: the
// Agent sends SyncRequest{STORE_CORRUPT} right after its first
// sync_status, and it must be served after the join.
type syncInput struct {
	result  *agentv1.CommandResult
	status  *agentv1.SyncStatus
	request *agentv1.SyncRequest
}

// syncLink connects a stream's receive goroutine and the hub to its sync
// runner.
type syncLink struct {
	wake chan struct{}
	in   chan syncInput

	mu       sync.Mutex
	inflight string
	recent   []string
}

func newSyncLink() *syncLink {
	return &syncLink{wake: make(chan struct{}, 1), in: make(chan syncInput, 8)}
}

// poke wakes the runner without blocking.
func (l *syncLink) poke() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// sent records the command ID of the PeerSync now in flight.
func (l *syncLink) sent(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inflight = id
	l.recent = append(l.recent, id)
	if len(l.recent) > recentSyncCommands {
		l.recent = l.recent[1:]
	}
}

func (l *syncLink) clear() {
	l.mu.Lock()
	l.inflight = ""
	l.mu.Unlock()
}

// owns reports whether id is a PeerSync of this stream, and whether it is
// the one in flight.
func (l *syncLink) owns(id string) (current, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id == "" {
		return false, false
	}
	if id == l.inflight {
		return true, true
	}
	for _, r := range l.recent {
		if r == id {
			return false, true
		}
	}
	return false, false
}

// deliver hands a message to the runner, in order; it blocks while the
// runner is busy (backpressure), until the stream ends.
func (l *syncLink) deliver(ctx context.Context, in syncInput) {
	select {
	case l.in <- in:
	case <-ctx.Done():
	}
}

func (h *hub) setSyncing(s *streamSession, v bool) {
	h.mu.Lock()
	s.syncing = v
	h.mu.Unlock()
}

func (h *hub) isSyncing(s *streamSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return s.syncing
}

// syncTick pokes the runners of this gateway's sync nodes that have
// something to send (one query per tick).
func (h *hub) syncTick(ctx context.Context) {
	h.mu.Lock()
	ids := make([]uuid.UUID, 0, len(h.streams))
	for id, s := range h.streams {
		if s.syncing {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	due, err := provisioning.GatewaySyncDue(ctx, h.pool, h.id, ids)
	if err != nil {
		if ctx.Err() == nil {
			h.log.Error("finding nodes to sync failed", slog.String("error", err.Error()))
		}
		return
	}
	for _, id := range due {
		h.mu.Lock()
		s := h.streams[id]
		h.mu.Unlock()
		if s != nil {
			s.link.poke()
		}
	}
}

// isLegacyPeerCommand reports whether a mailbox command is one that revision
// sync replaces.
func isLegacyPeerCommand(msg *agentv1.ConnectResponse) bool {
	switch msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_EnsurePeer, *agentv1.ConnectResponse_RevokePeer, *agentv1.ConnectResponse_Reconcile:
		return true
	}
	return false
}

// syncCmd is the PeerSync in flight.
type syncCmd struct {
	id       string
	mode     agentv1.PeerSyncMode
	from, to int64
	// chunk is the index of a SNAPSHOT_CHUNK.
	chunk int
	at    time.Time
}

// snapTransfer is a snapshot being transferred.
type snapTransfer struct {
	snap   *provisioning.Snapshot
	id     uuid.UUID
	reason string
	// begun: the Agent answered SNAPSHOT_BEGIN; next is the next chunk to
	// send (len(chunks): SNAPSHOT_END).
	begun bool
	next  int
	// removesUpTo: enforcement removes up to this revision went out as
	// REMOVE_ONLY.
	removesUpTo int64
	// asOf is the database time the content was current: when it was
	// read, or when a snapshot read earlier at the same desired revision
	// was started again. A full request made up to then is served by it.
	asOf time.Time
}

// syncRunner is one stream's revision sync state. Only its goroutine
// touches it.
type syncRunner struct {
	s    *server
	h    *hub
	sess *streamSession
	link *syncLink
	node uuid.UUID
	log  *slog.Logger
	m    *syncMetrics

	// superseded: the gateway no longer holds the stream (or the node no
	// longer syncs); the runner writes nothing more.
	superseded bool
	// cursor is the Agent's durable cursor as last known.
	cursor   int64
	store    *uuid.UUID
	inflight *syncCmd
	transfer *snapTransfer
	// needResume: decide again from this report before sending.
	needResume *provisioning.SyncReport
	// resync: re-read the durable cursor before sending (after a timeout).
	resync     bool
	retryAt    time.Time
	retryDelay time.Duration
	// resumeDelay is the backoff of resumes that follow an answer without
	// progress (resumeFromAck), kept apart from retryDelay: it doubles from
	// syncRetryMin to syncRetryMax and resets only when the node really
	// moves forward (a recorded delta ack or a committed snapshot), never
	// on progress inside a transfer, so a fresh transfer cannot reset it.
	resumeDelay time.Duration
	// chunksID and chunksHigh: the most chunks the Agent has reported
	// stored for snapshot chunksID on this stream, across its transfers.
	// Only an answer above it is progress (it resets retryDelay); a lower
	// count (the Agent dropped its staging) is accepted, not progress.
	chunksID   uuid.UUID
	chunksHigh int
	// status is the latest cursor report not yet digest-checked;
	// matched caches the last digest that matched, at matchedRev.
	status     *agentv1.SyncStatus
	matched    []byte
	matchedRev int64
	// cursorValid: the Agent's cursor passed every check of the last
	// resume decision (a delta, or a requested snapshot), so deltas may go
	// out while a snapshot waits for its rate limit.
	cursorValid bool
	// built is the last snapshot read on this stream; it is sent again
	// without a new read while the desired revision is its target.
	built *provisioning.Snapshot
	// snapshotAt: no snapshot is built before this time (the per-node
	// rate limit, provisioning.SnapshotWait).
	snapshotAt time.Time
	// contact: the resume decided a delta and the Agent has not yet had an
	// answered delta on this stream. With nothing to send, an empty DELTA
	// (from = to = the cursor) goes out: the Agent counts its ack as the
	// first sync contact, which a restarted engine waits for before it
	// restores its peers.
	contact bool
	// heldRemovesUpTo: outside a snapshot transfer, enforcement removes up
	// to this revision went out as REMOVE_ONLY (the Agent accepts them at
	// any cursor): while a snapshot waits for its rate limit and the
	// Agent's cursor is unusable for deltas, while the runner backs off,
	// and ahead of the deltas of a node more than one delta behind
	// (sendRemovesAhead). Set by a snapshot resume to the lower of the
	// Agent's reported cursor and the recorded durable one.
	heldRemovesUpTo int64
	// backoffRemovesAt: during a backoff, the next REMOVE_ONLY check is
	// not before this time (syncBackoffRemoveEvery).
	backoffRemovesAt time.Time
}

// heldRemoveReads bounds the log reads of one step that finds no
// enforcement removes; the next tick continues.
const heldRemoveReads = 8

// runSync runs the stream's sync runner until the stream ends.
func (s *server) runSync(sess *streamSession) {
	r := &syncRunner{s: s, h: s.hub, sess: sess, link: sess.link, node: sess.nodeID, m: s.metrics.sync,
		log: s.log.With(slog.String("node_id", sess.nodeID.String()))}
	ctx := sess.ctx
	hadRow, err := s.hub.nodeSyncs(ctx, s.hub.pool, sess.nodeID)
	if err != nil {
		// Unknown membership: neither joining nor leaving is safe to
		// decide, and nothing would retry it on this stream. The Agent
		// reconnects and the next stream reads it again.
		r.stateFailed(ctx, "reading the node's sync state", err)
		return
	}
	if !s.hub.syncEnabled {
		// The rollout switch is off: a node that synced goes back to the
		// mailbox path (a full reconciliation) and nothing joins.
		if hadRow {
			r.leave(ctx, "revision sync is disabled (NODE_SYNC_ENABLED is off)")
		}
		r.drain(ctx)
		return
	}
	if !r.awaitJoin(ctx, hadRow) {
		r.drain(ctx)
		return
	}
	r.loop(ctx)
}

// drain consumes the stream's sync input until it ends, so the receive
// goroutine never waits on a runner that stopped.
func (r *syncRunner) drain(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.link.wake:
		case in := <-r.link.in:
			switch {
			case in.result != nil:
				r.m.acks.WithLabelValues("late").Inc()
			case in.request != nil:
				r.m.requests.WithLabelValues("ignored").Inc()
			}
		}
	}
}

// awaitJoin waits for the Agent's first sync_status and joins the node. It
// reports false when the stream ended or the gateway lost it.
func (r *syncRunner) awaitJoin(ctx context.Context, hadRow bool) bool {
	var leave <-chan time.Time
	if hadRow {
		t := time.NewTimer(syncLeaveAfter)
		defer t.Stop()
		leave = t.C
	}
	var retry <-chan time.Time
	var latest *agentv1.SyncStatus
	var deadline, hold time.Time
	attempt := func() bool {
		if time.Now().Before(hold) {
			retry = time.After(time.Until(hold))
			return false
		}
		if r.tryJoin(ctx, latest) {
			return true
		}
		if !r.superseded {
			retry = time.After(time.Second)
		}
		return false
	}
	for {
		select {
		case <-ctx.Done():
			return false
		case <-r.link.wake:
		case in := <-r.link.in:
			if in.status == nil {
				if in.result != nil {
					r.m.acks.WithLabelValues("late").Inc()
				} else {
					r.m.requests.WithLabelValues("ignored").Inc()
				}
				continue
			}
			leave = nil // the Agent syncs
			if !provisioning.SameNode(in.status.GetNodeId(), r.node) {
				// A contract violation: never a reason to join or to
				// snapshot. Statuses wait a minute.
				r.violation(ctx, "sync_status")
				hold = time.Now().Add(syncInvalidBackoff)
				continue
			}
			if latest == nil {
				deadline = time.Now().Add(syncJoinWait)
			}
			latest = in.status
			if retry == nil && attempt() {
				return true
			}
		case <-retry:
			retry = nil
			if latest == nil {
				continue
			}
			if time.Now().After(deadline) && !time.Now().Before(hold) {
				r.m.membership.WithLabelValues("refused").Inc()
				r.log.WarnContext(ctx, "node sends sync_status but does not report peersync.v1 with the awg engine backend; "+
					"it stays on the mailbox path")
				// A node that synced before is moved back to the mailbox.
				synced, err := r.h.nodeSyncs(ctx, r.h.pool, r.node)
				if err != nil {
					r.stateFailed(ctx, "reading the node's sync state", err)
					return false
				}
				if synced {
					r.leave(ctx, "its Agent does not report peersync.v1 with the awg engine backend")
				}
				latest = nil
				continue
			}
			if attempt() {
				return true
			}
		case <-leave:
			leave = nil
			r.leave(ctx, "its Agent sent no sync_status")
		}
		if r.superseded {
			return false
		}
	}
}

// violation counts and logs a message that breaks the peersync.v1
// contract (its text is never logged).
func (r *syncRunner) violation(ctx context.Context, message string) {
	r.m.violations.WithLabelValues(message).Inc()
	r.log.WarnContext(ctx, "the Agent broke the revision sync contract; ignoring it for a minute", slog.String("message", message))
}

// stateFailed ends the stream UNAVAILABLE after its sync membership could
// not be read or changed.
func (r *syncRunner) stateFailed(ctx context.Context, what string, err error) {
	r.superseded = true
	if ctx.Err() != nil {
		return
	}
	r.m.stateFailures.Inc()
	r.log.ErrorContext(ctx, what+" failed; ending the stream", slog.String("error", err.Error()))
	r.sess.cancel(errSyncState)
}

// leave moves the node back to the mailbox path (provisioning.LeaveSync).
func (r *syncRunner) leave(ctx context.Context, why string) {
	left, err := r.h.leaveSync(ctx, r.h.pool, r.h.id, r.node)
	switch {
	case errors.Is(err, provisioning.ErrNotStreamOwner):
		r.superseded = true
	case err != nil:
		// Nothing retries a leave on this stream: end it, and the next
		// stream leaves again (a node that should be on the mailbox path
		// never stays in sync, its peer commands held back).
		r.stateFailed(ctx, "leaving revision sync", err)
	case left:
		r.m.membership.WithLabelValues("left").Inc()
		class, err := provisioning.NodeSyncClass(ctx, r.h.pool, r.node)
		if err != nil {
			// Counted as standard: the leave itself is done.
			r.log.WarnContext(ctx, "reading the node class failed", slog.String("error", err.Error()))
		}
		r.m.cycles.WithLabelValues(class).Inc()
		r.log.InfoContext(ctx, "node left revision sync; reconciling by the mailbox", slog.String("why", why),
			slog.String("class", class))
	}
}

// tryJoin joins the node to revision sync and decides how to resume.
func (r *syncRunner) tryJoin(ctx context.Context, st *agentv1.SyncStatus) bool {
	// Eligibility first (a plain read): a node that cannot join never has
	// its mailbox peer commands held back, not even for a moment.
	if !r.h.syncEnabled {
		return false
	}
	eligible, err := provisioning.SyncEligible(ctx, r.h.pool, r.node)
	if err != nil {
		if ctx.Err() == nil {
			r.log.WarnContext(ctx, "reading sync eligibility failed", slog.String("error", err.Error()))
		}
		return false
	}
	if !eligible {
		return false
	}
	// Before the transaction: from now on the dispatcher sends this stream
	// no EnsurePeer, RevokePeer or Reconcile (decision 28).
	r.h.setSyncing(r.sess, true)
	_, created, err := provisioning.JoinSync(ctx, r.h.pool, r.h.id, r.node)
	if err != nil {
		// Commands the dispatcher expired meanwhile are retried by their
		// jobs at once (provisioning.ErrCommandExpired).
		r.h.setSyncing(r.sess, false)
		switch {
		case errors.Is(err, provisioning.ErrSyncNotEligible):
		case errors.Is(err, provisioning.ErrNotStreamOwner):
			r.superseded = true
		default:
			if ctx.Err() == nil {
				r.log.WarnContext(ctx, "joining revision sync failed", slog.String("error", err.Error()))
			}
		}
		return false
	}
	event := "resumed"
	if created {
		event = "joined"
		r.log.InfoContext(ctx, "node joined revision sync")
	}
	r.m.membership.WithLabelValues(event).Inc()
	r.needResume = reportOf(st)
	r.status = st // its digest is checked once the cursor is current
	r.resume(ctx, created)
	return true
}

func reportOf(st *agentv1.SyncStatus) *provisioning.SyncReport {
	return &provisioning.SyncReport{NodeID: st.GetNodeId(), StoreID: st.GetStoreId(), Durable: st.GetDurableRevision()}
}

// resume decides from needResume how the node's sync continues and resets
// the stream's transfer state.
func (r *syncRunner) resume(ctx context.Context, created bool) {
	rep := *r.needResume
	dec, row, err := provisioning.ResumeSync(ctx, r.h.pool, r.h.id, r.node, rep, created)
	if errors.Is(err, provisioning.ErrSyncForeignNode) {
		r.needResume = nil
		r.violation(ctx, "sync_status")
		r.backoff(syncInvalidBackoff)
		return
	}
	if err != nil {
		r.failed(ctx, "resuming revision sync", err)
		return
	}
	r.needResume = nil
	r.inflight, r.transfer, r.resync = nil, nil, false
	r.link.clear()
	r.store = row.StoreID
	r.cursorValid = !dec.Snapshot || dec.Requested
	r.contact = !dec.Snapshot
	decision := provisioning.ResumeDelta
	if dec.Snapshot {
		decision = dec.Reason
		r.cursor = row.DurableRevision
		r.status = nil
		r.heldRemovesUpTo = row.DurableRevision
		if rep.Durable < uint64(row.DurableRevision) { //nolint:gosec // revisions are >= 0 (CHECK)
			r.heldRemovesUpTo = int64(rep.Durable) //nolint:gosec // below a revision
		}
		r.log.InfoContext(ctx, "node needs a full snapshot", slog.String("reason", dec.Reason),
			slog.Uint64("reported_revision", rep.Durable), slog.Int64("durable_revision", row.DurableRevision),
			slog.Int64("desired_revision", row.DesiredRevision))
	} else {
		r.cursor = dec.Cursor
	}
	r.m.resume.WithLabelValues(decision).Inc()
}

// loop sends the node's revisions until the stream ends.
func (r *syncRunner) loop(ctx context.Context) {
	tick := time.NewTicker(syncTimerTick)
	defer tick.Stop()
	r.step(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.link.wake:
			r.step(ctx)
		case <-tick.C:
			// Only timeouts, backoff and a snapshot that waited for its
			// rate limit; new work arrives as a wake-up.
			now := time.Now()
			if r.timedOut() || (!r.retryAt.IsZero() && !now.Before(r.retryAt)) || (!r.snapshotAt.IsZero() && !now.Before(r.snapshotAt)) {
				r.step(ctx)
			}
		case in := <-r.link.in:
			switch {
			case in.result != nil:
				r.onResult(ctx, in.result)
			case in.request != nil:
				r.onRequest(ctx, in.request)
			default:
				r.onStatus(ctx, in.status)
			}
			r.step(ctx)
		}
		if r.superseded {
			r.drain(ctx)
			return
		}
	}
}

func (r *syncRunner) timedOut() bool {
	return r.inflight != nil && time.Since(r.inflight.at) >= syncAckTimeout
}

// backoff delays the next send by d.
// A backoff never shortens one already running (an answer to a REMOVE_ONLY
// sent during a contract violation's minute cannot cut that minute short).
func (r *syncRunner) backoff(d time.Duration) {
	if at := time.Now().Add(d); at.After(r.retryAt) {
		r.retryAt = at
	}
}

// failed handles an error of a step: losing the stream stops the runner,
// anything else backs off (1 s, doubling to 30 s).
func (r *syncRunner) failed(ctx context.Context, what string, err error) {
	switch {
	case errors.Is(err, provisioning.ErrNotStreamOwner):
		r.log.InfoContext(ctx, "revision sync stopped: the stream moved to another gateway")
		r.superseded = true
		return
	case errors.Is(err, provisioning.ErrNodeNotSynced):
		r.log.InfoContext(ctx, "revision sync stopped: the node no longer syncs by revision")
		r.superseded = true
		return
	}
	if ctx.Err() == nil {
		r.log.WarnContext(ctx, what+" failed", slog.String("error", err.Error()))
	}
	r.retryDelay = min(max(2*r.retryDelay, syncRetryMin), syncRetryMax)
	r.backoff(r.retryDelay)
}

func (r *syncRunner) progressed() { r.retryDelay = 0 }

// step sends the next PeerSync if nothing is in flight and nothing holds
// it back.
func (r *syncRunner) step(ctx context.Context) {
	if r.superseded || ctx.Err() != nil {
		return
	}
	if r.inflight != nil {
		if !r.timedOut() {
			return
		}
		r.m.acks.WithLabelValues("timeout").Inc()
		r.log.WarnContext(ctx, "no answer to a PeerSync; sending again", slog.String("mode", modeLabel(r.inflight.mode)))
		r.inflight = nil
		r.link.clear()
		r.resync = true
	}
	if time.Now().Before(r.retryAt) {
		r.removesDuringBackoff(ctx)
		return
	}
	r.retryAt = time.Time{}
	if r.needResume != nil {
		r.resume(ctx, false)
		if r.needResume != nil || r.superseded {
			return
		}
	}
	if r.resync {
		row, err := provisioning.GetSyncRow(ctx, r.h.pool, r.node)
		if err == nil && row == nil {
			err = provisioning.ErrNodeNotSynced
		}
		if err != nil {
			r.failed(ctx, "reading the sync cursor", err)
			return
		}
		r.cursor = row.DurableRevision
		if r.transfer != nil {
			r.transfer.begun = false // SNAPSHOT_BEGIN tells where to resume
		}
		r.resync = false
	}
	if _, err := provisioning.SealPending(ctx, r.h.pool, r.node); err != nil {
		r.failed(ctx, "sealing node changes", err)
		return
	}
	row, err := provisioning.GetSyncRow(ctx, r.h.pool, r.node)
	if err == nil && row == nil {
		err = provisioning.ErrNodeNotSynced
	}
	if err != nil {
		r.failed(ctx, "reading the sync row", err)
		return
	}
	switch {
	case r.transfer != nil:
		r.stepTransfer(ctx, row)
	case row.FullRequestedAt != nil && r.startSnapshot(ctx, row):
	case row.FullRequestedAt != nil && !r.cursorValid:
		// The snapshot waits for its rate limit and the Agent's cursor is
		// unusable for deltas: only enforcement removes go out, as
		// REMOVE_ONLY, so a revocation is never held back by the limit.
		r.sendHeldRemoves(ctx, row)
	case row.DesiredRevision > r.cursor:
		// Deltas continue from a valid cursor while a snapshot waits. A
		// node more than one delta behind gets the enforcement removes
		// beyond the next delta first.
		if r.sendRemovesAhead(ctx, row) {
			return
		}
		r.sendDelta(ctx)
	case r.contact:
		r.sendContact(ctx)
	case row.FullRequestedAt == nil:
		r.checkDigest(ctx, row)
	}
}

func modeLabel(m agentv1.PeerSyncMode) string {
	return strings.ToLower(strings.TrimPrefix(m.String(), "PEER_SYNC_MODE_"))
}

// send puts one PeerSync on the stream and records it as in flight.
func (r *syncRunner) send(ctx context.Context, c *syncCmd, ps *agentv1.PeerSync) bool {
	id, err := uuid.NewV7()
	if err != nil {
		r.failed(ctx, "making a command ID", err)
		return false
	}
	ps.NodeId = r.node.String()
	ps.Mode = c.mode
	msg := &agentv1.ConnectResponse{CommandId: id.String(), Command: &agentv1.ConnectResponse_PeerSync{PeerSync: ps}}
	if n := proto.Size(msg); n > maxMessageBytes {
		r.log.ErrorContext(ctx, "PeerSync exceeds the message size limit", slog.String("mode", modeLabel(c.mode)), slog.Int("bytes", n))
		r.backoff(syncInvalidBackoff)
		return false
	}
	c.id, c.at = id.String(), time.Now()
	r.inflight = c
	r.link.sent(c.id)
	select {
	case r.sess.send <- msg:
	case <-ctx.Done():
		return false
	}
	r.m.sent.WithLabelValues(modeLabel(c.mode)).Inc()
	return true
}

// sendDelta sends the node's changes after the cursor.
func (r *syncRunner) sendDelta(ctx context.Context) {
	d, err := provisioning.BuildDelta(ctx, r.h.pool, r.node, r.cursor)
	if errors.Is(err, provisioning.ErrCursorPruned) {
		r.log.InfoContext(ctx, "the change log no longer covers the node's cursor; requesting a snapshot", slog.Int64("cursor", r.cursor))
		r.m.resume.WithLabelValues(provisioning.SyncReasonCursorPruned).Inc()
		r.cursorValid = false
		if _, err := provisioning.RequestSnapshot(ctx, r.h.pool, r.h.id, r.node, provisioning.SyncReasonCursorPruned, 0); err != nil {
			r.failed(ctx, "requesting a snapshot", err)
			return
		}
		r.link.poke()
		return
	}
	if err != nil {
		r.failed(ctx, "building a delta", err)
		return
	}
	if d == nil {
		return
	}
	ps := &agentv1.PeerSync{FromRevision: uint64(d.From), ToRevision: uint64(d.To), //nolint:gosec // revisions are >= 0 (CHECK)
		Upsert: d.Upserts, Remove: d.Removes, Priority: d.Priority}
	if !r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA, from: d.From, to: d.To}, ps) {
		return
	}
	if err := provisioning.MarkSent(ctx, r.h.pool, r.h.id, r.node, d.To); err != nil {
		r.failed(ctx, "recording the sent revision", err)
	}
}

// sendContact sends an empty DELTA at the cursor (from = to = cursor, no
// peers) when a stream resumed by delta has nothing to send: the Agent
// answers OK with its SyncAck and counts it as the first sync contact.
func (r *syncRunner) sendContact(ctx context.Context) {
	cur := uint64(r.cursor) //nolint:gosec // revisions are >= 0 (CHECK)
	r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA, from: r.cursor, to: r.cursor},
		&agentv1.PeerSync{FromRevision: cur, ToRevision: cur})
}

// reusableFor reports whether a snapshot read earlier on this stream may be
// sent again for reason: not for a digest mismatch or an operator's
// request, which ask for a fresh read of the Core's state.
func reusableFor(reason string) bool {
	return reason != provisioning.SyncReasonDigestMismatch && reason != provisioning.SyncReasonAdmin
}

// startSnapshot starts the transfer of the node's snapshot and reports
// whether it did (or failed and backed off); false: the per-node build
// limit holds it back until r.snapshotAt. The snapshot read last on this
// stream is sent again without a new read while the desired revision is
// its target; otherwise the node's state is read, at most once per
// provisioning.SnapshotStartInterval per node (database clock; the first
// snapshot of a sync row is never held back). A retried transfer of
// identical content at the same target keeps its snapshot ID, so the Agent
// resumes after the chunks it stored.
func (r *syncRunner) startSnapshot(ctx context.Context, row *provisioning.SyncRow) bool {
	if time.Now().Before(r.snapshotAt) {
		return false
	}
	reason := provisioning.SyncReasonCursorUnknown
	if row.FullRequestedReason != nil {
		reason = *row.FullRequestedReason
	}
	snap, reused := r.built, true
	if snap == nil || snap.Target != row.DesiredRevision || !reusableFor(reason) {
		snap, reused = nil, false
		wait, err := provisioning.SnapshotWait(ctx, r.h.pool, r.node, r.h.snapshotEvery)
		if err != nil {
			r.failed(ctx, "reading the snapshot rate limit", err)
			return true
		}
		if wait > 0 {
			if r.snapshotAt.IsZero() {
				r.m.builds.WithLabelValues("rate_limited").Inc()
				r.log.InfoContext(ctx, "snapshot held back by the per-node rate limit", slog.String("reason", reason),
					slog.Duration("wait", wait))
			}
			r.snapshotAt = time.Now().Add(wait)
			return false
		}
	}
	r.snapshotAt = time.Time{}
	if !reused {
		var ok bool
		if snap, ok = r.buildSnapshot(ctx); !ok {
			return true
		}
	}
	return r.beginTransfer(ctx, row, snap, reason, reused)
}

// buildSnapshot reads the node's snapshot, sealing and reading again while
// changes keep arriving.
func (r *syncRunner) buildSnapshot(ctx context.Context) (*provisioning.Snapshot, bool) {
	var snap *provisioning.Snapshot
	var err error
	for attempt := 1; ; attempt++ {
		snap, err = provisioning.BuildSnapshot(ctx, r.h.pool, r.node)
		if !errors.Is(err, provisioning.ErrPendingChanges) || attempt == maxSnapshotAttempts {
			break
		}
		if _, err = provisioning.SealPending(ctx, r.h.pool, r.node); err != nil {
			break
		}
	}
	if err == nil && snap.Target == 0 {
		// A target of 0 would read as "no sync state" on the Agent: move
		// the row to revision 1 (the empty initial state) and read again.
		if _, err = provisioning.EnsureFirstRevision(ctx, r.h.pool, r.h.id, r.node); err == nil {
			snap, err = provisioning.BuildSnapshot(ctx, r.h.pool, r.node)
		}
		if err == nil && snap.Target == 0 {
			err = errors.New("snapshot target still 0")
		}
	}
	r.m.builds.WithLabelValues("built").Inc()
	if err != nil {
		r.failed(ctx, "building a snapshot", err)
		return nil, false
	}
	r.built = snap
	return snap, true
}

// beginTransfer records the snapshot's start and sends its first message.
func (r *syncRunner) beginTransfer(ctx context.Context, row *provisioning.SyncRow, snap *provisioning.Snapshot, reason string,
	reused bool,
) bool {
	var id uuid.UUID
	var err error
	resumed := row.SnapshotID != nil && row.SnapshotTarget != nil && *row.SnapshotTarget == snap.Target &&
		row.SnapshotRevision < snap.Target && provisioning.SnapshotMatches(*row.SnapshotID, snap)
	if resumed {
		id = *row.SnapshotID
	} else if id, err = provisioning.NewSnapshotID(snap); err != nil {
		r.failed(ctx, "making a snapshot ID", err)
		return true
	}
	startedAt, err := provisioning.RecordSnapshotStart(ctx, r.h.pool, r.h.id, r.node, id, snap.Target, reason)
	if err != nil {
		r.failed(ctx, "recording the snapshot", err)
		return true
	}
	asOf := snap.BuiltAt
	if reused {
		r.m.builds.WithLabelValues("reused").Inc()
		// The desired revision is still the target: the content is current
		// as of this start.
		asOf = startedAt
	}
	if id != r.chunksID {
		r.chunksID, r.chunksHigh = id, 0
	}
	r.transfer = &snapTransfer{snap: snap, id: id, reason: reason, removesUpTo: snap.Target, asOf: asOf}
	r.m.snapshots.WithLabelValues(reason).Inc()
	r.log.InfoContext(ctx, "snapshot transfer started", slog.String("snapshot_id", id.String()), slog.String("reason", reason),
		slog.Int64("target_revision", snap.Target), slog.Int("entries", snap.Entries), slog.Int("chunks", len(snap.Chunks)),
		slog.Bool("resumed", resumed), slog.Bool("reused", reused))
	r.stepTransfer(ctx, row)
	return true
}

// sendHeldRemoves sends, while a snapshot is held back, the enforcement
// removes sealed above heldRemovesUpTo as REMOVE_ONLY.
func (r *syncRunner) sendHeldRemoves(ctx context.Context, row *provisioning.SyncRow) {
	for range heldRemoveReads {
		if row.DesiredRevision <= r.heldRemovesUpTo {
			return
		}
		removes, upTo, err := provisioning.BuildPriorityRemoves(ctx, r.h.pool, r.node, r.heldRemovesUpTo)
		if err != nil {
			r.failed(ctx, "reading enforcement removes", err)
			return
		}
		if len(removes) > 0 {
			r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY, to: upTo},
				&agentv1.PeerSync{Remove: removes, Priority: 1})
			return
		}
		r.heldRemovesUpTo = max(r.heldRemovesUpTo, upTo)
	}
	r.retryAt = time.Now() // a long log: continue on the next tick
}

// sendRemovesAhead sends, when the node is more than one delta behind (a
// backlog such as the first installation of 65,000 fleet peers: 16 deltas
// of MaxDeltaRevisions, ADR-0048 Phase 3 plan section 3 item 2), the
// enforcement removes sealed beyond the next delta's range as one
// REMOVE_ONLY before that delta, so a revocation never waits for the
// deltas sealed before it. Removes up to heldRemovesUpTo went out already
// (its ack raises it); a range without enforcement removes raises it too.
// It reads at most heldRemoveReads ranges per step and reports whether it
// sent a message (or failed and backed off). A node within one delta of
// its desired revision is unaffected: the delta carries the removes.
func (r *syncRunner) sendRemovesAhead(ctx context.Context, row *provisioning.SyncRow) bool {
	above := max(r.heldRemovesUpTo, r.cursor+provisioning.MaxDeltaRevisions)
	for range heldRemoveReads {
		if row.DesiredRevision <= above {
			return false
		}
		removes, upTo, err := provisioning.BuildPriorityRemoves(ctx, r.h.pool, r.node, above)
		if err != nil {
			r.failed(ctx, "reading enforcement removes", err)
			return true
		}
		if len(removes) > 0 {
			r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY, to: upTo},
				&agentv1.PeerSync{Remove: removes, Priority: 1})
			return true
		}
		r.heldRemovesUpTo = max(r.heldRemovesUpTo, upTo)
		above = upTo
	}
	return false // a long log: the delta goes now, the next step reads on
}

// removesDuringBackoff sends, while the runner backs off, the enforcement
// removes not yet sent as one REMOVE_ONLY, at most once per
// syncBackoffRemoveEvery: a backoff (a failing store, a contract
// violation) delays a revocation by at most that long. Its answer is no
// progress, so it never ends the backoff, and a FAILED_PRECONDITION to it
// is a violation; an Agent cannot turn it into a loop.
func (r *syncRunner) removesDuringBackoff(ctx context.Context) {
	now := time.Now()
	if r.inflight != nil || r.superseded || now.Before(r.backoffRemovesAt) {
		return
	}
	r.backoffRemovesAt = now.Add(syncBackoffRemoveEvery)
	if _, err := provisioning.SealPending(ctx, r.h.pool, r.node); err != nil {
		r.failed(ctx, "sealing node changes", err)
		return
	}
	row, err := provisioning.GetSyncRow(ctx, r.h.pool, r.node)
	if err == nil && row == nil {
		err = provisioning.ErrNodeNotSynced
	}
	if err != nil {
		r.failed(ctx, "reading the sync row", err)
		return
	}
	above := r.heldRemovesUpTo
	switch {
	case r.transfer != nil:
		above = r.transfer.removesUpTo
	case r.cursorValid:
		above = max(above, r.cursor)
	}
	if row.DesiredRevision <= above {
		return
	}
	removes, upTo, err := provisioning.BuildPriorityRemoves(ctx, r.h.pool, r.node, above)
	if err != nil {
		r.failed(ctx, "reading enforcement removes", err)
		return
	}
	if len(removes) == 0 {
		if r.transfer != nil {
			r.transfer.removesUpTo = max(r.transfer.removesUpTo, upTo)
		} else {
			r.heldRemovesUpTo = max(r.heldRemovesUpTo, upTo)
		}
		return
	}
	r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY, to: upTo},
		&agentv1.PeerSync{Remove: removes, Priority: 1})
}

// stepTransfer sends the transfer's next message, after any enforcement
// removes sealed above its target.
func (r *syncRunner) stepTransfer(ctx context.Context, row *provisioning.SyncRow) {
	tr := r.transfer
	if row.DesiredRevision > tr.removesUpTo {
		removes, upTo, err := provisioning.BuildPriorityRemoves(ctx, r.h.pool, r.node, tr.removesUpTo)
		if err != nil {
			r.failed(ctx, "reading enforcement removes", err)
			return
		}
		if len(removes) > 0 {
			r.send(ctx, &syncCmd{mode: agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY, to: upTo},
				&agentv1.PeerSync{Remove: removes, Priority: 1})
			return
		}
		tr.removesUpTo = upTo
	}
	target := uint64(tr.snap.Target)     //nolint:gosec // revisions are >= 0 (CHECK)
	count := uint32(len(tr.snap.Chunks)) //nolint:gosec // bounded by the node's peers
	ps := &agentv1.PeerSync{SnapshotId: tr.id.String(), ToRevision: target, ChunkCount: count}
	c := &syncCmd{to: tr.snap.Target}
	switch {
	case !tr.begun:
		c.mode = agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN
	case tr.next < len(tr.snap.Chunks):
		c.mode = agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK
		c.chunk = tr.next
		chunk := tr.snap.Chunks[tr.next]
		ps.ChunkIndex = uint32(tr.next) //nolint:gosec // < count
		ps.Upsert, ps.Remove = chunk.Upserts, chunk.Removes
	default:
		c.mode = agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END
	}
	r.send(ctx, c, ps)
}

// onResult handles the answer to the PeerSync in flight.
func (r *syncRunner) onResult(ctx context.Context, res *agentv1.CommandResult) {
	c := r.inflight
	if c == nil || res.GetCommandId() != c.id {
		r.m.acks.WithLabelValues("late").Inc()
		return
	}
	r.inflight = nil
	r.link.clear()
	ack := res.GetSyncAck()
	valid := ack != nil && provisioning.SameNode(ack.GetNodeId(), r.node) && ack.GetDurableRevision() <= math.MaxInt64
	switch res.GetStatus() {
	case agentv1.CommandStatus_COMMAND_STATUS_OK:
		if !valid {
			r.invalid(ctx, c, "the SyncAck is missing, for another node or out of range")
			return
		}
		r.m.acks.WithLabelValues("ok").Inc()
		r.onAck(ctx, c, ack)
	case agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION:
		if c.mode != agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA && c.mode != agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY &&
			r.transfer != nil {
			// A chunk without BEGIN, or END with a chunk missing: send the
			// transfer again from SNAPSHOT_BEGIN, which says how many
			// chunks the Agent holds, after a backoff that doubles until
			// progress.
			r.m.acks.WithLabelValues("failed_precondition").Inc()
			r.transfer.begun = false
			r.retryDelay = min(max(2*r.retryDelay, syncRetryMin), syncRetryMax)
			r.backoff(r.retryDelay)
			return
		}
		if !valid {
			r.invalid(ctx, c, "FAILED_PRECONDITION without a valid SyncAck")
			return
		}
		if c.mode == agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY {
			// REMOVE_ONLY is accepted at any cursor.
			r.invalid(ctx, c, "FAILED_PRECONDITION for REMOVE_ONLY")
			return
		}
		if c.mode == agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA && int64(ack.GetDurableRevision()) == c.from { //nolint:gosec // checked against MaxInt64
			// "Your from_revision is not my cursor" while reporting exactly
			// that cursor: no disagreement, a contract violation.
			r.invalid(ctx, c, "FAILED_PRECONDITION for a delta that starts at the reported cursor")
			return
		}
		r.m.acks.WithLabelValues("failed_precondition").Inc()
		// The Agent's cursor differs: decide again from it.
		r.log.InfoContext(ctx, "the Agent's cursor differs; resuming from it", slog.String("mode", modeLabel(c.mode)),
			slog.Uint64("agent_revision", ack.GetDurableRevision()), slog.Int64("cursor", r.cursor))
		r.transfer = nil
		r.resumeFromAck(ack)
	case agentv1.CommandStatus_COMMAND_STATUS_UNAVAILABLE, agentv1.CommandStatus_COMMAND_STATUS_INTERNAL:
		r.m.acks.WithLabelValues("unavailable").Inc()
		r.log.DebugContext(ctx, "the Agent could not store a PeerSync; retrying", slog.String("mode", modeLabel(c.mode)),
			slog.String("status", res.GetStatus().String()), slog.String("message", agentText(res.GetMessage())))
		// A snapshot message (SNAPSHOT_END while the Agent runs its local
		// engine reconcile, for example) continues with SNAPSHOT_BEGIN of
		// the same snapshot, which reports the chunks stored; anything else
		// goes out again as it was, after the backoff.
		if r.transfer != nil && c.mode != agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA &&
			c.mode != agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY {
			r.transfer.begun = false
		}
		r.retryDelay = min(max(2*r.retryDelay, syncRetryMin), syncRetryMax)
		r.backoff(r.retryDelay)
	case agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT:
		r.m.acks.WithLabelValues("invalid_argument").Inc()
		r.log.WarnContext(ctx, "the Agent refused a PeerSync as invalid; backing off", slog.String("mode", modeLabel(c.mode)))
		r.log.DebugContext(ctx, "PeerSync refusal", slog.String("message", agentText(res.GetMessage())))
		r.transfer = nil
		r.resync = true
		r.backoff(syncInvalidBackoff)
	default:
		r.invalid(ctx, c, "unspecified status")
	}
}

// resumeFromAck decides again from the cursor in an answer that did not
// move the node forward. Such resumes back off (1 s doubling to 30 s, reset
// by progress), so an Agent that keeps answering this way cannot make the
// gateway read and resend at round-trip speed.
func (r *syncRunner) resumeFromAck(ack *agentv1.SyncAck) {
	r.needResume = &provisioning.SyncReport{Durable: ack.GetDurableRevision(), FromAck: true}
	r.resumeDelay = min(max(2*r.resumeDelay, syncRetryMin), syncRetryMax)
	r.backoff(r.resumeDelay)
}

// advanced is real progress of the node: a recorded delta ack or a
// committed snapshot. It resets both backoffs.
func (r *syncRunner) advanced() {
	r.retryDelay, r.resumeDelay = 0, 0
}

// invalid handles an answer that breaks the contract: counted, logged and
// backed off for a minute; the transfer is rebuilt afterwards.
func (r *syncRunner) invalid(ctx context.Context, c *syncCmd, why string) {
	r.m.acks.WithLabelValues("invalid").Inc()
	r.log.WarnContext(ctx, "invalid answer to a PeerSync; backing off", slog.String("mode", modeLabel(c.mode)), slog.String("why", why))
	r.transfer = nil
	r.resync = true
	r.backoff(syncInvalidBackoff)
}

// onAck applies an OK SyncAck.
func (r *syncRunner) onAck(ctx context.Context, c *syncCmd, ack *agentv1.SyncAck) {
	durable := int64(ack.GetDurableRevision()) //nolint:gosec // checked against MaxInt64
	tr := r.transfer
	switch c.mode {
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_DELTA:
		if durable < c.to {
			// OK means "stored up to to_revision": a lower cursor is no
			// progress claimed as success, a contract violation.
			r.invalid(ctx, c, "OK for a delta with a cursor below its to_revision")
			return
		}
		if durable > c.to {
			// A delta at or below the Agent's cursor is acknowledged
			// without change, with its cursor: decide again from it
			// (adopted up to desired_revision, node_mismatch above),
			// after a backoff that doubles until progress.
			r.resumeFromAck(ack)
			return
		}
		r.contact = false
		if c.from == c.to {
			// The empty contact DELTA: the cursor does not move, so it is
			// no progress (the backoff stays).
			r.cursorValid = true
			return
		}
		ok, err := provisioning.RecordDeltaAck(ctx, r.h.pool, r.h.id, r.node, c.from, c.to)
		r.cursor = c.to // the Agent stored it either way
		if err != nil {
			r.failed(ctx, "recording a delta ack", err)
			r.needResume = &provisioning.SyncReport{Durable: ack.GetDurableRevision(), FromAck: true}
			return
		}
		if !ok {
			// The recorded cursor was not the delta's start: take the
			// Agent's (a lost ack is adopted, a regression snapshots).
			r.resumeFromAck(ack)
			return
		}
		r.cursorValid = true
		r.advanced()
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_REMOVE_ONLY:
		if tr != nil {
			tr.removesUpTo = max(tr.removesUpTo, c.to)
		} else {
			r.heldRemovesUpTo = max(r.heldRemovesUpTo, c.to)
		}
		// The cursor does not move: no progress, the backoff stays.
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_BEGIN, agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK:
		if tr == nil || ack.GetSnapshotId() != tr.id.String() || int(ack.GetChunksStored()) > len(tr.snap.Chunks) {
			r.invalid(ctx, c, "the SyncAck names another snapshot or more chunks than it has")
			return
		}
		n := int(ack.GetChunksStored())
		if c.mode == agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_CHUNK && n <= c.chunk {
			// OK for chunk i means at least chunks 0..i are stored.
			r.invalid(ctx, c, "OK for a snapshot chunk that the SyncAck does not count as stored")
			return
		}
		tr.begun = true
		tr.next = n // fewer than before: the Agent dropped its staging
		if n > r.chunksHigh {
			// More chunks of this snapshot stored than ever on this
			// stream: progress of the transfer (its retry delay only).
			r.chunksHigh = n
			r.progressed()
		}
	case agentv1.PeerSyncMode_PEER_SYNC_MODE_SNAPSHOT_END:
		if tr == nil || ack.GetSnapshotId() != tr.id.String() {
			r.invalid(ctx, c, "the SyncAck names another snapshot")
			return
		}
		if durable != tr.snap.Target {
			// A committed snapshot is answered at its target (also when
			// it was committed before): any other cursor with OK is a
			// contract violation.
			r.invalid(ctx, c, "OK for SNAPSHOT_END with a cursor other than its target")
			return
		}
		r.transfer = nil
		r.cursor = durable
		r.cursorValid = true
		r.matched = nil
		ok, err := provisioning.RecordSnapshotDone(ctx, r.h.pool, r.h.id, r.node, tr.id, tr.snap.Target, tr.asOf)
		if err != nil || !ok {
			if err != nil {
				r.failed(ctx, "recording a snapshot", err)
				r.needResume = &provisioning.SyncReport{Durable: ack.GetDurableRevision(), FromAck: true}
				return
			}
			r.resumeFromAck(ack)
			return
		}
		r.log.InfoContext(ctx, "snapshot stored by the Agent", slog.String("snapshot_id", tr.id.String()),
			slog.String("reason", tr.reason), slog.Int64("revision", durable))
		r.advanced()
	default:
		r.invalid(ctx, c, "answer to an unknown mode")
	}
}

// onStatus handles a cursor report after the join (every 60 s, and after
// each snapshot commit). A report for another node is a contract violation:
// counted, and the runner backs off a minute.
func (r *syncRunner) onStatus(ctx context.Context, st *agentv1.SyncStatus) {
	if !provisioning.SameNode(st.GetNodeId(), r.node) {
		r.violation(ctx, "sync_status")
		r.backoff(syncInvalidBackoff)
		return
	}
	storeChanged := false
	if r.store != nil {
		id, err := uuid.Parse(st.GetStoreId())
		storeChanged = err != nil || id != *r.store
	}
	idle := r.inflight == nil && r.transfer == nil
	if storeChanged || (idle && st.GetDurableRevision() != uint64(r.cursor)) { //nolint:gosec // cursor >= 0
		r.needResume = reportOf(st)
		r.status = nil
		return
	}
	r.status = st
}

// checkDigest compares the Agent's desired-set digest with the Core's when
// both are at the node's desired revision and nothing is on the way; a
// mismatch requests a digest_mismatch snapshot (at most one per
// DigestRepairInterval).
func (r *syncRunner) checkDigest(ctx context.Context, row *provisioning.SyncRow) {
	st := r.status
	if st == nil || r.inflight != nil || r.transfer != nil {
		return
	}
	reported := int64(st.GetDurableRevision()) //nolint:gosec // equal to the cursor (onStatus)
	if reported != r.cursor || r.cursor != row.DurableRevision || row.DurableRevision != row.DesiredRevision {
		return
	}
	r.status = nil
	if r.matchedRev == reported && r.matched != nil && bytes.Equal(r.matched, st.GetDesiredDigest()) {
		return
	}
	dg, err := provisioning.NodeDigest(ctx, r.h.pool, r.node)
	if err != nil {
		r.failed(ctx, "computing the desired-set digest", err)
		return
	}
	if dg.Pending || dg.Revision != reported {
		return // changes are on the way; the next report is checked
	}
	if bytes.Equal(dg.Digest[:], st.GetDesiredDigest()) && uint32(dg.Count) == st.GetDesiredCount() { //nolint:gosec // count of peers
		r.m.digests.WithLabelValues("match").Inc()
		r.matched, r.matchedRev = bytes.Clone(dg.Digest[:]), reported
		return
	}
	r.m.digests.WithLabelValues("mismatch").Inc()
	r.log.WarnContext(ctx, "the Agent's desired set differs from the Core's; requesting a snapshot",
		slog.Int64("revision", reported), slog.Int("core_count", dg.Count), slog.Uint64("agent_count", uint64(st.GetDesiredCount())))
	ok, err := provisioning.RequestSnapshot(ctx, r.h.pool, r.h.id, r.node, provisioning.SyncReasonDigestMismatch, provisioning.DigestRepairInterval)
	if err != nil {
		r.failed(ctx, "requesting a snapshot", err)
		return
	}
	if ok {
		r.link.poke()
	}
}

// agentText makes node-supplied text safe for a debug log line.
func agentText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
	if len(s) > maxLoggedAgentText {
		s = strings.ToValidUTF8(s[:maxLoggedAgentText], "")
	}
	return s
}

// onRequest serves an Agent's SyncRequest: a snapshot, rate-limited per
// node in the database (provisioning.AgentRequestInterval).
func (r *syncRunner) onRequest(ctx context.Context, req *agentv1.SyncRequest) {
	ok, err := provisioning.RequestSnapshot(ctx, r.h.pool, r.h.id, r.node, provisioning.SyncReasonAgentRequest,
		provisioning.AgentRequestInterval)
	if err != nil {
		r.failed(ctx, "requesting a snapshot", err)
		return
	}
	if !ok {
		r.m.requests.WithLabelValues("rate_limited").Inc()
		return
	}
	r.m.requests.WithLabelValues("accepted").Inc()
	r.log.InfoContext(ctx, "the Agent requested a snapshot", slog.String("reason", requestReason(req.GetReason())))
}

// requestReason is a SyncRequest reason as a bounded label.
func requestReason(r agentv1.SyncRequestReason) string {
	switch r {
	case agentv1.SyncRequestReason_SYNC_REQUEST_REASON_SNAPSHOT_INVALID:
		return "snapshot_invalid"
	case agentv1.SyncRequestReason_SYNC_REQUEST_REASON_STORE_CORRUPT:
		return "store_corrupt"
	case agentv1.SyncRequestReason_SYNC_REQUEST_REASON_UNSPECIFIED:
	}
	return "unspecified"
}
