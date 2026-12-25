package notifications

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Reminder windows before a subscription ends. Each subscription end (an
// extension moves it) gets at most one reminder per window.
var reminderWindows = []struct {
	name   string
	before time.Duration
}{
	{"1d", 24 * time.Hour},
	{"7d", 7 * 24 * time.Hour},
}

// reminderPage is how many subscriptions one transaction handles.
var reminderPage = 1000

// RenewalState is what an automatic renewal waits for.
type RenewalState string

// Renewal states.
const (
	RenewalScheduled        RenewalState = "scheduled" // nothing: the plan renews
	RenewalWaitsForMoney    RenewalState = "needs_money"
	RenewalWaitsForApproval RenewalState = "needs_agreement"
)

// Renewal is the next automatic renewal of a customer's plan (ADR-0055).
type Renewal struct {
	State RenewalState
	// AmountMinor is the price of the next term, MissingMinor what the
	// wallet lacks for it, PendingMinor the top-ups that wait for approval.
	AmountMinor  int64
	MissingMinor int64
	PendingMinor int64
	Currency     string
	// PlanName is the plan of the next term when it is another one.
	PlanName string
}

// Renewals returns the renewals of those of the users whose plan can renew
// by itself; the others are left out (payments.Service.Renewals, injected
// because payments imports this package).
type Renewals func(ctx context.Context, db database.DBTX, userIDs []uuid.UUID) (map[uuid.UUID]Renewal, error)

// QueueReminders records an expiry reminder for every active subscription
// that ends within a window and has no scheduled cancellation (the user
// chose to stop). The smallest window that applies is used, so a
// subscription bought with two days left gets the 7-day reminder once and
// the 1-day reminder once. It returns the number queued.
//
// A customer whose plan renews by itself gets no reminder when all is
// ready, and one that says what is missing when it is not. Each of the
// three messages is sent at most once per window, so a customer whose
// renewal starts to wait for something else hears of that too. A nil
// renewals means that no plan renews by itself.
func QueueReminders(ctx context.Context, pool *pgxpool.Pool, renewals Renewals) (int, error) {
	queued := 0
	// Keyset pages over (ends_at, id), one transaction each, so every due
	// subscription is visited even when already-reminded ones fill a page.
	var afterEnds time.Time
	afterID := uuid.Nil
	for {
		n, last, more, err := queueReminderPage(ctx, pool, renewals, afterEnds, afterID)
		queued += n
		if err != nil || !more {
			return queued, err
		}
		afterEnds, afterID = last.ends, last.id
	}
}

type dueReminder struct {
	id, user uuid.UUID
	plan     string
	ends     time.Time
	lastDay  bool
}

// reminder returns the message for d and its parameters, or no template.
func (d *dueReminder) reminder(r Renewal, renews bool) (Template, map[string]string) {
	data := map[string]string{"plan_name": d.plan, "ends_at": d.ends.UTC().Format(time.RFC3339)}
	if !renews {
		return SubscriptionExpiring, data
	}
	data["currency"] = r.Currency
	if r.PlanName != "" {
		data["plan_name"] = r.PlanName
	}
	switch r.State {
	case RenewalScheduled:
		return "", nil
	case RenewalWaitsForMoney:
		data["missing_minor"] = strconv.FormatInt(r.MissingMinor, 10)
		if r.PendingMinor > 0 {
			data["pending_minor"] = strconv.FormatInt(r.PendingMinor, 10)
		}
		return RenewalNeedsMoney, data
	case RenewalWaitsForApproval:
		data["amount_minor"] = strconv.FormatInt(r.AmountMinor, 10)
		return RenewalNeedsAgreement, data
	}
	delete(data, "currency")
	return SubscriptionExpiring, data
}

func queueReminderPage(ctx context.Context, pool *pgxpool.Pool, renewals Renewals, afterEnds time.Time, afterID uuid.UUID) (int, dueReminder, bool, error) {
	queued := 0
	var list []dueReminder
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queued, list = 0, nil
		rows, err := tx.Query(ctx, `
			SELECT s.id, s.user_id, s.plan_name, s.ends_at, s.ends_at - now() <= interval '1 day'
			FROM subscriptions s
			WHERE s.status = 'active' AND NOT s.cancel_at_period_end
			  AND s.ends_at > now() AND s.ends_at <= now() + interval '7 days'
			  AND (s.ends_at, s.id) > ($2, $3)
			ORDER BY s.ends_at, s.id LIMIT $1`, reminderPage, afterEnds, afterID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d dueReminder
			if err := rows.Scan(&d.id, &d.user, &d.plan, &d.ends, &d.lastDay); err != nil {
				rows.Close()
				return err
			}
			list = append(list, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var renewing map[uuid.UUID]Renewal
		if renewals != nil && len(list) > 0 {
			ids := make([]uuid.UUID, len(list))
			for i, d := range list {
				ids[i] = d.user
			}
			if renewing, err = renewals(ctx, tx, ids); err != nil {
				return err
			}
		}
		for _, d := range list {
			r, renews := renewing[d.user]
			template, data := d.reminder(r, renews)
			if template == "" {
				continue
			}
			window := reminderWindows[1].name
			if d.lastDay {
				window = reminderWindows[0].name
			}
			key := d.id.String() + ":" + d.ends.UTC().Format(time.RFC3339) + ":" + window
			ok, err := Notify(ctx, tx, d.user, template, key, data)
			if err != nil {
				return err
			}
			if ok {
				queued++
			}
		}
		return nil
	})
	if err != nil || len(list) < reminderPage {
		return queued, dueReminder{}, false, err
	}
	return queued, list[len(list)-1], true, nil
}

// ReminderTask queues the reminders every 15 minutes.
func ReminderTask(pool *pgxpool.Pool, renewals Renewals) periodic.Task {
	return periodic.Task{Name: "subscription_reminders", Interval: 15 * time.Minute, Run: func(ctx context.Context) error {
		_, err := QueueReminders(ctx, pool, renewals)
		return err
	}}
}
