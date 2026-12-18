package config

import (
	"net"
	"net/url"
	"strings"
)

// WebAuthnConfig is the relying party of passkeys (ADR-0043). It is loaded
// for ComponentAPI only.
type WebAuthnConfig struct {
	// RPID is the host name passkeys are bound to (WEBAUTHN_RP_ID), e.g.
	// app.example.com. A passkey works only on this host and its
	// subdomains, so changing it later makes every passkey unusable.
	RPID string
	// RPOrigins are the origins the dashboard is served from
	// (WEBAUTHN_RP_ORIGINS, comma-separated bare origins). Each one's host
	// is RPID or a subdomain of it; https in production.
	RPOrigins []string
	// RPName is the name authenticators show (WEBAUTHN_RP_NAME).
	RPName string
}

// Development and test defaults: the dashboard through the edge
// (make dev-up) and the Vite dev server.
const (
	defaultWebAuthnRPID    = "localhost"
	defaultWebAuthnOrigins = "http://localhost:8080,http://localhost:5173"
)

func loadWebAuthn(l *loader, c *Config) {
	w := WebAuthnConfig{
		RPID:   strings.ToLower(strings.TrimSpace(l.str("WEBAUTHN_RP_ID", ""))),
		RPName: strings.TrimSpace(l.str("WEBAUTHN_RP_NAME", "RouteVPN")),
	}
	w.RPOrigins = l.list("WEBAUTHN_RP_ORIGINS")
	if !c.Env.IsProduction() {
		if w.RPID == "" {
			w.RPID = defaultWebAuthnRPID
		}
		if len(w.RPOrigins) == 0 {
			w.RPOrigins = strings.Split(defaultWebAuthnOrigins, ",")
		}
	}
	switch {
	case w.RPID == "":
		l.errorf("WEBAUTHN_RP_ID is required in production: the dashboard's host name, e.g. app.example.com")
	case !validRPID(w.RPID):
		l.errorf("WEBAUTHN_RP_ID: must be a host name such as app.example.com (no scheme, port, path or IP address)")
	}
	if w.RPName == "" || len(w.RPName) > 64 || strings.ContainsAny(w.RPName, "\r\n\t") {
		l.errorf("WEBAUTHN_RP_NAME: must be 1-64 characters on one line")
	}
	if len(w.RPOrigins) == 0 {
		l.errorf("WEBAUTHN_RP_ORIGINS is required in production: the dashboard's origin, e.g. https://app.example.com")
	}
	for i, o := range w.RPOrigins {
		w.RPOrigins[i] = strings.TrimRight(o, "/")
		validateWebAuthnOrigin(l, w.RPOrigins[i], w.RPID, c.Env)
	}
	c.WebAuthn = w
}

// validRPID reports whether id is a DNS host name: lower-case labels of
// letters, digits and hyphens. IP addresses cannot be relying party IDs.
func validRPID(id string) bool {
	if len(id) > 253 || net.ParseIP(id) != nil {
		return false
	}
	for _, label := range strings.Split(id, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

func validateWebAuthnOrigin(l *loader, origin, rpID string, env Environment) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		l.errorf("WEBAUTHN_RP_ORIGINS: %q is not a bare origin (scheme://host[:port])", origin)
		return
	}
	switch u.Scheme {
	case "https":
	case "http":
		if env.IsProduction() {
			l.errorf("WEBAUTHN_RP_ORIGINS: %q must use https in production", origin)
		}
	default:
		l.errorf("WEBAUTHN_RP_ORIGINS: %q must use http or https", origin)
	}
	host := strings.ToLower(u.Hostname())
	if rpID != "" && host != rpID && !strings.HasSuffix(host, "."+rpID) {
		l.errorf("WEBAUTHN_RP_ORIGINS: the host of %q must be WEBAUTHN_RP_ID (%s) or a subdomain of it", origin, rpID)
	}
}
