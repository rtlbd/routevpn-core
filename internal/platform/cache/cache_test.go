package cache_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/cache"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func TestClientOptionMapping(t *testing.T) {
	opt := cache.ClientOption(config.ValkeyConfig{
		Addrs: []string{"valkey:6379"}, Username: "app", Password: config.Secret("pw"),
		DB: 3, TLS: true, TLSServerName: "valkey.internal", DialTimeout: 2 * time.Second,
	}, "routevpn-api")
	if opt.InitAddress[0] != "valkey:6379" || opt.Username != "app" || opt.Password != "pw" || opt.SelectDB != 3 {
		t.Errorf("basic options not mapped: %+v", opt)
	}
	if opt.TLSConfig == nil || opt.TLSConfig.ServerName != "valkey.internal" || opt.TLSConfig.MinVersion == 0 {
		t.Errorf("TLS not configured: %+v", opt.TLSConfig)
	}
	if opt.Dialer.Timeout != 2*time.Second || opt.ClientName != "routevpn-api" || !opt.DisableCache {
		t.Errorf("dialer/client name/cache not mapped")
	}
	if cache.ClientOption(config.ValkeyConfig{Addrs: []string{"x:1"}}, "").TLSConfig != nil {
		t.Error("TLS must be off unless enabled")
	}
}

func TestClientOptionSentinel(t *testing.T) {
	plain := cache.ClientOption(config.ValkeyConfig{Addrs: []string{"valkey:6379"}}, "api")
	if plain.Sentinel.MasterSet != "" {
		t.Fatal("sentinel mode without a master set")
	}
	opt := cache.ClientOption(config.ValkeyConfig{
		Addrs: []string{"s1:26379", "s2:26379"}, Password: config.Secret("valkey-pw"), TLS: true, DialTimeout: time.Second,
		SentinelMaster: "routevpn", SentinelUsername: "sentinel-user", SentinelPassword: config.Secret("sentinel-pw"),
	}, "routevpn-api")
	s := opt.Sentinel
	if s.MasterSet != "routevpn" || s.Username != "sentinel-user" || s.Password != "sentinel-pw" || s.ClientName != "routevpn-api" ||
		s.TopologyRefreshInterval != cache.SentinelRefresh || s.TLSConfig == nil || s.Dialer.Timeout != time.Second {
		t.Fatalf("sentinel options: %+v", s)
	}
	// The Valkey credentials stay those of the data nodes.
	if opt.Password != "valkey-pw" || len(opt.InitAddress) != 2 {
		t.Fatalf("data-node options: %+v", opt)
	}
}

func valkeyConfig(t *testing.T) config.Config {
	t.Helper()
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set (run `make test-integration`)")
	}
	return config.Config{
		Valkey: config.ValkeyConfig{
			Addrs:       []string{addr},
			Password:    config.Secret(os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD")),
			DialTimeout: 2 * time.Second,
		},
		Startup: config.StartupConfig{DependencyTimeout: 10 * time.Second},
	}
}

func TestConnectAndPing(t *testing.T) {
	cfg := valkeyConfig(t)
	ctx := context.Background()
	c, err := cache.Connect(ctx, cfg, "routevpn-test", logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := cache.Ping(ctx, c); err != nil {
		t.Fatal(err)
	}
}

func TestConnectWrongPasswordFails(t *testing.T) {
	cfg := valkeyConfig(t)
	if !cfg.Valkey.Password.IsSet() {
		t.Skip("server has no password configured")
	}
	cfg.Valkey.Password = config.Secret("definitely-wrong")
	cfg.Startup.DependencyTimeout = time.Second
	if _, err := cache.Connect(context.Background(), cfg, "", logger.Discard()); err == nil {
		t.Fatal("expected authentication failure")
	}
}
