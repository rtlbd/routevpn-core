package nodeprobe

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// perRun bounds the probes of one run of the task (they run one after the
// other, each taking a few seconds).
const perRun = 4

// Task returns the worker's node_probe task: it probes the nodes that wait
// to be enabled, the nodes an operator asked to probe and, with every > 0,
// each enabled node every so often (the routine probe), records each
// outcome, and so enables the nodes whose probe succeeded.
func Task(svc *nodes.Service, p *Prober, interval, every time.Duration, log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "node_probe",
		Interval: interval,
		// A run probes up to perRun nodes one after the other, each within
		// its own budget; the interval alone (15 s by default) would cut
		// the first probe short.
		Timeout: perRun * p.budget(),
		Run: func(ctx context.Context) error {
			targets, err := svc.ProbeTargets(ctx, perRun, provisioning.StreamFreshness, every)
			if err != nil {
				return err
			}
			var errs []error
			for _, t := range targets {
				if err := ctx.Err(); err != nil {
					return err
				}
				errs = append(errs, probeOne(ctx, svc, p, t, log))
			}
			return errors.Join(errs...)
		},
	}
}

// budget is the longest one probe may take: the handshake and traffic stages,
// the Agent command that ensures the probe peer (and the one removing a
// replaced peer), and some slack.
func (p *Prober) budget() time.Duration {
	return durationOr(p.HandshakeTimeout, DefaultHandshakeTimeout) + durationOr(p.TrafficTimeout, DefaultTrafficTimeout) +
		2*provisioning.CommandTimeout + 10*time.Second
}

func probeOne(ctx context.Context, svc *nodes.Service, p *Prober, t *nodes.ProbeTarget, log *slog.Logger) error {
	started := time.Now()
	res := p.check(t)
	if res == nil {
		res = p.probe(ctx, t)
	}
	enabled, err := svc.RecordProbe(context.WithoutCancel(ctx), t.NodeID, nodes.ProbeOutcome{
		StartedAt: started, OK: res.OK, Stage: res.Stage, Error: res.Error, Duration: res.Duration,
	})
	attrs := []any{slog.String("node_id", t.NodeID.String()), slog.Bool("ok", res.OK), slog.String("stage", res.Stage),
		slog.Duration("duration", res.Duration), slog.Bool("requested", t.Requested), slog.Bool("routine", t.Routine)}
	switch {
	case err != nil:
		return err
	case enabled:
		log.InfoContext(ctx, "node enabled after a successful connection probe", attrs...)
	case res.OK:
		log.InfoContext(ctx, "node connection probe succeeded", attrs...)
	default:
		log.WarnContext(ctx, "node connection probe failed", append(attrs, slog.String("error", res.Error))...)
	}
	return nil
}

// probe runs one probe of t with the node's permanent probe peer, which it
// makes first if the node has none (ADR-0039).
func (p *Prober) probe(ctx context.Context, t *nodes.ProbeTarget) *Result {
	runCtx, cancel := context.WithTimeout(ctx, p.budget())
	defer cancel()
	peer, err := p.peerFor(runCtx, t)
	if err != nil {
		return &Result{Stage: StagePrepare, Error: oneLine(err.Error())}
	}
	target := Target{NodeID: t.NodeID, Host: t.PublicHost, Port: t.VPNPort, Engine: t.Engine,
		Address: ipam.ProbeAddress(t.Pool4), Peer: peer}
	if t.Pool6.IsValid() {
		target.AddressV6 = ipam.ProbeAddress(t.Pool6)
	}
	r := p.Run(runCtx, target)
	if r.PeerApplied {
		if err := p.Peers.MarkInstalled(context.WithoutCancel(ctx), peer.ID); err != nil && p.Log != nil {
			// The next reconciliation of the node marks it.
			p.Log.WarnContext(ctx, "could not record the probe peer as installed",
				slog.String("node_id", t.NodeID.String()), slog.String("error", err.Error()))
		}
	}
	return &r
}

// check refuses targets that cannot be probed, without touching the node.
func (p *Prober) check(t *nodes.ProbeTarget) *Result {
	fail := func(msg string) *Result { return &Result{Stage: StagePrepare, Error: msg} }
	switch {
	case p.URL == "":
		return fail("the connection probe is not configured (NODE_PROBE_URL or PUBLIC_URL)")
	case p.Peers == nil || p.Keys == nil:
		return fail("the connection probe has no peer store")
	case t.Engine == nil:
		return fail("the node has not reported its default engine")
	case t.FleetSetup && !t.Fleet:
		// A fleet setup installs one engine on the IPv4 fleet range and no
		// pool (ADR-0048 decision 55); anything else is not what was set
		// up, and enabling it would opt a wrong engine into the fleet.
		return fail("the node was set up as a fleet node, but its default engine's subnet " + t.Engine.IPv4Subnet.String() +
			" is not the IPv4 fleet range " + ipam.FleetIPv4.String() + " (or the node has a pool)")
	case !t.Pool4.IsValid():
		return fail("the node's default engine has no IPv4 address pool")
	case t.Engine.IPv4Subnet != t.Pool4:
		return fail("the engine's subnet " + t.Engine.IPv4Subnet.String() + " differs from the pool " + t.Pool4.String())
	case t.Pool6.IsValid() && t.Engine.IPv6Subnet != t.Pool6:
		// The scheduler does not use such an engine either (IPv6Mismatch).
		return fail("the engine's IPv6 subnet differs from the IPv6 pool " + t.Pool6.String())
	case t.Fleet && t.Engine.IPv6Subnet.IsValid() && !t.Pool6.IsValid():
		// A fleet engine with an IPv6 subnet needs a /128 for every peer
		// (ADR-0048 decision 9), and only the IPv6 fleet range gives one.
		return fail("the fleet engine's IPv6 subnet " + t.Engine.IPv6Subnet.String() + " is not the IPv6 fleet range")
	case t.ProbeAddressTaken:
		return fail("a peer holds the probe address " + ipam.ProbeAddress(t.Pool4).String())
	case !ipam.ProbeAddress(t.Pool4).IsValid():
		return fail("the pool " + t.Pool4.String() + " is too small for a probe address")
	}
	return nil
}
