// Package bootstrap implements the common entry point of long-running
// RouteVPN processes: subcommand dispatch (run, healthcheck, version),
// configuration loading, logger construction and signal handling.
package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/routetechnologies/routevpn-core/internal/platform/buildinfo"
	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/platform/probe"
)

// RunFunc runs the process until ctx is cancelled.
type RunFunc func(ctx context.Context, cfg config.Config, log *slog.Logger) error

// Exit codes.
const (
	ExitOK     = 0
	ExitError  = 1
	ExitConfig = 2
)

// Main dispatches args and returns the process exit code.
func Main(args []string, service string, component config.Component, run RunFunc) int {
	return main(args, service, component, run, config.FromEnvironment(), os.Stdout, os.Stderr)
}

func main(args []string, service string, component config.Component, run RunFunc, src config.Source, stdout, stderr io.Writer) int {
	cmd := "run"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "run":
	case "healthcheck":
		addr, ok := src.Lookup("OPS_ADDR")
		if !ok || addr == "" {
			addr = ":9091"
		}
		return probe.Main(addr, "/readyz", stderr)
	case "version":
		_ = json.NewEncoder(stdout).Encode(buildinfo.Get())
		return ExitOK
	default:
		_, _ = fmt.Fprintf(stderr, "usage: %s [run|healthcheck|version]\n", service)
		return ExitConfig
	}

	info := buildinfo.Get()
	cfg, err := config.Load(src, component)
	if err != nil {
		// The logger is not configured yet; emit a JSON record so that log
		// pipelines still parse the failure.
		boot := logger.New(stderr, logger.Options{Service: service, Version: info.Version})
		boot.Error("configuration error", slog.String("error", err.Error()))
		return ExitConfig
	}
	log := logger.New(stdout, logger.Options{Level: cfg.Log.Level, Service: service, Version: info.Version})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log); err != nil {
		log.Error("process failed", slog.String("error", err.Error()))
		return ExitError
	}
	return ExitOK
}
