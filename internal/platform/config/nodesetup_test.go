package config

import (
	"strings"
	"testing"
	"time"
)

func TestNodeSetupSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	if s := c.NodeSetup; s.PublicURL != "" || s.GatewayAddr != "" || s.PoolSupernet.String() != "10.64.0.0/10" {
		t.Fatalf("defaults: %+v", s)
	}

	env := baseEnv()
	env["PUBLIC_URL"] = "https://vpn.example.com/"
	env["NODEGW_PORT"] = "8443"
	env["NODE_SETUP_CA_FILE"] = "/run/secrets/node_ca_bundle"
	env["NODE_SETUP_GATEWAY_CERT_FILE"] = "/run/secrets/nodegw_tls_cert"
	env["NODE_SETUP_AGENT_DIR"] = "/srv/routevpn-agent"
	env["NODE_SETUP_POOL_SUPERNET"] = "172.16.0.0/12"
	if c, err = Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
	if s := c.NodeSetup; s.PublicURL != "https://vpn.example.com" || s.GatewayAddr != "vpn.example.com:8443" ||
		s.CAFile != "/run/secrets/node_ca_bundle" || s.GatewayCertFile != "/run/secrets/nodegw_tls_cert" || s.AgentDir != "/srv/routevpn-agent" || s.PoolSupernet.String() != "172.16.0.0/12" {
		t.Fatalf("custom: %+v", s)
	}
	env["NODE_SETUP_GATEWAY"] = "gw.example.com:9443"
	env["NODE_SETUP_GATEWAY_SERVER_NAME"] = "nodegw.internal"
	if c, err = Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
	if c.NodeSetup.GatewayAddr != "gw.example.com:9443" || c.NodeSetup.GatewayServerName != "nodegw.internal" {
		t.Fatalf("explicit gateway: %+v", c.NodeSetup)
	}

	for name, kv := range map[string][2]string{
		"relative url":       {"PUBLIC_URL", "vpn.example.com"},
		"ftp url":            {"PUBLIC_URL", "ftp://vpn.example.com"},
		"url with query":     {"PUBLIC_URL", "https://vpn.example.com/?a=1"},
		"url with userinfo":  {"PUBLIC_URL", "https://u:p@vpn.example.com"},
		"gateway no port":    {"NODE_SETUP_GATEWAY", "gw.example.com"},
		"gateway bad port":   {"NODE_SETUP_GATEWAY", "gw.example.com:70000"},
		"gateway shell":      {"NODE_SETUP_GATEWAY", "gw$(id).example.com:9443"},
		"server name shell":  {"NODE_SETUP_GATEWAY_SERVER_NAME", "a;b"},
		"supernet ipv6":      {"NODE_SETUP_POOL_SUPERNET", "fd00::/8"},
		"supernet too small": {"NODE_SETUP_POOL_SUPERNET", "10.64.0.0/17"},
		"supernet unmasked":  {"NODE_SETUP_POOL_SUPERNET", "10.64.1.0/10"},
		"supernet garbage":   {"NODE_SETUP_POOL_SUPERNET", "ten"},
	} {
		env := baseEnv()
		env[kv[0]] = kv[1]
		if _, err := Load(testSource(t, env, nil), ComponentAPI); err == nil || !strings.Contains(err.Error(), kv[0]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNodeSetupProductionNeedsHTTPS(t *testing.T) {
	env := baseEnv()
	env["APP_ENV"] = "production"
	env["PUBLIC_URL"] = "http://vpn.example.com"
	_, err := Load(testSource(t, env, nil), ComponentAPI)
	if err == nil || !strings.Contains(err.Error(), "PUBLIC_URL: must use https in production") {
		t.Fatalf("http PUBLIC_URL in production: %v", err)
	}
}

func TestNodeProbeSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentWorker)
	if err != nil {
		t.Fatal(err)
	}
	if p := c.NodeProbe; p.URL != "" || p.HandshakeTimeout != 30*time.Second || p.TrafficTimeout != 45*time.Second ||
		p.Interval != 15*time.Second || p.Every != 30*time.Minute {
		t.Fatalf("defaults: %+v", p)
	}
	env := baseEnv()
	env["PUBLIC_URL"] = "https://vpn.example.com"
	if c, err = Load(testSource(t, env, nil), ComponentWorker); err != nil {
		t.Fatal(err)
	}
	if c.NodeProbe.URL != "https://vpn.example.com/healthz" {
		t.Fatalf("default URL: %q", c.NodeProbe.URL)
	}
	env["NODE_PROBE_URL"] = "http://probe.example.com/"
	env["NODE_PROBE_HANDSHAKE_TIMEOUT"] = "10s"
	if c, err = Load(testSource(t, env, nil), ComponentWorker); err != nil {
		t.Fatal(err)
	}
	if c.NodeProbe.URL != "http://probe.example.com/" || c.NodeProbe.HandshakeTimeout != 10*time.Second {
		t.Fatalf("custom: %+v", c.NodeProbe)
	}
	for v, want := range map[string]time.Duration{"0": 0, "0s": 0, "5m": 5 * time.Minute, "2h": 2 * time.Hour} {
		env["NODE_PROBE_EVERY"] = v
		if c, err = Load(testSource(t, env, nil), ComponentWorker); err != nil || c.NodeProbe.Every != want {
			t.Fatalf("NODE_PROBE_EVERY=%s: %v %v", v, c.NodeProbe.Every, err)
		}
	}
	delete(env, "NODE_PROBE_EVERY")
	for name, kv := range map[string][2]string{
		"probe url relative":     {"NODE_PROBE_URL", "/healthz"},
		"probe url credentials":  {"NODE_PROBE_URL", "https://a:b@x.example.com/"},
		"handshake timeout tiny": {"NODE_PROBE_HANDSHAKE_TIMEOUT", "1s"},
		"interval zero":          {"NODE_PROBE_INTERVAL", "0s"},
		"every too short":        {"NODE_PROBE_EVERY", "1m"},
		"every too long":         {"NODE_PROBE_EVERY", "25h"},
	} {
		env := baseEnv()
		env[kv[0]] = kv[1]
		if _, err := Load(testSource(t, env, nil), ComponentWorker); err == nil || !strings.Contains(err.Error(), kv[0]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only the worker reads the probe settings.
	env = baseEnv()
	env["NODE_PROBE_URL"] = "/x"
	if _, err := Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatalf("api: %v", err)
	}
}
