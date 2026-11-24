package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
)

func serve(t *testing.T, h http.Handler) (int, Result, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var res Result
	body := rec.Body.String()
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("invalid JSON %q: %v", body, err)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("probe responses must not be cached")
	}
	return rec.Code, res, body
}

func TestLiveness(t *testing.T) {
	code, res, _ := serve(t, LivenessHandler())
	if code != 200 || res.Status != StatusOK {
		t.Fatalf("code=%d res=%+v", code, res)
	}
}

func TestReadyWhenAllChecksPass(t *testing.T) {
	reg := prometheus.NewRegistry()
	r := NewReadiness(time.Second, logger.Discard(), reg)
	r.Add("database", func(context.Context) error { return nil })
	r.Add("valkey", func(context.Context) error { return nil })
	code, res, _ := serve(t, r.Handler())
	if code != 200 || res.Status != StatusReady || res.Checks["database"] != StatusOK || res.Checks["valkey"] != StatusOK {
		t.Fatalf("code=%d res=%+v", code, res)
	}
	if v := testutil.ToFloat64(r.gauge.WithLabelValues("database")); v != 1 {
		t.Errorf("dependency_up{database} = %v", v)
	}
}

func TestNotReadyHidesErrorDetails(t *testing.T) {
	reg := prometheus.NewRegistry()
	r := NewReadiness(time.Second, logger.Discard(), reg)
	r.Add("database", func(context.Context) error {
		return errors.New("dial tcp 10.0.0.5:5432: password authentication failed for user admin")
	})
	r.Add("valkey", func(context.Context) error { return nil })
	code, res, body := serve(t, r.Handler())
	if code != http.StatusServiceUnavailable || res.Status != StatusNotReady || res.Checks["database"] != StatusFail {
		t.Fatalf("code=%d res=%+v", code, res)
	}
	for _, leak := range []string{"10.0.0.5", "password", "admin"} {
		if strings.Contains(body, leak) {
			t.Errorf("readiness body leaked %q: %s", leak, body)
		}
	}
	if v := testutil.ToFloat64(r.gauge.WithLabelValues("database")); v != 0 {
		t.Errorf("dependency_up{database} = %v", v)
	}
}

func TestSlowCheckTimesOut(t *testing.T) {
	r := NewReadiness(100*time.Millisecond, logger.Discard(), nil)
	r.Add("stuck", func(context.Context) error {
		time.Sleep(2 * time.Second) // ignores ctx on purpose
		return nil
	})
	start := time.Now()
	res := r.Check(context.Background())
	if res.Ready() || res.Checks["stuck"] != StatusFail {
		t.Fatalf("res=%+v", res)
	}
	if time.Since(start) > time.Second {
		t.Fatal("readiness did not respect its timeout")
	}
}

func TestPanickingCheckIsFailure(t *testing.T) {
	r := NewReadiness(time.Second, logger.Discard(), nil)
	r.Add("boom", func(context.Context) error { panic("boom") })
	if res := r.Check(context.Background()); res.Ready() {
		t.Fatal("panicking check must fail readiness")
	}
}

func TestDraining(t *testing.T) {
	r := NewReadiness(time.Second, logger.Discard(), nil)
	r.Add("database", func(context.Context) error { return nil })
	r.SetDraining()
	code, res, _ := serve(t, r.Handler())
	if code != http.StatusServiceUnavailable || res.Status != StatusDraining {
		t.Fatalf("code=%d res=%+v", code, res)
	}
}

func TestDuplicateCheckPanics(t *testing.T) {
	r := NewReadiness(time.Second, logger.Discard(), nil)
	r.Add("a", func(context.Context) error { return nil })
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on duplicate name")
		}
	}()
	r.Add("a", func(context.Context) error { return nil })
}

func TestNoChecksIsReady(t *testing.T) {
	r := NewReadiness(time.Second, logger.Discard(), nil)
	if !r.Check(context.Background()).Ready() {
		t.Fatal("no checks should be ready")
	}
	if len(r.Names()) != 0 {
		t.Fatal("Names should be empty")
	}
}
