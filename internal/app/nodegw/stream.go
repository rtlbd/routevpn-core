package nodegw

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/netip"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/usage"
)

// Stream timing.
const (
	// dispatchInterval is how often pending commands are claimed for the
	// nodes connected to this gateway.
	dispatchInterval = 250 * time.Millisecond
	// refreshInterval re-confirms open streams in the database and
	// re-authenticates their certificates (revocation closes the stream).
	refreshInterval = 20 * time.Second
	sendQueue       = 64
	claimBatch      = 100
)

// HandshakeRecorder records handshake telemetry (*sessions.Service).
type HandshakeRecorder interface {
	Observe(ctx context.Context, nodeID uuid.UUID, hs []sessions.Handshake) (int, error)
}

// UsageRecorder records traffic counters (*usage.Service).
type UsageRecorder interface {
	Record(ctx context.Context, nodeID uuid.UUID, samples []usage.Sample) (int, error)
}

// streamSession is one node's open Connect stream.
type streamSession struct {
	nodeID uuid.UUID
	leaf   *x509.Certificate
	send   chan *agentv1.ConnectResponse
	ctx    context.Context
	cancel context.CancelCauseFunc
	// link connects the stream to its revision sync runner (sync.go).
	link *syncLink
	// syncing (guarded by hub.mu): the node syncs by revision on this
	// stream; mailbox peer commands are not sent to it.
	syncing bool
	// limits bound the revision sync events the node sends (the node's
	// buckets on this gateway, shared with its other streams).
	limits *eventLimits
}

var (
	errReplaced = errors.New("replaced by a newer stream from the same node")
	// errApplyFailed ends a stream whose engine apply results could not be
	// recorded: the Agent reconnects and sends its unconfirmed results
	// again (they are idempotent).
	errApplyFailed = errors.New("engine apply results not recorded; reconnect and send them again")
	// errSyncState ends a stream whose node sync membership could not be
	// read or ended (the database): the next stream tries again, so a node
	// never stays half-joined or keeps syncing after it should have left.
	errSyncState = errors.New("node sync state not read or not changed; reconnect")
)

// hub tracks this gateway's open streams and moves commands and results
// between them and the database.
type hub struct {
	id       string
	pool     *pgxpool.Pool
	nodes    NodeService
	sessions HandshakeRecorder
	usage    UsageRecorder
	log      *slog.Logger
	metrics  *metrics
	// refreshEvery defaults to refreshInterval (tests shorten it).
	refreshEvery time.Duration
	// syncEnabled: revision sync is on (NODE_SYNC_ENABLED).
	syncEnabled bool
	// snapshotEvery is the per-node snapshot build limit
	// (provisioning.SnapshotStartInterval; tests shorten it).
	snapshotEvery time.Duration
	// applyResults records engine apply results (provisioning.ApplyResults;
	// tests inject failures).
	applyResults func(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID,
		st *agentv1.PeerApplyStatus) (provisioning.ApplyOutcome, error)
	// nodeSyncs and leaveSync read and end a node's revision sync
	// (provisioning.NodeSyncs, provisioning.LeaveSync; tests inject
	// failures).
	nodeSyncs func(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (bool, error)
	leaveSync func(ctx context.Context, pool *pgxpool.Pool, gateway string, nodeID uuid.UUID) (bool, error)

	mu      sync.Mutex
	streams map[uuid.UUID]*streamSession
	limits  map[uuid.UUID]*eventLimits // per node, across its streams
}

func newHub(id string, pool *pgxpool.Pool, n NodeService, rec HandshakeRecorder, u UsageRecorder, log *slog.Logger, m *metrics) *hub {
	return &hub{id: id, pool: pool, nodes: n, sessions: rec, usage: u, log: log, metrics: m, refreshEvery: refreshInterval,
		snapshotEvery: provisioning.SnapshotStartInterval, applyResults: provisioning.ApplyResults,
		nodeSyncs: provisioning.NodeSyncs, leaveSync: provisioning.LeaveSync,
		streams: map[uuid.UUID]*streamSession{}, limits: map[uuid.UUID]*eventLimits{}}
}

func (h *hub) connected() []uuid.UUID {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]uuid.UUID, 0, len(h.streams))
	for id := range h.streams {
		ids = append(ids, id)
	}
	return ids
}

func (h *hub) open(ctx context.Context, nodeID uuid.UUID, leaf *x509.Certificate) (*streamSession, error) {
	// The marker first: a stream on another gateway is superseded (this one
	// wins), and refresh never sees this stream in the map before its marker.
	if _, err := h.pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = $2, stream_seen_at = now() WHERE node_id = $1`,
		nodeID, h.id); err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancelCause(ctx)
	s := &streamSession{nodeID: nodeID, leaf: leaf, send: make(chan *agentv1.ConnectResponse, sendQueue), ctx: sctx, cancel: cancel,
		link: newSyncLink()}
	h.mu.Lock()
	s.limits = h.limits[nodeID]
	if s.limits == nil {
		// Kept for the gateway's lifetime (a few hundred bytes per node
		// that ever connected), so a reconnect does not refill them.
		s.limits = newEventLimits(time.Now())
		h.limits[nodeID] = s.limits
	}
	old := h.streams[nodeID]
	h.streams[nodeID] = s
	h.metrics.streams.Set(float64(len(h.streams)))
	h.mu.Unlock()
	if old != nil {
		old.cancel(errReplaced)
	}
	return s, nil
}

func (h *hub) close(s *streamSession) {
	s.cancel(nil)
	h.mu.Lock()
	current := h.streams[s.nodeID] == s
	if current {
		delete(h.streams, s.nodeID)
	}
	h.metrics.streams.Set(float64(len(h.streams)))
	h.mu.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL
		WHERE node_id = $1 AND stream_gateway = $2`, s.nodeID, h.id); err != nil {
		h.log.Warn("clearing the stream marker failed", slog.String("node_id", s.nodeID.String()), slog.String("error", err.Error()))
	}
}

// closeAll ends every stream (shutdown), so GracefulStop can complete.
func (h *hub) closeAll() {
	h.mu.Lock()
	all := make([]*streamSession, 0, len(h.streams))
	for _, s := range h.streams {
		all = append(all, s)
	}
	h.mu.Unlock()
	for _, s := range all {
		s.cancel(errShuttingDown)
	}
}

var errShuttingDown = errors.New("gateway shutting down")

// run claims commands, wakes the sync runners and refreshes streams until
// ctx ends.
func (h *hub) run(ctx context.Context) {
	dispatch := time.NewTicker(dispatchInterval)
	defer dispatch.Stop()
	refresh := time.NewTicker(h.refreshEvery)
	defer refresh.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-dispatch.C:
			h.dispatch(ctx)
			h.syncTick(ctx)
		case <-refresh.C:
			h.refresh(ctx)
		}
	}
}

func (h *hub) dispatch(ctx context.Context) {
	ids := h.connected()
	if len(ids) == 0 {
		return
	}
	claimed, err := provisioning.ClaimCommands(ctx, h.pool, h.id, ids, claimBatch)
	if err != nil {
		if ctx.Err() == nil {
			h.log.Error("claiming agent commands failed", slog.String("error", err.Error()))
		}
		return
	}
	// Peer commands claimed for a node that syncs by revision are expired
	// instead of sent: their jobs retry and take the job fallback
	// (decision 28).
	dropped := map[uuid.UUID][]uuid.UUID{}
	for _, c := range claimed {
		var msg agentv1.ConnectResponse
		if err := proto.Unmarshal(c.Message, &msg); err != nil {
			h.log.Error("stored agent command is invalid", slog.String("command_id", c.ID.String()), slog.String("error", err.Error()))
			continue
		}
		h.mu.Lock()
		s := h.streams[c.NodeID]
		syncing := s != nil && s.syncing
		h.mu.Unlock()
		if s == nil {
			continue // disconnected meanwhile; the command expires and the job retries
		}
		if syncing && isLegacyPeerCommand(&msg) {
			dropped[c.NodeID] = append(dropped[c.NodeID], c.ID)
			continue
		}
		// Never block: one stalled Agent must not delay the others.
		select {
		case s.send <- &msg:
		case <-s.ctx.Done():
		default:
			h.log.Warn("agent stream send queue full; command will expire", slog.String("node_id", c.NodeID.String()),
				slog.String("command_id", c.ID.String()))
		}
	}
	for nodeID, ids := range dropped {
		n, err := provisioning.ExpireCommands(ctx, h.pool, nodeID, ids)
		if err != nil {
			if ctx.Err() == nil {
				h.log.Error("expiring mailbox peer commands of a sync node failed", slog.String("node_id", nodeID.String()),
					slog.String("error", err.Error()))
			}
			continue
		}
		h.metrics.sync.legacyDropped.Add(float64(n))
	}
}

func (h *hub) refresh(ctx context.Context) {
	h.mu.Lock()
	all := make([]*streamSession, 0, len(h.streams))
	for _, s := range h.streams {
		all = append(all, s)
	}
	h.mu.Unlock()
	var ok []uuid.UUID
	for _, s := range all {
		if _, err := h.nodes.Authenticate(ctx, s.leaf); err != nil {
			var ae *nodes.AuthError
			if errors.As(err, &ae) {
				h.log.Warn("closing agent stream: certificate no longer accepted", slog.String("node_id", s.nodeID.String()),
					slog.String("reason", ae.Reason))
				s.cancel(errors.New("client certificate no longer accepted"))
				continue
			}
			// Database trouble: keep the stream, try again next time.
		}
		ok = append(ok, s.nodeID)
	}
	if len(ok) == 0 {
		return
	}
	rows, err := h.pool.Query(ctx, `UPDATE vpn_node_status SET stream_seen_at = now() WHERE node_id = ANY($1) AND stream_gateway = $2
		RETURNING node_id`, ok, h.id)
	if err != nil {
		if ctx.Err() == nil {
			h.log.Error("refreshing stream markers failed", slog.String("error", err.Error()))
		}
		return
	}
	mine, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		if ctx.Err() == nil {
			h.log.Error("refreshing stream markers failed", slog.String("error", err.Error()))
		}
		return
	}
	// A stream whose marker names another gateway (or none) was superseded:
	// the Agent connected elsewhere, or two opens raced. Close it; the Agent
	// reconnects if this was its live stream, and that open wins.
	held := map[uuid.UUID]bool{}
	for _, id := range mine {
		held[id] = true
	}
	for _, s := range all {
		if !held[s.nodeID] && slices.Contains(ok, s.nodeID) {
			h.log.Info("closing superseded agent stream", slog.String("node_id", s.nodeID.String()))
			s.cancel(errReplaced)
		}
	}
}

// Connect implements agentv1.AgentServiceServer.
func (s *server) Connect(stream grpc.BidiStreamingServer[agentv1.ConnectRequest, agentv1.ConnectResponse]) error {
	ctx := stream.Context()
	id := identityFrom(ctx)
	leaf := clientLeaf(ctx)
	if id == nil || leaf == nil {
		return status.Error(codes.Unauthenticated, "client certificate not accepted")
	}
	sess, err := s.hub.open(ctx, id.NodeID, leaf)
	if err != nil {
		return s.internal(ctx, err)
	}
	defer s.hub.close(sess)
	s.log.InfoContext(ctx, "agent stream opened", slog.String("node_id", id.NodeID.String()))
	// Whatever happened while the Agent was away is repaired now; jobs that
	// found the node offline rely on this.
	if err := s.reconcile(ctx, id.NodeID, provisioning.ReconcileNodeAgentConnected); err != nil {
		return s.internal(ctx, err)
	}

	// The sync runner is owned by this call: it stops with the stream and
	// is awaited before the stream marker is cleared.
	syncDone := make(chan struct{})
	go func() { defer close(syncDone); s.runSync(sess) }()
	defer func() { sess.cancel(nil); <-syncDone }()

	recvErr := make(chan error, 1)
	go func() { recvErr <- s.receive(sess, stream) }()

	for {
		select {
		case msg := <-sess.send:
			if err := stream.Send(msg); err != nil {
				return err
			}
		case err := <-recvErr:
			s.log.InfoContext(ctx, "agent stream closed", slog.String("node_id", id.NodeID.String()))
			if err == nil || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		case <-sess.ctx.Done():
			cause := context.Cause(sess.ctx)
			s.log.InfoContext(ctx, "agent stream ended", slog.String("node_id", id.NodeID.String()), slog.Any("cause", cause))
			switch {
			case errors.Is(cause, errReplaced):
				return status.Error(codes.Aborted, errReplaced.Error())
			case errors.Is(cause, errShuttingDown):
				return status.Error(codes.Unavailable, errShuttingDown.Error())
			case errors.Is(cause, errApplyFailed):
				return status.Error(codes.Unavailable, errApplyFailed.Error())
			case errors.Is(cause, errSyncState):
				return status.Error(codes.Unavailable, errSyncState.Error())
			case cause != nil && !errors.Is(cause, context.Canceled):
				return status.Error(codes.Unauthenticated, cause.Error())
			}
			return nil
		}
	}
}

// receive handles messages from the Agent until the stream ends.
func (s *server) receive(sess *streamSession, stream grpc.BidiStreamingServer[agentv1.ConnectRequest, agentv1.ConnectResponse]) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := s.handleMessage(sess.ctx, sess, msg); err != nil {
			s.log.WarnContext(sess.ctx, "agent message rejected", slog.String("node_id", sess.nodeID.String()), slog.String("error", err.Error()))
		}
	}
}

// maxEndpointLen is the longest text form of an address without a zone (an
// IPv4-mapped IPv6 address written out in full).
const maxEndpointLen = 45

// endpointAddr parses PeerHandshake.endpoint_ip (ADR-0058 §2). It returns
// the zero Addr for "" and for anything a device cannot connect from over a
// network: a malformed or zoned value, and an unspecified, loopback,
// multicast or link-local address. The handshake counts either way.
// Private addresses are kept: a node can serve a private network. The value
// is personal data: it is never logged, nor is the reason it was dropped.
func endpointAddr(s string) netip.Addr {
	if s == "" || len(s) > maxEndpointLen {
		return netip.Addr{}
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() {
		return netip.Addr{}
	}
	return a
}

func (s *server) handleMessage(ctx context.Context, sess *streamSession, msg *agentv1.ConnectRequest) (err error) {
	nodeID := sess.nodeID
	defer func() {
		if p := recover(); p != nil {
			s.log.ErrorContext(ctx, "panic handling an agent message", slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
			err = errors.New("internal error")
		}
	}()
	switch b := msg.GetBody().(type) {
	case *agentv1.ConnectRequest_Result:
		s.metrics.streamMessages.WithLabelValues("result").Inc()
		// An answer to a PeerSync goes to the sync runner; a late one is
		// dropped. Everything else completes a mailbox command.
		if current, known := sess.link.owns(b.Result.GetCommandId()); known {
			if current {
				sess.link.deliver(ctx, syncInput{result: b.Result})
			} else {
				s.metrics.sync.acks.WithLabelValues("late").Inc()
			}
			return nil
		}
		return provisioning.CompleteCommand(ctx, s.hub.pool, nodeID, b.Result)
	case *agentv1.ConnectRequest_Event:
		switch e := b.Event.GetEvent().(type) {
		case *agentv1.Event_PeerHandshakes:
			s.metrics.streamMessages.WithLabelValues("peer_handshakes").Inc()
			list := e.PeerHandshakes.GetHandshakes()
			if len(list) > sessions.MaxBatch {
				return sessions.ErrBatchTooLarge
			}
			hs := make([]sessions.Handshake, 0, len(list))
			for _, h := range list {
				id, err := uuid.Parse(h.GetPeerId())
				if err != nil || h.GetLatestHandshake() == nil {
					continue
				}
				hs = append(hs, sessions.Handshake{PeerID: id, At: h.GetLatestHandshake().AsTime(), IP: endpointAddr(h.GetEndpointIp())})
			}
			probes, err := s.probePeers(ctx, nodeID, len(hs))
			if err != nil {
				return err
			}
			hs = slices.DeleteFunc(hs, func(h sessions.Handshake) bool { return probes[h.PeerID] })
			_, err = s.hub.sessions.Observe(ctx, nodeID, hs)
			return err
		case *agentv1.Event_PeerUsage:
			s.metrics.streamMessages.WithLabelValues("peer_usage").Inc()
			list := e.PeerUsage.GetSamples()
			if len(list) > usage.MaxBatch {
				return usage.ErrBatchTooLarge
			}
			samples := make([]usage.Sample, 0, len(list))
			for _, u := range list {
				id, err := uuid.Parse(u.GetPeerId())
				if err != nil {
					continue
				}
				samples = append(samples, usage.Sample{PeerID: id, RxBytes: u.GetRxBytes(), TxBytes: u.GetTxBytes(),
					Epoch: u.GetEpoch(), Sequence: u.GetSequence()})
			}
			probes, err := s.probePeers(ctx, nodeID, len(samples))
			if err != nil {
				return err
			}
			samples = slices.DeleteFunc(samples, func(u usage.Sample) bool { return probes[u.PeerID] })
			_, err = s.hub.usage.Record(ctx, nodeID, samples)
			return err
		case *agentv1.Event_EngineRestarted:
			s.metrics.streamMessages.WithLabelValues("engine_restarted").Inc()
			if s.hub.isSyncing(sess) {
				return nil // the Agent restores its engine from its store
			}
			return s.reconcile(ctx, nodeID, provisioning.ReconcileNodeEngineRestarted)
		case *agentv1.Event_PeerDrift:
			s.metrics.streamMessages.WithLabelValues("peer_drift").Inc()
			if s.hub.isSyncing(sess) {
				return nil // the Agent reconciles its engine against its store itself
			}
			return s.reconcile(ctx, nodeID, provisioning.ReconcileNodePeerDrift)
		case *agentv1.Event_SyncStatus:
			s.metrics.streamMessages.WithLabelValues("sync_status").Inc()
			if !s.allowEvent(sess, eventSyncStatus, 1) {
				return nil
			}
			sess.link.deliver(ctx, syncInput{status: e.SyncStatus})
			return nil
		case *agentv1.Event_PeerApply:
			s.metrics.streamMessages.WithLabelValues("peer_apply").Inc()
			if !s.allowEvent(sess, eventPeerApply, min(len(e.PeerApply.GetResults()), provisioning.MaxApplyResults)) {
				return nil
			}
			return s.applyResults(ctx, sess, e.PeerApply)
		case *agentv1.Event_SyncRequest:
			s.metrics.streamMessages.WithLabelValues("sync_request").Inc()
			if !s.allowEvent(sess, eventSyncRequest, 1) {
				return nil
			}
			// Served by the sync runner, after the cursor report before it.
			sess.link.deliver(ctx, syncInput{request: e.SyncRequest})
			return nil
		}
	}
	s.metrics.streamMessages.WithLabelValues("unknown").Inc()
	return errors.New("empty or unknown message")
}

func (s *server) reconcile(ctx context.Context, nodeID uuid.UUID, reason string) error {
	return provisioning.EnqueueReconcileNodeDebounced(ctx, s.hub.pool, nodeID, reason, provisioning.ReconcileDebounce)
}

// streamInterceptor authenticates streaming calls like unary ones.
func (s *server) streamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	start := time.Now()
	method := shortMethod(info.FullMethod)
	ctx := audit.WithLocation(ss.Context(), s.auditLocation)
	defer func() {
		if p := recover(); p != nil {
			s.log.ErrorContext(ctx, "panic in gRPC stream handler", slog.String("method", method), slog.Any("panic", p),
				slog.String("stack", string(debug.Stack())))
			err = status.Error(codes.Internal, "internal error")
		}
		code := status.Code(err)
		s.metrics.requests.WithLabelValues(method, code.String()).Inc()
		s.metrics.duration.WithLabelValues(method).Observe(time.Since(start).Seconds())
	}()
	if info.FullMethod != agentv1.AgentService_Connect_FullMethodName {
		return status.Error(codes.Unimplemented, "unknown stream")
	}
	leaf := clientLeaf(ctx)
	if leaf == nil {
		return status.Error(codes.Unauthenticated, "a client certificate is required")
	}
	actx, cancel := context.WithTimeout(ctx, callTimeout)
	id, err := s.nodes.Authenticate(actx, leaf)
	cancel()
	if err != nil {
		var ae *nodes.AuthError
		if errors.As(err, &ae) {
			s.log.WarnContext(ctx, "node certificate rejected", slog.String("reason", ae.Reason), slog.String("method", method))
			return status.Error(codes.Unauthenticated, "client certificate not accepted")
		}
		return s.internal(ctx, err)
	}
	return handler(srv, &authedStream{ServerStream: ss, ctx: context.WithValue(ctx, identityKey{}, id)})
}

type authedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (a *authedStream) Context() context.Context { return a.ctx }

// probePeers returns the IDs of the node's permanent probe peers (ADR-0039)
// when a report holds any samples. Their handshakes and usage are the
// worker's probe, not a customer's: left in, they would count as foreign
// peers (and the usage alert would fire for every node).
func (s *server) probePeers(ctx context.Context, nodeID uuid.UUID, samples int) (map[uuid.UUID]bool, error) {
	if samples == 0 {
		return nil, nil
	}
	return provisioning.ProbePeerIDs(ctx, s.hub.pool, nodeID)
}

// applyResults applies the node's engine apply results
// (provisioning.ApplyResults) and records the metrics after the commit. A
// message that breaks the contract (another node's, too many results) is
// dropped and counted. Any other failure (the database) ends the stream:
// the Agent counts results as delivered once sent, so they would be lost;
// on its next stream it sends its unconfirmed results again.
func (s *server) applyResults(ctx context.Context, sess *streamSession, st *agentv1.PeerApplyStatus) error {
	m := s.metrics.sync
	nodeID := sess.nodeID
	out, err := s.hub.applyResults(ctx, s.hub.pool, s.hub.id, nodeID, st)
	switch {
	case errors.Is(err, provisioning.ErrApplyForeignNode):
		m.dropped.WithLabelValues("foreign_node").Add(float64(len(st.GetResults())))
	case errors.Is(err, provisioning.ErrApplyBatchTooLarge):
		m.dropped.WithLabelValues("too_many").Add(float64(len(st.GetResults())))
	case err != nil && ctx.Err() == nil:
		m.applyFailures.Inc()
		s.log.WarnContext(ctx, "recording engine apply results failed; ending the stream so the Agent sends them again",
			slog.String("node_id", nodeID.String()), slog.String("error", err.Error()))
		sess.cancel(errApplyFailed)
	}
	for reason, n := range out.Dropped {
		m.dropped.WithLabelValues(reason).Add(float64(n))
	}
	if err != nil {
		return err
	}
	for outcome, n := range map[string]int{"activated": out.Activated, "revoked": out.Revoked, "applied": out.Applied,
		"failed": out.Failed, "probe_installed": out.Probes} {
		if n > 0 {
			m.results.WithLabelValues(outcome).Add(float64(n))
		}
	}
	for _, v := range out.ReadySeconds {
		m.ready.WithLabelValues("sync").Observe(v)
	}
	for _, v := range out.ReadyFleetSeconds {
		m.ready.WithLabelValues("fleet").Observe(v)
	}
	for _, v := range out.RevokeSeconds {
		m.revoke.WithLabelValues("sync").Observe(v)
	}
	if out.Failed > 0 {
		s.log.DebugContext(ctx, "engine apply failures reported", slog.String("node_id", nodeID.String()), slog.Int("failed", out.Failed))
	}
	return nil
}
