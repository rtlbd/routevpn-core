package notifications_test

import (
	"context"
	"encoding/json"
	"errors"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// outbox is a mail.Sender that records messages and can fail.
type outbox struct {
	mu   sync.Mutex
	sent []mail.Message
	err  error
}

func (o *outbox) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	// The real builder must accept every message we produce.
	if _, _, err := mail.Build(&mailAddr, m, time.Now()); err != nil {
		return err
	}
	o.sent = append(o.sent, m)
	return nil
}

func newSender(t *testing.T, pool *pgxpool.Pool, o *outbox) *notifications.Sender {
	t.Helper()
	s, err := notifications.NewSender(pool, o, nil, "https://app.example.test/", logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func user(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	u, err := users.Create(context.Background(), pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func notify(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID, tmpl notifications.Template, key string, data map[string]string) (bool, error) {
	t.Helper()
	var ok bool
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		var err error
		ok, err = notifications.Notify(context.Background(), tx, uid, tmpl, key, data)
		return err
	})
	return ok, err
}

// deliver runs the queued send jobs as attempt n.
func deliver(t *testing.T, pool *pgxpool.Pool, s *notifications.Sender, attempt int) []error {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id, payload, max_attempts FROM jobs WHERE kind = $1 ORDER BY created_at`, notifications.KindSend)
	if err != nil {
		t.Fatal(err)
	}
	type j struct {
		id      uuid.UUID
		payload []byte
		max     int
	}
	var jobs []j
	for rows.Next() {
		var x j
		_ = rows.Scan(&x.id, &x.payload, &x.max)
		jobs = append(jobs, x)
	}
	rows.Close()
	var errs []error
	for _, x := range jobs {
		if err := s.Handle(context.Background(), &queue.Job{ID: x.id, Kind: notifications.KindSend, Payload: json.RawMessage(x.payload),
			Attempt: attempt, MaxAttempts: x.max}); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func status(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID) (string, int, *string) {
	t.Helper()
	var st string
	var attempts int
	var last *string
	if err := pool.QueryRow(context.Background(), `SELECT status, attempts, last_error FROM notifications WHERE user_id = $1 ORDER BY id DESC LIMIT 1`, uid).
		Scan(&st, &attempts, &last); err != nil {
		t.Fatal(err)
	}
	return st, attempts, last
}

func TestNotifyValidatesAndDeduplicates(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	uid := user(t, pool)
	at := time.Now().UTC().Format(time.RFC3339)
	for name, c := range map[string]struct {
		tmpl notifications.Template
		data map[string]string
	}{
		"unknown template":  {"nope", map[string]string{"occurred_at": at}},
		"missing parameter": {notifications.PaymentReceipt, map[string]string{"invoice_number": "1"}},
		"unknown parameter": {notifications.PasswordChanged, map[string]string{"occurred_at": at, "token": "x"}},
		"empty after clean": {notifications.PasswordChanged, map[string]string{"occurred_at": "\n\t"}},
	} {
		if _, err := notify(t, pool, uid, c.tmpl, "k", c.data); !errors.Is(err, notifications.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if ok, err := notify(t, pool, uid, notifications.PasswordChanged, "k1", map[string]string{"occurred_at": at}); !ok || err != nil {
		t.Fatalf("first: %v %v", ok, err)
	}
	if ok, err := notify(t, pool, uid, notifications.PasswordChanged, "k1", map[string]string{"occurred_at": at}); ok || err != nil {
		t.Fatalf("duplicate: %v %v", ok, err)
	}
	var jobs int
	_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1`, notifications.KindSend).Scan(&jobs)
	if jobs != 1 {
		t.Fatalf("jobs: %d", jobs)
	}
}

var mailAddr = netmail.Address{Name: "RouteVPN", Address: "no-reply@example.test"}

func TestDeliveryOutcomes(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	o := &outbox{}
	s := newSender(t, pool, o)
	ctx := context.Background()

	// Success; hostile parameters cannot add lines or headers.
	uid := user(t, pool)
	if _, err := notify(t, pool, uid, notifications.SubscriptionExpiring, "a", map[string]string{
		"plan_name": "Gold\r\nBcc: attacker@example.com ", "ends_at": "2026-12-01T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if errs := deliver(t, pool, s, 1); len(errs) != 0 {
		t.Fatal(errs)
	}
	if st, n, _ := status(t, pool, uid); st != "sent" || n != 1 || len(o.sent) != 1 {
		t.Fatalf("sent: %s %d %d", st, n, len(o.sent))
	}
	m := o.sent[0]
	if strings.Contains(m.Text, "\r") || strings.Contains(m.Text, "Bcc: attacker@example.com\n") ||
		!strings.Contains(m.Text, "GoldBcc: attacker@example.com subscription ends on 1 December 2026, 10:00 UTC") ||
		m.Subject != "Your RouteVPN subscription ends soon" {
		t.Fatalf("message: %q %q", m.Subject, m.Text)
	}
	// Delivered once: a second run does nothing.
	if errs := deliver(t, pool, s, 1); len(errs) != 0 || len(o.sent) != 1 {
		t.Fatalf("redelivery: %v %d", errs, len(o.sent))
	}

	// Transient failure: retried, then failed on the last attempt.
	uid2 := user(t, pool)
	_, _ = notify(t, pool, uid2, notifications.MFAEnabled, "b", map[string]string{"occurred_at": time.Now().UTC().Format(time.RFC3339)})
	o.err = errors.New("connection refused")
	if errs := deliver(t, pool, s, 1); len(errs) != 1 || queue.IsPermanent(errs[0]) {
		t.Fatalf("transient: %v", errs)
	}
	if st, n, last := status(t, pool, uid2); st != "pending" || n != 1 || last == nil {
		t.Fatalf("after a transient failure: %s %d %v", st, n, last)
	}
	if errs := deliver(t, pool, s, 8); len(errs) != 1 || !queue.IsPermanent(errs[0]) {
		t.Fatalf("last attempt: %v", errs)
	}
	if st, _, _ := status(t, pool, uid2); st != "failed" {
		t.Fatalf("after the last attempt: %s", st)
	}

	// Permanent SMTP rejection fails at once.
	uid3 := user(t, pool)
	_, _ = notify(t, pool, uid3, notifications.MFADisabled, "c", map[string]string{"occurred_at": time.Now().UTC().Format(time.RFC3339)})
	o.err = &textproto.Error{Code: 550, Msg: "no such user"}
	if errs := deliver(t, pool, s, 1); len(errs) != 1 || !queue.IsPermanent(errs[0]) {
		t.Fatalf("permanent: %v", errs)
	}
	if st, _, _ := status(t, pool, uid3); st != "failed" {
		t.Fatalf("after a permanent failure: %s", st)
	}

	// A suspended account is skipped.
	o.err = nil
	uid4 := user(t, pool)
	_, _ = notify(t, pool, uid4, notifications.PasswordChanged, "d", map[string]string{"occurred_at": time.Now().UTC().Format(time.RFC3339)})
	if err := users.Suspend(ctx, pool, uid4, "test"); err != nil {
		t.Fatal(err)
	}
	deliver(t, pool, s, 1)
	if st, _, _ := status(t, pool, uid4); st != "skipped" {
		t.Fatalf("suspended: %s", st)
	}

	// Inbox: own notifications only; read marks are idempotent.
	list, err := notifications.List(ctx, pool, uid, uuid.Nil, 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if _, err := notifications.MarkRead(ctx, pool, uid2, list[0].ID); !errors.Is(err, notifications.ErrNotFound) {
		t.Fatalf("another user's notification: %v", err)
	}
	n1, err := notifications.MarkRead(ctx, pool, uid, list[0].ID)
	if err != nil || n1.ReadAt == nil {
		t.Fatalf("read: %+v %v", n1, err)
	}
	n2, _ := notifications.MarkRead(ctx, pool, uid, list[0].ID)
	if !n2.ReadAt.Equal(*n1.ReadAt) {
		t.Fatal("read time changed")
	}
	if c, _ := notifications.UnreadCount(ctx, pool, uid); c != 0 {
		t.Fatalf("unread: %d", c)
	}
}

func TestEveryTemplateRenders(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	s := newSender(t, pool, &outbox{})
	at := "2026-12-01T10:00:00Z"
	for tmpl, data := range map[notifications.Template]map[string]string{
		notifications.SubscriptionExpiring:    {"plan_name": "Gold", "ends_at": at},
		notifications.PaymentReceipt:          {"invoice_number": "17", "amount_minor": "30000", "currency": "BDT", "plan_name": "Gold", "ends_at": at},
		notifications.PaymentRefunded:         {"invoice_number": "17", "amount_minor": "1500", "currency": "JPY"},
		notifications.CardRedeemed:            {"plan_name": "Gold", "ends_at": at},
		notifications.BandwidthLimitReached:   {"plan_name": "Gold", "term_ends_at": at},
		notifications.PasswordChanged:         {"occurred_at": at},
		notifications.MFAEnabled:              {"occurred_at": at},
		notifications.MFADisabled:             {"occurred_at": at},
		notifications.NewSignIn:               {"occurred_at": at, "ip": "203.0.113.9", "device": "Mozilla/5.0 (Android 16)"},
		notifications.RefreshTokenReused:      {"occurred_at": at},
		notifications.VPNConfigurationChanged: {"occurred_at": at},
		notifications.DatabaseRestore: {"occurred_at": at, "outcome": "failed", "method": "pitr",
			"requested_by": "admin@example.test", "operation_id": "0b5c"},
		notifications.PasskeyAdded:          {"occurred_at": at, "name": "iPhone"},
		notifications.PasskeyRemoved:        {"occurred_at": at, "name": "iPhone"},
		notifications.ResellerAPIKeyCreated: {"occurred_at": at, "name": "My shop"},
		notifications.WalletToppedUp:        {"amount_minor": "50000", "currency": "BDT", "balance_minor": "120000"},
		notifications.WalletTopupRejected:   {"amount_minor": "50000", "currency": "BDT", "reference": "ABC123XYZ9", "reason": "No such payment"},
		notifications.SubscriptionRenewed:   {"invoice_number": "17", "amount_minor": "30000", "currency": "BDT", "plan_name": "Gold", "ends_at": at},
		notifications.RenewalNeedsMoney:     {"plan_name": "Gold", "missing_minor": "12000", "currency": "BDT", "ends_at": at},
		notifications.RenewalNeedsAgreement: {"plan_name": "Gold", "amount_minor": "35000", "currency": "BDT", "ends_at": at},
	} {
		m, err := s.Render(&notifications.Notification{Template: tmpl, Data: data})
		if err != nil || m.Subject == "" || m.Text == "" {
			t.Fatalf("%s: %+v %v", tmpl, m, err)
		}
		m.To = "someone@example.com"
		if _, _, err := mail.Build(&mailAddr, m, time.Now()); err != nil {
			t.Fatalf("%s does not build: %v", tmpl, err)
		}
		switch tmpl {
		case notifications.PaymentReceipt:
			if !strings.Contains(m.Text, "BDT 300.00") {
				t.Fatalf("receipt amount: %q", m.Text)
			}
		case notifications.PaymentRefunded:
			if !strings.Contains(m.Text, "JPY 1500") || !strings.Contains(m.Text, "wallet") {
				t.Fatalf("refund amount: %q", m.Text)
			}
		case notifications.WalletToppedUp:
			if !strings.Contains(m.Text, "BDT 500.00") || !strings.Contains(m.Text, "BDT 1200.00") {
				t.Fatalf("top-up: %q", m.Text)
			}
		case notifications.WalletTopupRejected:
			if !strings.Contains(m.Text, "BDT 500.00") || !strings.Contains(m.Text, "ABC123XYZ9") || !strings.Contains(m.Text, "No such payment") {
				t.Fatalf("rejected top-up: %q", m.Text)
			}
		case notifications.SubscriptionRenewed, notifications.RenewalNeedsMoney, notifications.RenewalNeedsAgreement:
			sum := map[notifications.Template]string{notifications.SubscriptionRenewed: "BDT 300.00", notifications.RenewalNeedsMoney: "BDT 120.00",
				notifications.RenewalNeedsAgreement: "BDT 350.00"}[tmpl]
			for _, want := range []string{sum, "Gold", "1 December 2026", "https://app.example.test/app/billing"} {
				if !strings.Contains(m.Text, want) {
					t.Fatalf("%s lacks %q: %q", tmpl, want, m.Text)
				}
			}
		case notifications.PasswordChanged, notifications.RefreshTokenReused:
			if !strings.Contains(m.Text, "https://app.example.test/forgot-password") {
				t.Fatalf("security link: %q", m.Text)
			}
		case notifications.NewSignIn:
			if !strings.Contains(m.Text, "Address: 203.0.113.9") || !strings.Contains(m.Text, "Device: Mozilla/5.0 (Android 16)") ||
				!strings.Contains(m.Text, "/forgot-password") {
				t.Fatalf("new sign-in: %q", m.Text)
			}
		case notifications.VPNConfigurationChanged:
			if !strings.Contains(m.Text, "https://app.example.test/app/devices") || !strings.Contains(m.Text, "1 December 2026") {
				t.Fatalf("configuration changed: %q", m.Text)
			}
		case notifications.PasskeyAdded, notifications.PasskeyRemoved:
			if !strings.Contains(m.Text, `"iPhone"`) || !strings.Contains(m.Text, "/forgot-password") || !strings.Contains(m.Subject, "passkey") {
				t.Fatalf("passkey notice: %+v", m)
			}
		case notifications.ResellerAPIKeyCreated:
			if !strings.Contains(m.Text, `"My shop"`) || !strings.Contains(m.Text, "https://app.example.test/reseller/api") {
				t.Fatalf("API key notice: %+v", m)
			}
		case notifications.DatabaseRestore:
			if !strings.Contains(m.Subject, "FAILED") || !strings.Contains(m.Text, "point-in-time") ||
				!strings.Contains(m.Text, "https://app.example.test/admin/backups") {
				t.Fatalf("restore failed: %+v", m)
			}
		default:
			// The remaining templates are covered by the checks above.
		}
	}
	for outcome, subject := range map[string]string{"requested": "requested", "succeeded": "restored"} {
		m, err := s.Render(&notifications.Notification{Template: notifications.DatabaseRestore, Data: map[string]string{
			"occurred_at": at, "outcome": outcome, "method": "logical", "requested_by": "admin@example.test", "operation_id": "0b5c"}})
		if err != nil || !strings.Contains(m.Subject, subject) || !strings.Contains(m.Text, "logical backup") ||
			!strings.Contains(m.Text, "admin@example.test") {
			t.Fatalf("restore %s: %+v %v", outcome, m, err)
		}
	}
	// Money that waits for approval is not asked for again.
	for pending, want := range map[string]struct{ has, lacks string }{
		"5000":  {"Your top-up of BDT 50.00 waits for our approval. Please do not send that money again.\n\nAdd the other BDT 70.00 at", "nothing more to pay"},
		"12000": {"Your top-up of BDT 120.00 waits for our approval. Please do not send that money again. It is enough, so there is nothing more to pay.", "Add"},
		"20000": {"Your top-up of BDT 200.00 waits for our approval.", "Add"},
	} {
		m, err := s.Render(&notifications.Notification{Template: notifications.RenewalNeedsMoney, Data: map[string]string{
			"plan_name": "Gold", "missing_minor": "12000", "pending_minor": pending, "currency": "BDT", "ends_at": at}})
		if err != nil || !strings.Contains(m.Text, want.has) || strings.Contains(m.Subject+m.Text, want.lacks) ||
			!strings.Contains(m.Text, "https://app.example.test/app/billing") {
			t.Fatalf("pending %s: %+v %v", pending, m, err)
		}
	}
	if _, err := s.Render(&notifications.Notification{Template: "nope"}); err == nil {
		t.Fatal("unknown template rendered")
	}
}

func TestReminders(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var planID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('gold', 'Gold', 30, 1) RETURNING id`).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	sub := func(endsIn time.Duration, cancel bool) uuid.UUID {
		uid := user(t, pool)
		if _, err := pool.Exec(ctx, `UPDATE users SET status = 'active', email_verified_at = now() WHERE id = $1`, uid); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit,
			tier, allowed_regions, starts_at, ends_at, cancel_at_period_end)
			VALUES ($1, $2, 'active', 'admin', 'gold', 'Gold', 30, 1, 'standard', '{}', now() - interval '20 days', now() + make_interval(secs => $3), $4)`,
			uid, planID, endsIn.Seconds(), cancel); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	week := sub(3*24*time.Hour, false)
	day := sub(12*time.Hour, false)
	far := sub(20*24*time.Hour, false)
	cancelled := sub(2*24*time.Hour, true)
	n, err := notifications.QueueReminders(ctx, pool, nil)
	if err != nil || n != 2 {
		t.Fatalf("queued %d %v", n, err)
	}
	keys := map[uuid.UUID]string{}
	rows, _ := pool.Query(ctx, `SELECT user_id, dedup_key FROM notifications WHERE template = 'subscription_expiring'`)
	for rows.Next() {
		var u uuid.UUID
		var k string
		_ = rows.Scan(&u, &k)
		keys[u] = k
	}
	rows.Close()
	if !strings.HasSuffix(keys[week], ":7d") || !strings.HasSuffix(keys[day], ":1d") || keys[far] != "" || keys[cancelled] != "" {
		t.Fatalf("reminders: %v", keys)
	}
	// Idempotent: nothing new on the next run.
	if n, err := notifications.QueueReminders(ctx, pool, nil); err != nil || n != 0 {
		t.Fatalf("second run: %d %v", n, err)
	}
	// The 7-day reminder is followed by the 1-day one when the time comes.
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = now() + interval '6 hours' WHERE user_id = $1`, week); err != nil {
		t.Fatal(err)
	}
	if n, err := notifications.QueueReminders(ctx, pool, nil); err != nil || n != 1 {
		t.Fatalf("1-day reminder: %d %v", n, err)
	}
	// Pages: already-reminded subscriptions never hide later ones.
	defer notifications.SetReminderPage(1)()
	late := sub(5*24*time.Hour, false)
	if n, err := notifications.QueueReminders(ctx, pool, nil); err != nil || n != 1 {
		t.Fatalf("paged run: %d %v", n, err)
	}
	var got int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1`, late).Scan(&got); err != nil || got != 1 {
		t.Fatalf("late subscription reminders: %d %v", got, err)
	}
}
