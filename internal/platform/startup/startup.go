// Package startup provides dependency waiting used while a process boots.
// Steady-state health is reported through readiness checks instead.
package startup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// WaitFor calls probe until it succeeds, the timeout elapses, or ctx is done,
// backing off exponentially between attempts (250ms doubling, capped at 5s).
func WaitFor(ctx context.Context, timeout time.Duration, log *slog.Logger, name string, probe func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	delay := 250 * time.Millisecond
	const maxDelay = 5 * time.Second
	for attempt := 1; ; attempt++ {
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, 5*time.Second)
		err := probe(attemptCtx)
		cancelAttempt()
		if err == nil {
			return nil
		}
		log.Warn("dependency not available yet",
			slog.String("dependency", name),
			slog.Int("attempt", attempt),
			slog.String("error", err.Error()))
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("%s not available after %s: %w", name, timeout, err)
			}
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
}
