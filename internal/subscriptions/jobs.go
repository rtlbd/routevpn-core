package subscriptions

import (
	"context"
	"log/slog"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Register adds the subscription job handlers to reg (worker side).
func (s *Service) Register(reg *queue.Registry) error {
	return reg.Register(KindExpire, queue.HandlerFunc(func(ctx context.Context, job *queue.Job) error {
		var p expirePayload
		if err := job.DecodePayload(&p); err != nil {
			return err
		}
		_, err := s.Expire(ctx, p.SubscriptionID)
		return err
	}))
}

// SweepTask returns the periodic task that expires overdue subscriptions
// whose scheduled job did not run (for example because it was dead-lettered).
func (s *Service) SweepTask(log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "subscription_expiry_sweep",
		Interval: 5 * time.Minute,
		Run: func(ctx context.Context) error {
			n, err := s.SweepDue(ctx)
			if n > 0 {
				log.InfoContext(ctx, "expired overdue subscriptions", slog.Int("count", n))
			}
			return err
		},
	}
}
