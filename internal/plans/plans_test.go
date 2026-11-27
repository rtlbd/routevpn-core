package plans_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ptr[T any](v T) *T { return &v }

func staff(t *testing.T, pool *pgxpool.Pool, role string) *authctx.Principal {
	t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, pool, u.ID, role, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := admin.Repository{}.UserPermissions(ctx, pool, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &authctx.Principal{UserID: u.ID, Permissions: perms}
}

func TestCreateValidateAndCatalogue(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	svc := plans.NewService(pool)
	ctx := context.Background()
	boss := staff(t, pool, admin.RoleSuperadmin)
	support := staff(t, pool, admin.RoleSupport)

	if _, err := svc.Create(ctx, support, "basic", plans.Fields{}); !errors.Is(err, plans.ErrForbidden) {
		t.Fatalf("support create: %v", err)
	}
	var ve *users.ValidationError
	if _, err := svc.Create(ctx, boss, "Bad Code", plans.Fields{}); !errors.As(err, &ve) || len(ve.Fields) != 4 {
		t.Fatalf("missing fields: %v", err)
	}
	bad := []plans.Fields{
		{Name: ptr("x"), DurationDays: ptr(0), DeviceLimit: ptr(1)},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(101)},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), BandwidthLimitBytes: ptr(int64(0))},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), AllowedRegions: &[]string{"US East"}},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), Prices: &[]plans.Price{{Currency: "usd", AmountMinor: 100}, {Currency: "USD", AmountMinor: 200}}},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), Prices: &[]plans.Price{{Currency: "EURO", AmountMinor: 1}}},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), Prices: &[]plans.Price{{Currency: "EUR", AmountMinor: -1}}},
		{Name: ptr("  "), DurationDays: ptr(30), DeviceLimit: ptr(1)},
		{Name: ptr("x"), DurationDays: ptr(30), DeviceLimit: ptr(1), Status: ptr(plans.StatusArchived)},
	}
	for i, f := range bad {
		if _, err := svc.Create(ctx, boss, "plan-bad", f); !errors.As(err, &ve) {
			t.Errorf("case %d accepted: %v", i, err)
		}
	}

	p, err := svc.Create(ctx, boss, " Monthly ", plans.Fields{
		Name: ptr(" Monthly "), DurationDays: ptr(30), DeviceLimit: ptr(3), Tier: ptr("Premium"),
		AllowedRegions: &[]string{"us-east", "SG", "sg"},
		Prices:         &[]plans.Price{{Currency: "usd", AmountMinor: 499}, {Currency: "BDT", AmountMinor: 55000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Code != "monthly" || p.Name != "Monthly" || p.Tier != "premium" || !p.Public || p.Status != plans.StatusActive ||
		len(p.AllowedRegions) != 2 || p.AllowedRegions[0] != "sg" || p.BandwidthLimitBytes != nil ||
		len(p.Prices) != 2 || p.Prices[0].Currency != "BDT" || p.Prices[1].AmountMinor != 499 {
		t.Fatalf("plan: %+v", p)
	}
	if _, err := svc.Create(ctx, boss, "monthly", plans.Fields{Name: ptr("x"), DurationDays: ptr(1), DeviceLimit: ptr(1)}); !errors.Is(err, plans.ErrCodeTaken) {
		t.Fatalf("duplicate code: %v", err)
	}
	hidden, err := svc.Create(ctx, boss, "trial", plans.Fields{Name: ptr("Trial"), DurationDays: ptr(7), DeviceLimit: ptr(1), Public: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}

	cat, _ := svc.Catalogue(ctx)
	if len(cat) != 1 || cat[0].ID != p.ID {
		t.Fatalf("catalogue: %v", cat)
	}
	if all, _ := svc.AdminList(ctx, support); len(all) != 2 {
		t.Fatalf("admin list: %d", len(all))
	}
	if _, err := svc.AdminList(ctx, &authctx.Principal{UserID: uuid.New()}); !errors.Is(err, plans.ErrForbidden) {
		t.Fatalf("customer admin list: %v", err)
	}

	// Archive, edit, restore.
	got, err := svc.Update(ctx, boss, p.ID, plans.Fields{Status: ptr(plans.StatusArchived), DeviceLimit: ptr(5),
		BandwidthLimitBytes: ptr(int64(1 << 30)), Prices: &[]plans.Price{{Currency: "EUR", AmountMinor: 450}}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != plans.StatusArchived || got.ArchivedAt == nil || got.DeviceLimit != 5 || *got.BandwidthLimitBytes != 1<<30 ||
		len(got.Prices) != 1 || got.Prices[0].Currency != "EUR" {
		t.Fatalf("updated: %+v", got)
	}
	if cat, _ := svc.Catalogue(ctx); len(cat) != 0 {
		t.Fatal("archived plan must leave the catalogue")
	}
	got, err = svc.Update(ctx, boss, p.ID, plans.Fields{Status: ptr(plans.StatusActive), ClearBandwidthLimit: true})
	if err != nil || got.Status != plans.StatusActive || got.ArchivedAt != nil || got.BandwidthLimitBytes != nil {
		t.Fatalf("restored: %+v %v", got, err)
	}
	// A price-only change still moves updated_at.
	before := got.UpdatedAt
	got, err = svc.Update(ctx, boss, p.ID, plans.Fields{Prices: &[]plans.Price{{Currency: "USD", AmountMinor: 599}}})
	if err != nil || !got.UpdatedAt.After(before) || len(got.Prices) != 1 || got.Prices[0].AmountMinor != 599 {
		t.Fatalf("price-only update: %+v %v", got, err)
	}
	if _, err := svc.Update(ctx, boss, uuid.New(), plans.Fields{Name: ptr("x")}); !errors.Is(err, plans.ErrNotFound) {
		t.Fatalf("unknown plan: %v", err)
	}
	if _, err := svc.Update(ctx, support, hidden.ID, plans.Fields{Name: ptr("x")}); !errors.Is(err, plans.ErrForbidden) {
		t.Fatalf("support update: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action IN ('admin.plan_created', 'admin.plan_updated')`).Scan(&n)
	if n != 5 {
		t.Fatalf("audit entries: %d", n)
	}
}
