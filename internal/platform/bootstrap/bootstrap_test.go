package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/config/configtest"
)

func noRun(context.Context, config.Config, *slog.Logger) error { return nil }

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	code := main([]string{"version"}, "svc", config.ComponentAPI, noRun, config.FromMap(nil, nil), &out, &bytes.Buffer{})
	var v map[string]string
	if code != ExitOK || json.Unmarshal(out.Bytes(), &v) != nil || v["version"] == "" || v["go_version"] == "" {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
}

func TestUnknownCommand(t *testing.T) {
	var errOut bytes.Buffer
	if code := main([]string{"bogus"}, "svc", config.ComponentAPI, noRun, config.FromMap(nil, nil), &bytes.Buffer{}, &errOut); code != ExitConfig {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errOut.String(), "usage") {
		t.Fatal("usage not printed")
	}
}

func TestConfigErrorIsJSONAndExit2(t *testing.T) {
	var errOut bytes.Buffer
	code := main(nil, "svc", config.ComponentAPI, noRun, config.FromMap(map[string]string{}, nil), &bytes.Buffer{}, &errOut)
	if code != ExitConfig {
		t.Fatalf("code=%d", code)
	}
	var rec map[string]any
	if err := json.Unmarshal(errOut.Bytes(), &rec); err != nil || rec["msg"] != "configuration error" || rec["service"] != "svc" {
		t.Fatalf("stderr=%s", errOut.String())
	}
}

func TestRunSuccessAndFailure(t *testing.T) {
	env := configtest.APIEnv(t, "postgres://u:p@db/x")
	env["LOG_LEVEL"] = "debug"
	var gotCfg config.Config
	code := main(nil, "svc", config.ComponentAPI, func(_ context.Context, cfg config.Config, _ *slog.Logger) error {
		gotCfg = cfg
		return nil
	}, config.FromMap(env, nil), &bytes.Buffer{}, &bytes.Buffer{})
	if code != ExitOK || gotCfg.Log.Level != slog.LevelDebug {
		t.Fatalf("code=%d level=%v", code, gotCfg.Log.Level)
	}
	var out bytes.Buffer
	code = main([]string{"run"}, "svc", config.ComponentAPI, func(context.Context, config.Config, *slog.Logger) error {
		return errors.New("boom")
	}, config.FromMap(env, nil), &out, &bytes.Buffer{})
	if code != ExitError || !strings.Contains(out.String(), "boom") {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
}

func TestHealthcheckUnreachable(t *testing.T) {
	code := main([]string{"healthcheck"}, "svc", config.ComponentAPI, noRun,
		config.FromMap(map[string]string{"OPS_ADDR": "127.0.0.1:1"}, nil), &bytes.Buffer{}, &bytes.Buffer{})
	if code != ExitError {
		t.Fatalf("code=%d", code)
	}
}
