package ops

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/buildinfo"
	"github.com/routetechnologies/routevpn-core/internal/platform/health"
	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/telemetry"
)

func TestOpsServerEndpoints(t *testing.T) {
	reg := telemetry.NewRegistry("test", buildinfo.Get())
	ready := health.NewReadiness(time.Second, logger.Discard(), reg)
	ready.Add("dep", func(context.Context) error { return nil })
	s, err := Listen("127.0.0.1:0", logger.Discard(), reg, ready)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	base := "http://" + s.Addr().String()
	for path, want := range map[string]string{
		"/healthz": `"status":"ok"`,
		"/readyz":  `"status":"ready"`,
		"/metrics": "routevpn_build_info",
	} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Errorf("%s: code=%d body does not contain %q", path, resp.StatusCode, want)
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing security headers", path)
		}
	}
	resp, err := http.Post(base+"/metrics", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /metrics = %d", resp.StatusCode)
	}
}
