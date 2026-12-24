// Package worker is the composition root of the RouteVPN background worker
// process. Domain modules register their job handlers here as they are
// implemented (ProvisionPeer, RevokePeer, … — see docs/modules/).
package worker

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/nodeprobe"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/health"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/ops"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/retention"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/wallet"
	"github.com/rtlbd/routevpn-core/migrations"
)

// ServiceName identifies this process in logs, metrics and PostgreSQL.
const ServiceName = "routevpn-worker"

// Handlers are the job handlers of the domain modules.
type Handlers struct {
	// Mailer sends the authentication e-mails (verification, password
	// reset, invitation, account-exists notice).
	Mailer *auth.Mailer
	// Subscriptions expires subscriptions at the end of their period.
	Subscriptions *subscriptions.Service
	// Provisioner runs the VPN peer jobs (queue "provisioning").
	Provisioner *provisioning.Provisioner
	// Payments processes verified provider webhook events.
	Payments *payments.Service
	// Notifications delivers notifications.
	Notifications *notifications.Sender
	// Engines converges the engines the Core manages (ADR-0035).
	Engines *engines.Syncer
}

// RegisterHandlers registers every job handler.
func RegisterHandlers(reg *queue.Registry, h Handlers) error {
	if h.Mailer == nil || h.Subscriptions == nil || h.Provisioner == nil || h.Payments == nil || h.Notifications == nil || h.Engines == nil {
		return errors.New("worker: auth mailer, subscriptions, provisioner, payments, notifications and engines are required")
	}
	for _, r := range []interface{ Register(*queue.Registry) error }{h.Mailer, h.Subscriptions, h.Provisioner, h.Payments, h.Notifications, h.Engines} {
		if err := r.Register(reg); err != nil {
			return err
		}
	}
	return nil
}

// NewSMTP builds the SMTP sender from configuration.
func NewSMTP(cfg config.Config) (*mail.SMTPSender, error) {
	return mail.NewSMTP(mail.SMTPConfig{
		Host: cfg.Email.SMTPHost, Port: cfg.Email.SMTPPort,
		Username: cfg.Email.SMTPUsername, Password: cfg.Email.SMTPPassword.Reveal(),
		From: cfg.Email.From, TLSMode: cfg.Email.TLSMode, Timeout: cfg.Email.Timeout,
	})
}

// NewMailer builds the SMTP sender and the auth mailer from configuration.
func NewMailer(cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) (*auth.Mailer, error) {
	sender, err := NewSMTP(cfg)
	if err != nil {
		return nil, err
	}
	return auth.NewMailer(pool, sender, cfg.Email.LinkBaseURL, log)
}

// PeriodicTasks are the maintenance tasks every worker runs (each guarded
// by an advisory lock, so one run at a time across workers).
func PeriodicTasks(pool *pgxpool.Pool, subs *subscriptions.Service, n *nodes.Service, prov *provisioning.Provisioner,
	sess *sessions.Service, pay *payments.Service, ret *retention.Service, observers []periodic.Task, log *slog.Logger) []periodic.Task {
	return append([]periodic.Task{
		auth.CleanupTask(pool, log),
		subs.SweepTask(log),
		idempotency.CleanupTask(pool, log),
		n.SweepTask(log),
		n.PruneTask(log),
		sess.SweepTask(),
		notifications.ReminderTask(pool, pay.Renewals),
		pay.ExpireTask(),
		pay.AutoRenewTask(),
		ret.Task(),
	}, append(observers, prov.Tasks()...)...)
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
	ctx = audit.WithLocation(ctx, cfg.Audit.RecordLocation)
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

	mailer, err := NewMailer(cfg, pool, log)
	if err != nil {
		return err
	}
	registry := queue.NewRegistry()
	rbac := admin.Repository{}
	usersSvc := users.NewService(pool, rbac, auth.Repository{}, rbac)
	subsSvc := subscriptions.NewService(pool, usersSvc, log, reg)
	prov, err := provisioning.NewProvisioner(pool, provisioning.NewMailbox(pool), log, reg)
	if err != nil {
		return err
	}
	prov.IdleTTL = cfg.Worker.PeerIdleTTL
	prov.Fleet = provisioning.FleetSettings{Mode: cfg.Fleet.Mode}
	// No payment provider is integrated yet (ADR-0020): the registry is
	// empty, so verified webhooks cannot arrive; the handler stays
	// registered for when one is.
	providers, err := payments.NewRegistry()
	if err != nil {
		return err
	}
	// The wallet's ledger, without the rest of its module, pays automatic
	// renewals (ADR-0055). No limiter: customers do not call the worker.
	paySvc, err := payments.NewService(pool, providers, subsSvc, usersSvc, wallet.Ledger{}, nil, log, reg)
	if err != nil {
		return err
	}
	smtp, err := NewSMTP(cfg)
	if err != nil {
		return err
	}
	notifier, err := notifications.NewSender(pool, smtp, nil, cfg.Email.LinkBaseURL, log, reg)
	if err != nil {
		return err
	}
	engineKeys, err := engines.NewKeys(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return err
	}
	syncer, err := engines.NewSyncer(pool, provisioning.NewMailbox(pool), engineKeys, log, reg)
	if err != nil {
		return err
	}
	if err := RegisterHandlers(registry, Handlers{Mailer: mailer, Subscriptions: subsSvc, Provisioner: prov, Payments: paySvc,
		Notifications: notifier, Engines: syncer}); err != nil {
		return err
	}
	nodesSvc, err := nodes.NewService(pool, nodes.Options{Log: log, Registerer: reg})
	if err != nil {
		return err
	}
	sess, err := sessions.NewService(pool, reg)
	if err != nil {
		return err
	}
	ret, err := retention.New(pool, cfg.Retention, log, reg)
	if err != nil {
		return err
	}
	auditVerify, err := audit.VerifyTask(pool, log, reg)
	if err != nil {
		return err
	}
	backupStatus, err := backups.Task(pool, reg)
	if err != nil {
		return err
	}
	// The System page's samples of the server (ADR-0044).
	sampler := sysinfo.NewSampler(pool, cfg.System, log)
	wallets, err := wallet.Tasks(pool, log, reg)
	if err != nil {
		return err
	}
	observers := append(append([]periodic.Task{auditVerify, backupStatus, sampler.Task()}, syncer.Tasks()...), wallets...)
	// The connection probe (ADR-0030) commands Agents through the same
	// mailbox as provisioning; its permanent peers' keys are sealed under
	// their own label of the server secret (ADR-0039).
	probeKeys, err := nodeprobe.SealerFor(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return err
	}
	prober := &nodeprobe.Prober{Commands: provisioning.NewMailbox(pool), URL: cfg.NodeProbe.URL,
		HandshakeTimeout: cfg.NodeProbe.HandshakeTimeout, TrafficTimeout: cfg.NodeProbe.TrafficTimeout,
		Peers: nodeprobe.DBPeers{Pool: pool}, Keys: probeKeys, Log: log}
	if prober.URL == "" {
		log.Warn("the node connection probe is not configured (NODE_PROBE_URL or PUBLIC_URL): nodes set up with auto-enable stay disabled")
	}
	tasks, err := periodic.New(pool, append(PeriodicTasks(pool, subsSvc, nodesSvc, prov, sess, paySvc, ret, observers, log),
		nodeprobe.Task(nodesSvc, prober, cfg.NodeProbe.Interval, cfg.NodeProbe.Every, log)), log, reg)
	if err != nil {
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
	// The System page's process row (ADR-0044); stops with the runner,
	// before the pool closes.
	beatDone := make(chan struct{})
	go func() { defer close(beatDone); sysinfo.Heartbeat(runnerCtx, pool, sysinfo.ComponentWorker, info, log) }()
	defer func() { stopRunner(); <-beatDone }()
	go func() { runnerErr <- runner.Run(runnerCtx) }()
	tasksDone := make(chan struct{})
	go func() { defer close(tasksDone); tasks.Run(runnerCtx) }()
	defer func() { stopRunner(); <-tasksDone }()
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
