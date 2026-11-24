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

	"github.com/valkey-io/valkey-go"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/startup"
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
	return opt
}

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
	log.Info("connected to valkey", slog.String("addrs", strings.Join(cfg.Valkey.Addrs, ",")), slog.Bool("tls", cfg.Valkey.TLS))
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
