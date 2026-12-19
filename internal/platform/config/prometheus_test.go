package config

import (
	"strings"
	"testing"
)

func TestPrometheusSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	if c.Prometheus.URL != "" {
		t.Fatalf("default: %+v", c.Prometheus)
	}

	for value, want := range map[string]string{
		"http://prometheus:9090":            "http://prometheus:9090",
		"http://prometheus:9090/":           "http://prometheus:9090",
		" https://metrics.example.com/ ":    "https://metrics.example.com",
		"http://10.0.0.5:9090/prometheus/":  "http://10.0.0.5:9090/prometheus",
		"http://[fd00::5]:9090":             "http://[fd00::5]:9090",
		"https://metrics.example.com/prom":  "https://metrics.example.com/prom",
		"http://prometheus.internal:9090//": "http://prometheus.internal:9090",
	} {
		env := baseEnv()
		env["PROMETHEUS_URL"] = value
		c, err := Load(testSource(t, env, nil), ComponentAPI)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if c.Prometheus.URL != want {
			t.Fatalf("%q: got %q, want %q", value, c.Prometheus.URL, want)
		}
	}

	for name, value := range map[string]string{
		"no scheme":     "prometheus:9090",
		"ftp":           "ftp://prometheus:9090",
		"relative":      "/prometheus",
		"no host":       "http://",
		"port only":     "http://:9090",
		"credentials":   "http://admin:secret@prometheus:9090",
		"user only":     "http://admin@prometheus:9090",
		"query":         "http://prometheus:9090/?x=1",
		"empty query":   "http://prometheus:9090/?",
		"fragment":      "http://prometheus:9090/#top",
		"empty frag":    "http://prometheus:9090/#",
		"not a URL":     "http://prom etheus:9090",
		"control chars": "http://prometheus:9090/\x7f",
	} {
		t.Run(name, func(t *testing.T) {
			env := baseEnv()
			env["PROMETHEUS_URL"] = value
			_, err := Load(testSource(t, env, nil), ComponentAPI)
			if err == nil || !strings.Contains(err.Error(), "PROMETHEUS_URL") {
				t.Fatalf("%q: %v", value, err)
			}
			// The message must not echo the value: it could hold a password.
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error echoes the value: %v", err)
			}
		})
	}

	// Only the API reads it: the worker ignores it, even when invalid.
	env := baseEnv()
	env["PROMETHEUS_URL"] = "ftp://x"
	c, err = Load(testSource(t, env, nil), ComponentWorker)
	if err != nil {
		t.Fatalf("worker: %v", err)
	}
	if c.Prometheus.URL != "" {
		t.Fatalf("worker loaded it: %+v", c.Prometheus)
	}
}
