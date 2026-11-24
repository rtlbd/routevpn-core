// Package worker is the composition root of the RouteVPN background worker
// process. Domain modules register their job handlers here as they are
// implemented (ProvisionPeer, RevokePeer, … — see docs/modules/).
package worker

import (
	"context"
	"errors"
	"log/slog"

	"github.com/routetechnologies/routevpn-core/internal/platform/buildinfo"
	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/database"
	"github.com/routetechnologies/routevpn-core/internal/platform/health"
	"github.com/routetechnologies/routevpn-core/internal/platform/ops"
	"github.com/routetechnologies/routevpn-core/internal/platform/queue"
	"github.com/routetechnologies/routevpn-core/internal/telemetry"
	"github.com/routetechnologies/routevpn-core/migrations"
)

// ServiceName identifies this process in logs, metrics and PostgreSQL.
const ServiceName = "routevpn-worker"

// RegisterHandlers registers every job handler. Phase 1 registers none: the
// queue engine is in place, and the worker performs lease recovery,
// retention and queue metrics. Domain handlers are added with their modules.
func RegisterHandlers(_ *queue.Registry) error {
	return nil
}

// RunnerConfig maps process configuration to queue runner configuration.
func RunnerConfig(cfg config.WorkerConfig) queue.RunnerConfig {
	return queue.RunnerConfig{
		WorkerID:        cfg.ID,
		Queues:          cfg.Queues,
		Concurrency:     cfg.Concurrency,
		PollInterval:    cfg.PollInterval,
		LeaseGrace:      cfg.LeaseGrace,
		ShutdownTimeout: cfg.ShutdownTimeout,
		ReaperInterval:  cfg.ReaperInterval,
		JobRetention:    cfg.JobRetention,
		Backoff:         queue.Backoff{Base: cfg.BackoffBase, Max: cfg.BackoffMax, Jitter: 0.2},
	}
}

// Run starts the worker and blocks until ctx is cancelled and shutdown completes.
func Run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	info := buildinfo.Get()
	reg := telemetry.NewRegistry("worker", info)

	pool, err := database.Connect(ctx, cfg, ServiceName, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	telemetry.RegisterPoolCollector(reg, pool)

	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		return err
	}
	// Refuse to process jobs against an outdated schema.
	if err := schema.Check(ctx); err != nil {
		return err
	}

	registry := queue.NewRegistry()
	if err := RegisterHandlers(registry); err != nil {
		return err
	}
	runner, err := queue.NewRunner(RunnerConfig(cfg.Worker), queue.NewStore(pool), registry, queue.NewMetrics(reg), log)
	if err != nil {
		return err
	}

	ready := health.NewReadiness(cfg.Readiness.CheckTimeout, log, reg)
	ready.Add("database", func(ctx context.Context) error { return database.Ping(ctx, pool) })
	ready.Add("schema", schema.Check)
	ready.Add("job_runner", runner.Healthy)

	opsSrv, err := ops.Listen(cfg.Ops.Addr, log, reg, ready)
	if err != nil {
		return err
	}

	log.Info("routevpn worker started",
		slog.String("env", string(cfg.Env)), slog.String("commit", info.Commit),
		slog.String("worker_id", cfg.Worker.ID))

	runnerCtx, stopRunner := context.WithCancel(ctx)
	defer stopRunner()
	opsCtx, stopOps := context.WithCancel(context.WithoutCancel(ctx))
	defer stopOps()

	runnerErr := make(chan error, 1)
	opsErr := make(chan error, 1)
	go func() { runnerErr <- runner.Run(runnerCtx) }()
	go func() { opsErr <- opsSrv.Serve(opsCtx) }()

	var runErr error
	select {
	case runErr = <-runnerErr:
		// Returns after ctx cancellation (graceful) or on failure.
		ready.SetDraining()
		stopOps()
		runErr = errors.Join(runErr, <-opsErr)
	case runErr = <-opsErr:
		// Ops server failed: without probes the worker is unmanageable, so
		// stop processing too (in-flight jobs are drained gracefully).
		log.Error("ops server stopped unexpectedly; stopping worker")
		ready.SetDraining()
		stopRunner()
		runErr = errors.Join(runErr, <-runnerErr, errors.New("ops server stopped unexpectedly"))
	}
	if runErr == nil {
		log.Info("routevpn worker stopped cleanly")
	}
	return runErr
}
