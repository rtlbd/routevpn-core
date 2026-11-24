package config

import "log/slog"

// redacted is the placeholder printed in place of secret values.
const redacted = "[REDACTED]"

// Secret holds a sensitive configuration value. Its String, GoString,
// MarshalText and LogValue methods never reveal the value, so a Secret can be
// printed, logged or serialised by accident without leaking it. Call Reveal
// only at the point the raw value is handed to a driver.
type Secret string

// Reveal returns the raw secret value.
func (s Secret) Reveal() string { return string(s) }

// IsSet reports whether the secret has a non-empty value.
func (s Secret) IsSet() bool { return s != "" }

// String implements fmt.Stringer.
func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return redacted
}

// GoString implements fmt.GoStringer so %#v does not leak the value.
func (s Secret) GoString() string { return `config.Secret("` + s.String() + `")` }

// MarshalText implements encoding.TextMarshaler (used by encoding/json).
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }
