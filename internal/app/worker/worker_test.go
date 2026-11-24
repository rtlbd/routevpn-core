package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/database/dbtest"
	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/platform/queue"
)

func workerConfig(t *testing.T, dsn string) config.Config {
	t.Helper()
	cfg, err := config.Load(config.FromMap(map[string]string{
		"DATABASE_URL":               dsn,
		"OPS_ADDR":                   "127.0.0.1:0",
		"WORKER_POLL_INTERVAL":       "100ms",
		"STARTUP_DEPENDENCY_TIMEOUT": "5s",
	}, nil), config.ComponentWorker)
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
	if err := RegisterHandlers(queue.NewRegistry()); err != nil {
		t.Fatal(err)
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

func TestRunRefusesOutdatedSchema(t *testing.T) {
	dsn := dbtest.NewDatabase(t) // not migrated
	err := Run(context.Background(), workerConfig(t, dsn), logger.Discard())
	if err == nil || !strings.Contains(err.Error(), "run migrations") {
		t.Fatalf("want schema error, got %v", err)
	}
}
