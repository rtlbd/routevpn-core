// Package cache wraps the Valkey client used for caching and transient
// coordination (rate-limit counters, short-lived locks). Valkey never holds
// business-critical state: PostgreSQL is the source of truth, and every value
// stored here must be safe to lose.
package cache

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/startup"
)

// ClientOption converts application configuration into valkey-go options.
func ClientOption(cfg config.ValkeyConfig, clientName string) valkey.ClientOption {
	opt := valkey.ClientOption{
		InitAddress: cfg.Addrs,
		Username:    cfg.Username,
		Password:    cfg.Password.Reveal(),
		SelectDB:    cfg.DB,
		ClientName:  clientName,
		Dialer:      net.Dialer{Timeout: cfg.DialTimeout},
		// Server-assisted client-side caching is not used: cache entries must
		// stay simple and explicitly invalidated in V1.
		DisableCache: true,
	}
	if cfg.TLS {
		opt.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.TLSServerName}
	}
	if cfg.SentinelMaster != "" {
		// InitAddress then lists the Sentinels. The client follows
		// +switch-master events and, because one missed event would bind it
		// to a demoted primary, also re-checks the topology periodically.
		opt.Sentinel = valkey.SentinelOption{
			MasterSet:               cfg.SentinelMaster,
			Username:                cfg.SentinelUsername,
			Password:                cfg.SentinelPassword.Reveal(),
			ClientName:              clientName,
			Dialer:                  net.Dialer{Timeout: cfg.DialTimeout},
			TLSConfig:               opt.TLSConfig,
			TopologyRefreshInterval: SentinelRefresh,
		}
	}
	return opt
}

// SentinelRefresh is how often a Sentinel client re-checks which server is
// the primary (in addition to failover events).
const SentinelRefresh = 5 * time.Second

// Connect creates a Valkey client, retrying until the startup dependency
// timeout elapses. valkey-go reconnects automatically after startup.
func Connect(ctx context.Context, cfg config.Config, clientName string, log *slog.Logger) (valkey.Client, error) {
	var client valkey.Client
	err := startup.WaitFor(ctx, cfg.Startup.DependencyTimeout, log, "valkey", func(ctx context.Context) error {
		c, err := valkey.NewClient(ClientOption(cfg.Valkey, clientName))
		if err != nil {
			return err
		}
		if err := Ping(ctx, c); err != nil {
			c.Close()
			return err
		}
		client = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	log.Info("connected to valkey", slog.String("addrs", strings.Join(cfg.Valkey.Addrs, ",")), slog.Bool("tls", cfg.Valkey.TLS),
		slog.String("sentinel_master", cfg.Valkey.SentinelMaster))
	return client, nil
}

// Ping verifies the server answers PING.
func Ping(ctx context.Context, c valkey.Client) error {
	res, err := c.Do(ctx, c.B().Ping().Build()).ToString()
	if err != nil {
		return fmt.Errorf("valkey ping: %w", err)
	}
	if res != "PONG" {
		return fmt.Errorf("valkey ping: unexpected reply %q", res)
	}
	return nil
}
