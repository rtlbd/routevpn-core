package queue

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
	"time"
)

// Backoff computes retry delays: Base·2^(attempt-1), capped at Max, with up to
// Jitter (0..1) of the delay randomly subtracted to avoid retry storms after a
// shared dependency (e.g. a VPN node) recovers.
type Backoff struct {
	Base   time.Duration
	Max    time.Duration
	Jitter float64
	// Rand returns a value in [0,1); nil uses math/rand/v2.
	Rand func() float64
}

// Delay returns the wait before the attempt following `attempt` (1-based).
func (b Backoff) Delay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base := float64(b.Base)
	ceiling := float64(b.Max)
	if ceiling <= 0 {
		ceiling = float64(time.Hour)
	}
	d := base * math.Pow(2, float64(attempt-1))
	if math.IsInf(d, 0) || d > ceiling {
		d = ceiling
	}
	if j := min(max(b.Jitter, 0), 1); j > 0 {
		r := b.Rand
		if r == nil {
			r = rand.Float64
		}
		d -= d * j * r()
	}
	return time.Duration(d)
}

// decision is what happens to a job after a failed attempt.
type decision struct {
	dead  bool
	delay time.Duration
}

// decide applies the retry policy: permanent errors and exhausted attempts go
// to dead; RetryAfter overrides the computed backoff.
func decide(attempt, maxAttempts int, err error, b Backoff) decision {
	if IsPermanent(err) || attempt >= maxAttempts {
		return decision{dead: true}
	}
	if d, ok := retryAfterDelay(err); ok {
		return decision{delay: d}
	}
	return decision{delay: b.Delay(attempt)}
}

func strictUnmarshal(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
