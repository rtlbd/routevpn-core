package nodegw

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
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
	"github.com/rtlbd/routevpn-core/internal/nodes"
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
}

var errReplaced = errors.New("replaced by a newer stream from the same node")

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

	mu      sync.Mutex
	streams map[uuid.UUID]*streamSession
}

func newHub(id string, pool *pgxpool.Pool, n NodeService, rec HandshakeRecorder, u UsageRecorder, log *slog.Logger, m *metrics) *hub {
	return &hub{id: id, pool: pool, nodes: n, sessions: rec, usage: u, log: log, metrics: m, refreshEvery: refreshInterval,
		streams: map[uuid.UUID]*streamSession{}}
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
	s := &streamSession{nodeID: nodeID, leaf: leaf, send: make(chan *agentv1.ConnectResponse, sendQueue), ctx: sctx, cancel: cancel}
	h.mu.Lock()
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

// run claims commands and refreshes streams until ctx ends.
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
	for _, c := range claimed {
		var msg agentv1.ConnectResponse
		if err := proto.Unmarshal(c.Message, &msg); err != nil {
			h.log.Error("stored agent command is invalid", slog.String("command_id", c.ID.String()), slog.String("error", err.Error()))
			continue
		}
		h.mu.Lock()
		s := h.streams[c.NodeID]
		h.mu.Unlock()
		if s == nil {
			continue // disconnected meanwhile; the command expires and the job retries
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
		if err := s.handleMessage(sess.ctx, sess.nodeID, msg); err != nil {
			s.log.WarnContext(sess.ctx, "agent message rejected", slog.String("node_id", sess.nodeID.String()), slog.String("error", err.Error()))
		}
	}
}

func (s *server) handleMessage(ctx context.Context, nodeID uuid.UUID, msg *agentv1.ConnectRequest) (err error) {
	defer func() {
		if p := recover(); p != nil {
			s.log.ErrorContext(ctx, "panic handling an agent message", slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
			err = errors.New("internal error")
		}
	}()
	switch b := msg.GetBody().(type) {
	case *agentv1.ConnectRequest_Result:
		s.metrics.streamMessages.WithLabelValues("result").Inc()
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
				hs = append(hs, sessions.Handshake{PeerID: id, At: h.GetLatestHandshake().AsTime()})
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
			return s.reconcile(ctx, nodeID, provisioning.ReconcileNodeEngineRestarted)
		case *agentv1.Event_PeerDrift:
			s.metrics.streamMessages.WithLabelValues("peer_drift").Inc()
			return s.reconcile(ctx, nodeID, provisioning.ReconcileNodePeerDrift)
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
	ctx := ss.Context()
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
