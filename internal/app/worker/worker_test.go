package worker

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/config/configtest"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/retention"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

func workerConfig(t *testing.T, dsn string) config.Config {
	t.Helper()
	env := configtest.WorkerEnv(t, dsn)
	for k, v := range map[string]string{
		"OPS_ADDR":                   "127.0.0.1:0",
		"WORKER_POLL_INTERVAL":       "100ms",
		"STARTUP_DEPENDENCY_TIMEOUT": "5s",
	} {
		env[k] = v
	}
	cfg, err := config.Load(config.FromMap(env, nil), config.ComponentWorker)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRunnerConfigMapping(t *testing.T) {
	rc := RunnerConfig(config.WorkerConfig{ID: "w", Queues: []string{"default"}, Concurrency: 3,
		BackoffBase: time.Second, BackoffMax: time.Minute})
	if rc.WorkerID != "w" || rc.Concurrency != 3 || rc.Backoff.Base != time.Second || rc.Backoff.Max != time.Minute || rc.Backoff.Jitter <= 0 {
		t.Fatalf("mapping = %+v", rc)
	}
	if err := RegisterHandlers(queue.NewRegistry(), Handlers{}); err == nil {
		t.Fatal("missing mailer must be rejected")
	}
}

func TestRegisterHandlers(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	mailer, err := NewMailer(workerConfig(t, dsn), pool, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	reg := queue.NewRegistry()
	subs := subscriptions.NewService(pool, nil, logger.Discard(), nil)
	if err := RegisterHandlers(reg, Handlers{Mailer: mailer}); err == nil {
		t.Fatal("missing subscriptions service must be rejected")
	}
	if err := RegisterHandlers(reg, Handlers{Mailer: mailer, Subscriptions: subs}); err == nil {
		t.Fatal("missing provisioner must be rejected")
	}
	prov, err := provisioning.NewProvisioner(pool, provisioning.NewMailbox(pool), logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterHandlers(reg, Handlers{Mailer: mailer, Subscriptions: subs, Provisioner: prov}); err == nil {
		t.Fatal("missing payments and notifications must be rejected")
	}
	pay, err := payments.NewService(pool, nil, subs, nil, nil, nil, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	smtp, err := NewSMTP(workerConfig(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	notifier, err := notifications.NewSender(pool, smtp, nil, "https://app.example.test", logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterHandlers(reg, Handlers{Mailer: mailer, Subscriptions: subs, Provisioner: prov, Payments: pay, Notifications: notifier}); err == nil {
		t.Fatal("missing engine syncer must be rejected")
	}
	keys, err := engines.NewKeys(workerConfig(t, dsn).Auth.TOTPEncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	syncer, err := engines.NewSyncer(pool, provisioning.NewMailbox(pool), keys, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterHandlers(reg, Handlers{Mailer: mailer, Subscriptions: subs, Provisioner: prov, Payments: pay, Notifications: notifier,
		Engines: syncer}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(reg.Kinds(), ",")
	want := "auth.send_account_exists_notice,auth.send_login_code,auth.send_password_removed_notice,auth.send_password_reset," +
		"auth.send_verification_email,notifications.send,payments.process," +
		"subscriptions.expire,vpn.fleet_reconcile_device,vpn.provision_peer,vpn.reconcile_node,vpn.revoke_peer,vpn.revoke_peers,vpn.sync_engine"
	if got != want {
		t.Fatalf("registered kinds = %s, want %s", got, want)
	}
}

func TestRunStartsAndStopsCleanly(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, workerConfig(t, dsn), logger.Discard()) }()
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("worker exited early: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("worker shutdown: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("worker did not stop")
	}
}

// TestRunBecomesReadyWithEveryTask: the worker with every periodic task,
// on the default pool (DATABASE_MAX_CONNS 20), answers ready within a few
// seconds of its start. Every task starts at once and holds a connection
// for its lock while it needs another for its work; with more tasks than
// connections the pool once deadlocked and the readiness check timed out
// (periodic.Concurrency).
func TestRunBecomesReadyWithEveryTask(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	cfg := workerConfig(t, dsn)
	cfg.Ops.Addr = addr
	if cfg.Database.MaxConns != 20 {
		t.Fatalf("default DATABASE_MAX_CONNS = %d, the test expects 20", cfg.Database.MaxConns)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, logger.Discard()) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("worker shutdown: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	// Past the readiness check's own timeout, so a starved pool shows.
	time.Sleep(6 * time.Second)
	client := &http.Client{Timeout: 5 * time.Second}
	var last string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		res, err := client.Get("http://" + addr + "/readyz")
		if err != nil {
			last = err.Error()
			continue
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		last = res.Status + " " + string(body)
		if res.StatusCode == http.StatusOK {
			return
		}
	}
	t.Fatalf("worker not ready: %s", last)
}

func TestRunRefusesOutdatedSchema(t *testing.T) {
	dsn := dbtest.NewDatabase(t) // not migrated
	err := Run(context.Background(), workerConfig(t, dsn), logger.Discard())
	if err == nil || !strings.Contains(err.Error(), "run migrations") {
		t.Fatalf("want schema error, got %v", err)
	}
}

func TestPeriodicTasksAreValid(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	n, err := nodes.NewService(pool, nodes.Options{})
	if err != nil {
		t.Fatal(err)
	}
	prov, err := provisioning.NewProvisioner(pool, provisioning.NewMailbox(pool), logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := sessions.NewService(pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	subs := subscriptions.NewService(pool, nil, logger.Discard(), nil)
	pay, err := payments.NewService(pool, nil, subs, nil, nil, nil, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ret, err := retention.New(pool, config.RetentionConfig{UsageLedgerDays: 400}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	av, err := audit.VerifyTask(pool, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	bs, err := backups.Task(pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := wallet.Tasks(pool, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sampler := sysinfo.NewSampler(pool, config.SystemConfig{OSReleasePath: "/etc/os-release", DiskPath: "/"}, logger.Discard())
	tasks := PeriodicTasks(pool, subs, n, prov, sess, pay, ret, append([]periodic.Task{av, bs, sampler.Task()}, wt...), logger.Discard())
	names := map[string]bool{}
	for _, tk := range tasks {
		names[tk.Name] = true
	}
	for _, want := range []string{"auth_cleanup", "subscription_expiry_sweep", "idempotency_cleanup", "node_health_sweep",
		"node_heartbeat_prune", "vpn_session_sweep", "vpn_reconcile_schedule", "agent_command_prune", "node_sync_seal", "subscription_reminders",
		"payments_expire", "data_retention", "audit_chain_verify", "backup_status", "system_sample",
		"vpn_fleet_reconcile", "vpn_fleet_health", "vpn_fleet_renewal_sweep", "vpn_fleet_address_reclaim", "vpn_fleet_key_share",
		"wallet_reconcile", "wallet_status", "wallet_auto_renew"} {
		if !names[want] {
			t.Errorf("task %s missing", want)
		}
	}
	if _, err := periodic.New(pool, tasks, logger.Discard(), nil); err != nil {
		t.Fatal(err)
	}
}
