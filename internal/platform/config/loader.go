package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// loader accumulates parse errors so that all configuration problems are
// reported in a single pass.
type loader struct {
	src  Source
	errs []error
}

func (l *loader) errorf(format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf(format, args...))
}

func (l *loader) raw(key string) (string, bool) {
	v, ok := l.src.Lookup(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	return v, v != ""
}

func (l *loader) str(key, def string) string {
	if v, ok := l.raw(key); ok {
		return v
	}
	return def
}

// secret reads KEY or KEY_FILE. Supplying both is an error because it is
// ambiguous which one the operator intended.
func (l *loader) secret(key string, required bool) Secret {
	val, hasVal := l.raw(key)
	path, hasFile := l.raw(key + "_FILE")
	switch {
	case hasVal && hasFile:
		l.errorf("%s and %s_FILE are both set; set exactly one", key, key)
		return ""
	case hasFile:
		b, err := l.src.ReadFile(path)
		if err != nil {
			l.errorf("%s_FILE: cannot read secret file: %v", key, err)
			return ""
		}
		s := strings.TrimRight(string(b), "\r\n")
		if s == "" && required {
			l.errorf("%s_FILE: secret file is empty", key)
		}
		return Secret(s)
	case hasVal:
		return Secret(val)
	default:
		if required {
			l.errorf("%s (or %s_FILE) is required", key, key)
		}
		return ""
	}
}

func (l *loader) intRange(key string, def, minV, maxV int) int {
	v, ok := l.raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		l.errorf("%s: %q is not an integer", key, v)
		return def
	}
	if n < minV || n > maxV {
		l.errorf("%s: %d is out of range [%d, %d]", key, n, minV, maxV)
		return def
	}
	return n
}

// int32Range is intRange for int32 fields. The result is always within
// [minV, maxV] (or the default), so the conversion cannot overflow.
func (l *loader) int32Range(key string, def, minV, maxV int32) int32 {
	return int32(l.intRange(key, int(def), int(minV), int(maxV))) //nolint:gosec // bounded by minV and maxV, which are int32
}

func (l *loader) duration(key string, def, minV, maxV time.Duration) time.Duration {
	v, ok := l.raw(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		l.errorf("%s: %q is not a duration (examples: 500ms, 30s, 5m)", key, v)
		return def
	}
	if d < minV || d > maxV {
		l.errorf("%s: %s is out of range [%s, %s]", key, d, minV, maxV)
		return def
	}
	return d
}

func (l *loader) boolean(key string, def bool) bool {
	v, ok := l.raw(key)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.errorf("%s: %q is not a boolean", key, v)
		return def
	}
	return b
}

func (l *loader) list(key string) []string {
	v, ok := l.raw(key)
	if !ok {
		return nil
	}
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (l *loader) prefixes(key string) []netip.Prefix {
	var out []netip.Prefix
	for _, item := range l.list(key) {
		if !strings.Contains(item, "/") {
			addr, err := netip.ParseAddr(item)
			if err != nil {
				l.errorf("%s: %q is not an IP address or CIDR", key, item)
				continue
			}
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			l.errorf("%s: %q is not a valid CIDR", key, item)
			continue
		}
		out = append(out, p.Masked())
	}
	return out
}

func (l *loader) logLevel(key string, def slog.Level) slog.Level {
	v, ok := l.raw(key)
	if !ok {
		return def
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(v)); err != nil {
		l.errorf("%s: %q is not a log level (debug, info, warn, error)", key, v)
		return def
	}
	return lvl
}

func splitHostPort(addr string) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", err
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
			return "", "", fmt.Errorf("invalid port %q", port)
		}
	}
	return host, port, nil
}

// retentionDays reads a retention window in days: 0 (keep forever) or
// minDays-3650.
func (l *loader) retentionDays(key string, def, minDays int) int {
	v := l.intRange(key, def, 0, 3650)
	if v != 0 && v < minDays {
		l.errorf("%s: must be 0 (keep forever) or at least %d", key, minDays)
	}
	return v
}
