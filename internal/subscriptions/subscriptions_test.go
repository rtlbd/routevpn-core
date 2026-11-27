package subscriptions_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	users *users.Service
	plans *plans.Service
	subs  *subscriptions.Service
	boss  *authctx.Principal // superadmin
	plan  *plans.Plan
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	f := &fixture{t: t, pool: pool}
	rbac := admin.Repository{}
	f.users = users.NewService(pool, rbac, auth.Repository{}, rbac)
	f.plans = plans.NewService(pool)
	f.subs = subscriptions.NewService(pool, f.users, logger.Discard(), nil)
	f.users.AddLifecycleHook(f.subs)
	f.boss = f.staff(admin.RoleSuperadmin)
	var err error
	f.plan, err = f.plans.Create(context.Background(), f.boss, "monthly", plans.Fields{
		Name: ptr("Monthly"), DurationDays: ptr(30), DeviceLimit: ptr(3), BandwidthLimitBytes: ptr(int64(100 << 30)),
		Tier: ptr("standard"), AllowedRegions: &[]string{"sg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// customer returns an active (verified) account.
func (f *fixture) customer() uuid.UUID {
	f.t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, f.pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := users.MarkEmailVerified(ctx, f.pool, u.ID); err != nil {
		f.t.Fatal(err)
	}
	return u.ID
}

func (f *fixture) staff(role string) *authctx.Principal {
	f.t.Helper()
	id := f.customer()
	ctx := context.Background()
	if err := (admin.Repository{}).GrantRole(ctx, f.pool, id, role, nil); err != nil {
		f.t.Fatal(err)
	}
	perms, err := admin.Repository{}.UserPermissions(ctx, f.pool, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return &authctx.Principal{UserID: id, Permissions: perms}
}

func (f *fixture) history(id uuid.UUID) []string {
	f.t.Helper()
	h, err := f.subs.History(context.Background(), f.boss, id)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make([]string, len(h))
	for i, e := range h {
		out[i] = e.Event
	}
	return out
}

// revokeJobs returns the vpn.revoke_peers payloads targeting user.
func (f *fixture) revokeJobs(user uuid.UUID) []provisioning.RevokePeers {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(),
		`SELECT payload FROM jobs WHERE kind = $1 AND queue = $2 AND payload->>'user_id' = $3 ORDER BY created_at`,
		provisioning.KindRevokePeers, provisioning.Queue, user.String())
	if err != nil {
		f.t.Fatal(err)
	}
	var out []provisioning.RevokePeers
	for rows.Next() {
		var b []byte
		_ = rows.Scan(&b)
		var p provisioning.RevokePeers
		if err := json.Unmarshal(b, &p); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, p)
	}
	rows.Close()
	return out
}

func (f *fixture) expireJobs(id uuid.UUID) int {
	var n int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'subscription_id' = $2`,
		subscriptions.KindExpire, id.String()).Scan(&n)
	return n
}

// endNow moves a subscription's end into the past (as if time passed).
func (f *fixture) endNow(id uuid.UUID) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE subscriptions SET starts_at = now() - interval '31 days', ends_at = now() - interval '1 hour' WHERE id = $1`, id); err != nil {
		f.t.Fatal(err)
	}
}

func TestGrantSnapshotAndHistory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.customer()
	before := time.Now()
	s, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, "welcome")
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != subscriptions.StatusActive || s.DeviceLimit != 3 || s.PlanCode != "monthly" || s.Source != "admin" ||
		*s.BandwidthLimitBytes != 100<<30 || len(s.AllowedRegions) != 1 || *s.GrantedBy != f.boss.UserID {
		t.Fatalf("subscription: %+v", s)
	}
	if d := s.EndsAt.Sub(s.StartsAt); d != 30*24*time.Hour {
		t.Fatalf("period %s", d)
	}
	if s.StartsAt.Before(before.Add(-time.Minute)) || s.StartsAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("starts_at %s", s.StartsAt)
	}
	// The expiry job is scheduled at the end of the period.
	var runAt time.Time
	if err := f.pool.QueryRow(ctx, `SELECT run_at FROM jobs WHERE kind = $1`, subscriptions.KindExpire).Scan(&runAt); err != nil || !runAt.Equal(s.EndsAt) {
		t.Fatalf("expiry job run_at %s vs %s (%v)", runAt, s.EndsAt, err)
	}
	if h := f.history(s.ID); len(h) != 1 || h[0] != "activated" {
		t.Fatalf("history %v", h)
	}

	// Editing the plan does not change the existing contract.
	if _, err := f.plans.Update(ctx, f.boss, f.plan.ID, plans.Fields{DeviceLimit: ptr(1), DurationDays: ptr(1)}); err != nil {
		t.Fatal(err)
	}
	cur, _ := f.subs.Current(ctx, u)
	if cur.DeviceLimit != 3 || cur.DurationDays != 30 {
		t.Fatalf("snapshot changed: %+v", cur)
	}

	if _, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, ""); !errors.Is(err, subscriptions.ErrHasCurrent) {
		t.Fatalf("second grant: %v", err)
	}
	// Archived plans cannot be granted; pending accounts are not eligible.
	if _, err := f.plans.Update(ctx, f.boss, f.plan.ID, plans.Fields{Status: ptr(plans.StatusArchived)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Grant(ctx, f.boss, f.customer(), f.plan.ID, ""); !errors.Is(err, subscriptions.ErrPlanArchived) {
		t.Fatalf("archived plan: %v", err)
	}
	pending, _ := users.Create(ctx, f.pool, "pending@example.com", "!")
	if _, err := f.subs.Grant(ctx, f.boss, pending.ID, f.plan.ID, ""); !errors.Is(err, subscriptions.ErrAccountNotEligible) {
		t.Fatalf("pending account: %v", err)
	}
	if _, err := f.subs.Grant(ctx, f.boss, f.customer(), uuid.New(), ""); !errors.Is(err, plans.ErrNotFound) {
		t.Fatalf("unknown plan: %v", err)
	}
	if res, err := audit.Verify(ctx, f.pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}
}

func TestConcurrentGrantsYieldOneSubscription(t *testing.T) {
	f := newFixture(t)
	u := f.customer()
	const n = 10
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.subs.Grant(context.Background(), f.boss, u, f.plan.ID, "")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, subscriptions.ErrHasCurrent):
			t.Errorf("unexpected: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d grants succeeded", ok)
	}
}

func TestExtendCountsFromLaterOfNowAndEnd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s, _ := f.subs.Grant(ctx, f.boss, f.customer(), f.plan.ID, "")
	ext, err := f.subs.Extend(ctx, f.boss, s.ID, 10, "goodwill")
	if err != nil {
		t.Fatal(err)
	}
	if ext.EndsAt.Sub(s.EndsAt) != 10*24*time.Hour {
		t.Fatalf("extension from future end: %s", ext.EndsAt.Sub(s.EndsAt))
	}
	// Period over but not yet expired: the extension starts now, not at the
	// old end (no retroactive time).
	f.endNow(s.ID)
	ext, err = f.subs.Extend(ctx, f.boss, s.ID, 5, "")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(ext.EndsAt); d < 5*24*time.Hour-time.Minute || d > 5*24*time.Hour+time.Minute {
		t.Fatalf("extension of a lapsed period ends in %s", d)
	}
	if n := f.expireJobs(s.ID); n != 3 {
		t.Fatalf("expiry jobs %d, want one per end time", n)
	}
	var ve *users.ValidationError
	for _, days := range []int{0, -1, subscriptions.MaxExtendDays + 1} {
		if _, err := f.subs.Extend(ctx, f.boss, s.ID, days, ""); !errors.As(err, &ve) {
			t.Errorf("days=%d: %v", days, err)
		}
	}
	if h := f.history(s.ID); len(h) != 3 || h[1] != "extended" || h[2] != "extended" {
		t.Fatalf("history %v", h)
	}
	// An old expiry job (for a superseded end) is a no-op.
	if changed, err := f.subs.Expire(ctx, s.ID); err != nil || changed {
		t.Fatalf("expire before end: %v %v", changed, err)
	}
}

func TestSuspendReactivateCancel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.customer()
	s, _ := f.subs.Grant(ctx, f.boss, u, f.plan.ID, "")
	var ve *users.ValidationError
	if _, err := f.subs.Suspend(ctx, f.boss, s.ID, ""); !errors.As(err, &ve) {
		t.Fatalf("suspend without reason: %v", err)
	}
	got, err := f.subs.Suspend(ctx, f.boss, s.ID, "chargeback")
	if err != nil || got.Status != subscriptions.StatusSuspended || *got.SuspendReason != "chargeback" || got.SuspendedAt == nil {
		t.Fatalf("suspend: %+v %v", got, err)
	}
	if jobs := f.revokeJobs(u); len(jobs) != 1 || jobs[0].Reason != provisioning.ReasonSubscriptionSuspended {
		t.Fatalf("revoke jobs after suspend: %+v", jobs)
	}
	if _, err := f.subs.Suspend(ctx, f.boss, s.ID, "again"); !errors.Is(err, subscriptions.ErrInvalidState) {
		t.Fatalf("double suspend: %v", err)
	}
	if got, err = f.subs.Reactivate(ctx, f.boss, s.ID); err != nil || got.Status != subscriptions.StatusActive || got.SuspendedAt != nil {
		t.Fatalf("reactivate: %+v %v", got, err)
	}
	if _, err := f.subs.Reactivate(ctx, f.boss, s.ID); !errors.Is(err, subscriptions.ErrInvalidState) {
		t.Fatalf("reactivate active: %v", err)
	}

	if got, err = f.subs.Cancel(ctx, f.boss, s.ID, true, "customer asked"); err != nil || !got.CancelAtPeriodEnd || got.Status != subscriptions.StatusActive {
		t.Fatalf("schedule cancel: %+v %v", got, err)
	}
	if _, err := f.subs.Cancel(ctx, f.boss, s.ID, true, ""); !errors.Is(err, subscriptions.ErrInvalidState) {
		t.Fatalf("schedule twice: %v", err)
	}
	if got, err = f.subs.WithdrawCancellation(ctx, f.boss, s.ID); err != nil || got.CancelAtPeriodEnd {
		t.Fatalf("withdraw: %+v %v", got, err)
	}
	if _, err := f.subs.WithdrawCancellation(ctx, f.boss, s.ID); !errors.Is(err, subscriptions.ErrInvalidState) {
		t.Fatalf("withdraw twice: %v", err)
	}
	if got, err = f.subs.Cancel(ctx, f.boss, s.ID, false, "fraud"); err != nil || got.Status != subscriptions.StatusCancelled ||
		got.EndedAt == nil || *got.EndReason != "cancelled" {
		t.Fatalf("cancel now: %+v %v", got, err)
	}
	if jobs := f.revokeJobs(u); len(jobs) != 2 || jobs[1].Reason != provisioning.ReasonSubscriptionEnded {
		t.Fatalf("revoke jobs after cancel: %+v", jobs)
	}
	for name, op := range map[string]func() error{
		"extend":     func() error { _, err := f.subs.Extend(ctx, f.boss, s.ID, 1, ""); return err },
		"suspend":    func() error { _, err := f.subs.Suspend(ctx, f.boss, s.ID, "x"); return err },
		"cancel":     func() error { _, err := f.subs.Cancel(ctx, f.boss, s.ID, false, ""); return err },
		"reactivate": func() error { _, err := f.subs.Reactivate(ctx, f.boss, s.ID); return err },
	} {
		if err := op(); !errors.Is(err, subscriptions.ErrInvalidState) {
			t.Errorf("%s on cancelled: %v", name, err)
		}
	}
	want := []string{"activated", "suspended", "reactivated", "cancellation_scheduled", "cancellation_withdrawn", "cancelled"}
	if h := f.history(s.ID); len(h) != len(want) {
		t.Fatalf("history %v", h)
	} else {
		for i := range want {
			if h[i] != want[i] {
				t.Fatalf("history %v", h)
			}
		}
	}
	// A new subscription can be granted once the old one ended.
	if _, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, ""); err != nil {
		t.Fatalf("grant after cancel: %v", err)
	}
}

func TestExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, u2, u3 := f.customer(), f.customer(), f.customer()
	s1, _ := f.subs.Grant(ctx, f.boss, u1, f.plan.ID, "")
	s2, _ := f.subs.Grant(ctx, f.boss, u2, f.plan.ID, "")
	s3, _ := f.subs.Grant(ctx, f.boss, u3, f.plan.ID, "")
	if changed, err := f.subs.Expire(ctx, s1.ID); err != nil || changed {
		t.Fatalf("expire before end: %v %v", changed, err)
	}
	f.endNow(s1.ID)
	changed, err := f.subs.Expire(ctx, s1.ID)
	if err != nil || !changed {
		t.Fatalf("expire: %v %v", changed, err)
	}
	got, _ := f.subs.AdminGet(ctx, f.boss, s1.ID)
	if got.Status != subscriptions.StatusExpired || *got.EndReason != "expired" {
		t.Fatalf("expired: %+v", got)
	}
	if changed, _ := f.subs.Expire(ctx, s1.ID); changed {
		t.Fatal("expiry must be idempotent")
	}
	if jobs := f.revokeJobs(u1); len(jobs) != 1 || jobs[0].Reason != provisioning.ReasonSubscriptionEnded {
		t.Fatalf("expiry must queue peer revocation: %+v", jobs)
	}
	if h := f.history(s1.ID); h[len(h)-1] != "expired" {
		t.Fatalf("history %v", h)
	}

	// Cancellation at period end ends as cancelled; a suspended subscription
	// also ends when its period is over.
	if _, err := f.subs.Cancel(ctx, f.boss, s2.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Suspend(ctx, f.boss, s3.ID, "review"); err != nil {
		t.Fatal(err)
	}
	f.endNow(s2.ID)
	f.endNow(s3.ID)
	n, err := f.subs.SweepDue(ctx)
	if err != nil || n != 2 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	got2, _ := f.subs.AdminGet(ctx, f.boss, s2.ID)
	got3, _ := f.subs.AdminGet(ctx, f.boss, s3.ID)
	if got2.Status != subscriptions.StatusCancelled || *got2.EndReason != "cancelled_at_period_end" ||
		got3.Status != subscriptions.StatusExpired || got3.SuspendedAt != nil {
		t.Fatalf("swept: %+v / %+v", got2, got3)
	}
	if n, _ := f.subs.SweepDue(ctx); n != 0 {
		t.Fatalf("second sweep: %d", n)
	}
	var system int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'subscriptions.ended' AND actor_type = 'system'`).Scan(&system)
	if system != 3 {
		t.Fatalf("system audit entries: %d", system)
	}
}

func TestReactivateAfterPeriodEndExpires(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s, _ := f.subs.Grant(ctx, f.boss, f.customer(), f.plan.ID, "")
	if _, err := f.subs.Suspend(ctx, f.boss, s.ID, "x"); err != nil {
		t.Fatal(err)
	}
	f.endNow(s.ID)
	got, err := f.subs.Reactivate(ctx, f.boss, s.ID)
	if err != nil || got.Status != subscriptions.StatusExpired {
		t.Fatalf("reactivate lapsed: %+v %v", got, err)
	}
}

func TestAuthorization(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	support := f.staff(admin.RoleSupport)
	adm := f.staff(admin.RoleAdmin)
	cust := f.customer()
	if _, err := f.subs.Grant(ctx, support, cust, f.plan.ID, ""); !errors.Is(err, subscriptions.ErrForbidden) {
		t.Fatalf("support grant: %v", err)
	}
	if _, err := f.subs.Grant(ctx, adm, adm.UserID, f.plan.ID, ""); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self grant: %v", err)
	}
	if _, err := f.subs.Grant(ctx, adm, f.boss.UserID, f.plan.ID, ""); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("hierarchy: %v", err)
	}
	s, err := f.subs.Grant(ctx, adm, cust, f.plan.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.subs.Extend(ctx, support, s.ID, 1, ""); !errors.Is(err, subscriptions.ErrForbidden) {
		t.Fatalf("support extend: %v", err)
	}
	if _, err := f.subs.AdminGet(ctx, support, s.ID); err != nil {
		t.Fatalf("support read: %v", err)
	}
	if _, err := f.subs.AdminGet(ctx, &authctx.Principal{UserID: cust}, s.ID); !errors.Is(err, subscriptions.ErrForbidden) {
		t.Fatalf("customer admin read: %v", err)
	}
	if _, err := f.subs.Extend(ctx, adm, uuid.New(), 1, ""); !errors.Is(err, subscriptions.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	// Listing.
	list, next, err := f.subs.AdminList(ctx, support, subscriptions.Filter{UserID: &cust, Limit: 10})
	if err != nil || len(list) != 1 || next != nil {
		t.Fatalf("list: %v %v %v", list, next, err)
	}
	own, _, err := f.subs.ListOwn(ctx, &authctx.Principal{UserID: cust}, nil, 10)
	if err != nil || len(own) != 1 {
		t.Fatalf("own: %v %v", own, err)
	}
}

func TestPaginationAndAccountDeletion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.customer()
	for i := 0; i < 3; i++ {
		s, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.subs.Cancel(ctx, f.boss, s.ID, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := f.subs.Grant(ctx, f.boss, u, f.plan.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	p := &authctx.Principal{UserID: u}
	page1, next, _ := f.subs.ListOwn(ctx, p, nil, 3)
	page2, next2, _ := f.subs.ListOwn(ctx, p, next, 3)
	if len(page1) != 3 || page1[0].ID != cur.ID || len(page2) != 1 || next2 != nil {
		t.Fatalf("pages %d %d", len(page1), len(page2))
	}

	// Deleting the account cancels the current subscription in the same
	// transaction (lifecycle hook).
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		return f.users.DeleteAccount(ctx, tx, u, audit.User(u, "users.self_deleted").Target("user", u.String()))
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.subs.AdminGet(ctx, f.boss, cur.ID)
	if got.Status != subscriptions.StatusCancelled || *got.EndReason != "account_deleted" {
		t.Fatalf("after deletion: %+v", got)
	}
	if c, _ := f.subs.Current(ctx, u); c != nil {
		t.Fatal("deleted account still has a current subscription")
	}
}
