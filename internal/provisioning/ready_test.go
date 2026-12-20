package provisioning

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// readyAgent applies every command: EnsurePeer at the requested
// generation, Reconcile with every desired peer applied. during, if set,
// runs while the command is "in flight" (in the caller's goroutine).
type readyAgent struct {
	during func()
}

func (a *readyAgent) Execute(_ context.Context, _ uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	if a.during != nil {
		a.during()
	}
	ok := agentv1.CommandStatus_COMMAND_STATUS_OK
	switch c := msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_EnsurePeer:
		return &agentv1.CommandResult{Status: ok, Result: &agentv1.CommandResult_EnsurePeer{
			EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: c.EnsurePeer.GetPeer().GetGeneration()}}}, nil
	case *agentv1.ConnectResponse_Reconcile:
		res := &agentv1.ReconcileResult{}
		for _, d := range c.Reconcile.GetDesired() {
			res.Applied = append(res.Applied, &agentv1.AppliedPeer{PeerId: d.GetPeerId(), Generation: d.GetGeneration()})
		}
		return &agentv1.CommandResult{Status: ok, Result: &agentv1.CommandResult_Reconcile{Reconcile: res}}, nil
	}
	return nil, fmt.Errorf("unexpected command %s", kind)
}

// readySamples returns the sample count and sum of
// routevpn_vpn_peer_ready_seconds for the path label (0, 0 if the series
// does not exist).
func readySamples(t *testing.T, reg *prometheus.Registry, path string) (uint64, float64) {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "routevpn_vpn_peer_ready_seconds" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "path" && l.GetValue() == path {
					return m.GetHistogram().GetSampleCount(), m.GetHistogram().GetSampleSum()
				}
			}
		}
	}
	return 0, 0
}

// createdAgo moves the peer's creation secs seconds into the past.
func createdAgo(t *testing.T, ctx context.Context, db *pgxpool.Pool, id uuid.UUID, secs int) {
	t.Helper()
	if _, err := db.Exec(ctx, `UPDATE vpn_peers SET created_at = now() - make_interval(secs => $2) WHERE id = $1`, id, secs); err != nil {
		t.Fatal(err)
	}
}

func runJob(t *testing.T, ctx context.Context, p *Provisioner, kind string, payload any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Handle(ctx, &queue.Job{ID: uuid.New(), Kind: kind, Payload: raw, Attempt: 1, MaxAttempts: 30}); err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
}

// TestPeerReadySecondsObservedOncePerActivation: each activation is
// observed once, on the database clock, under the path of the job that made
// it; repeated jobs, peers that were already active and an activation lost
// to a concurrent revocation are not observed.
func TestPeerReadySecondsObservedOncePerActivation(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	agent := &readyAgent{}
	reg := prometheus.NewRegistry()
	p, err := NewProvisioner(pool, agent, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}

	// Provision path: created 7 s ago, activated now.
	a := peerOn(t, pool, node, PeerProvisioning, 2, 0)
	createdAgo(t, ctx, pool, a, 7)
	runJob(t, ctx, p, KindProvisionPeer, peerJob{a, 1})
	if peerStatus(t, pool, a) != PeerActive {
		t.Fatal("peer a not activated")
	}
	n, sum := readySamples(t, reg, readyProvision)
	if n != 1 || sum < 7 || sum > 60 {
		t.Fatalf("provision: count %d, sum %v; want 1 sample of about 7 s", n, sum)
	}
	// The job again (a retry after a lost acknowledgement): nothing to do.
	runJob(t, ctx, p, KindProvisionPeer, peerJob{a, 1})
	if n, _ := readySamples(t, reg, readyProvision); n != 1 {
		t.Fatalf("repeated provision job observed again: count %d", n)
	}

	// Revoked while EnsurePeer was in flight: no activation, no sample.
	r := peerOn(t, pool, node, PeerProvisioning, 3, 0)
	agent.during = func() {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := RequestRevoke(ctx, tx, r, RevokeAdmin)
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	runJob(t, ctx, p, KindProvisionPeer, peerJob{r, 1})
	agent.during = nil
	if s := peerStatus(t, pool, r); s != PeerRevoking {
		t.Fatalf("peer r: %s", s)
	}
	if n, _ := readySamples(t, reg, readyProvision); n != 1 {
		t.Fatalf("superseded activation observed: count %d", n)
	}

	// Reconcile path: b is provisioning (created 3 s ago); a is active
	// already and must not be observed again.
	b := peerOn(t, pool, node, PeerProvisioning, 4, 0)
	createdAgo(t, ctx, pool, b, 3)
	reconcile := ReconcileNode{NodeID: node, Reason: ReconcileNodePeriodic}
	runJob(t, ctx, p, KindReconcileNode, reconcile)
	if peerStatus(t, pool, b) != PeerActive {
		t.Fatal("peer b not activated by the reconciliation")
	}
	n, sum = readySamples(t, reg, readyReconcile)
	if n != 1 || sum < 3 || sum > 60 {
		t.Fatalf("reconcile: count %d, sum %v; want 1 sample of about 3 s", n, sum)
	}
	runJob(t, ctx, p, KindReconcileNode, reconcile)
	if n, _ := readySamples(t, reg, readyReconcile); n != 1 {
		t.Fatalf("second reconciliation observed again: count %d", n)
	}
	if n, _ := readySamples(t, reg, readyProvision); n != 1 {
		t.Fatalf("reconciliation observed under provision: count %d", n)
	}
}

// TestPeerReadyMetricRegistration: the histogram is registered with the
// other provisioning metrics, a second Provisioner on one registry is
// reported, and its buckets are the shared connect latency buckets.
func TestPeerReadyMetricRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	p, err := NewProvisioner(nil, &readyAgent{}, logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewProvisioner(nil, &readyAgent{}, logger.Discard(), reg); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	if _, err := NewProvisioner(nil, &readyAgent{}, logger.Discard(), nil); err != nil {
		t.Fatalf("nil registerer: %v", err)
	}
	p.ready.WithLabelValues(readyProvision).Observe(1.5)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var bounds []float64
	for _, mf := range mfs {
		if mf.GetName() == "routevpn_vpn_peer_ready_seconds" {
			for _, b := range mf.GetMetric()[0].GetHistogram().GetBucket() {
				bounds = append(bounds, b.GetUpperBound())
			}
		}
	}
	if want := sessions.ConnectLatencyBuckets(); !slices.Equal(bounds, want) {
		t.Fatalf("buckets %v, want %v", bounds, want)
	}
}
