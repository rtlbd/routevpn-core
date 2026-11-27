package api

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/config/configtest"
	"github.com/routetechnologies/routevpn-core/internal/platform/database/dbtest"
	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
)

func TestRunStartsAndStopsCleanly(t *testing.T) {
	_, dsn := dbtest.NewMigratedPool(t)
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set")
	}
	env := configtest.APIEnv(t, dsn)
	for k, v := range map[string]string{
		"VALKEY_ADDRS":               addr,
		"VALKEY_PASSWORD":            os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"),
		"HTTP_ADDR":                  "127.0.0.1:0",
		"OPS_ADDR":                   "127.0.0.1:0",
		"STARTUP_DEPENDENCY_TIMEOUT": "5s",
	} {
		env[k] = v
	}
	cfg, err := config.Load(config.FromMap(env, nil), config.ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, logger.Discard()) }()
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("api exited early: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("api shutdown: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("api did not stop")
	}
}
