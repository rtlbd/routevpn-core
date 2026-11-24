package startup_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
	"github.com/routetechnologies/routevpn-core/internal/platform/startup"
)

func TestWaitForRetriesUntilSuccess(t *testing.T) {
	calls := 0
	err := startup.WaitFor(context.Background(), 5*time.Second, logger.Discard(), "dep", func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestWaitForTimesOut(t *testing.T) {
	start := time.Now()
	err := startup.WaitFor(context.Background(), 600*time.Millisecond, logger.Discard(), "dep", func(context.Context) error {
		return errors.New("down")
	})
	if err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("WaitFor overran its timeout")
	}
}

func TestWaitForHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := startup.WaitFor(ctx, time.Minute, logger.Discard(), "dep", func(context.Context) error {
		return errors.New("down")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
