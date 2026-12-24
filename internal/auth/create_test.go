package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// fakeSales records plan starts; with err set, they fail after writing an
// audit row in the caller's transaction (which must then roll back).
type fakeSales struct {
	calls []string
	// before runs first, inside the transaction that creates the account.
	before  func()
	err     error
	granted int
}

func (f *fakeSales) start(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, call string) error {
	f.calls = append(f.calls, call)
	if f.before != nil {
		f.before()
	}
	if err := audit.Record(ctx, tx, audit.User(actor.UserID, "test.plan_started")); err != nil {
		return err
	}
	return f.err
}

func (f *fakeSales) GrantTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, reason string) error {
	return f.start(ctx, tx, actor, "grant "+reason)
}

func (f *fakeSales) RecordManualTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID,
	currency, reference, note string) error {
	return f.start(ctx, tx, actor, "paid "+currency+" "+reference+" "+note)
}

func (f *fakeSales) Granted() { f.granted++ }

func fieldOf(t *testing.T, err error) string {
	t.Helper()
	var ve *users.ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) != 1 {
		t.Fatalf("want one field error, got %v", err)
	}
	return ve.Fields[0].Field
}

func TestCreateUserWithPassword(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	support := staff(t, e, "support@example.com", admin.RoleSupport)
	e.deliver()
	ctx := ctxFrom(nextIP())
	const pw = "a handed over passphrase"

	if _, err := e.svc.CreateUser(ctx, support, NewUser{Email: "new@example.com", Password: pw}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without users:create: %v", err)
	}
	for _, tc := range []struct {
		n     NewUser
		field string
	}{
		{NewUser{Email: "not an address", Password: pw}, "email"},
		{NewUser{Email: "new@example.com", Password: "short"}, "password"},
		{NewUser{Email: "new@example.com", Password: "new@example.com"}, "password"},
		{NewUser{Email: "new@example.com", Password: pw, Name: "   "}, "name"},
		{NewUser{Email: "new@example.com", Password: pw, Name: strings.Repeat("x", 101)}, "name"},
		{NewUser{Email: "new@example.com", Plan: &PlanStart{Sale: SaleFree}}, "plan"},
		{NewUser{Email: "new@example.com", Password: pw, Plan: &PlanStart{Sale: "gift"}}, "plan.sale"},
	} {
		if _, err := e.svc.CreateUser(ctx, boss, tc.n); fieldOf(t, err) != tc.field {
			t.Fatalf("%+v: %v", tc.n, err)
		}
	}
	if _, err := users.GetByEmail(ctx, e.pool, "new@example.com"); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("created by a refused request: %v", err)
	}

	u, err := e.svc.CreateUser(ctx, boss, NewUser{Email: " New@Example.com ", Name: "  Rahim  ", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "new@example.com" || u.Status != users.StatusActive || !u.EmailVerified() || u.PasswordHash == users.NoPassword ||
		strings.Contains(u.PasswordHash, pw) || u.Profile.DisplayName == nil || *u.Profile.DisplayName != "Rahim" {
		t.Fatalf("created: %+v", u)
	}
	// No e-mail at all: no invitation, no verification.
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("e-mails: %+v", msgs)
	}
	var grantedBy uuid.UUID
	var role string
	if err := e.pool.QueryRow(ctx, `SELECT r.name, ur.granted_by FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1`, u.ID).Scan(&role, &grantedBy); err != nil || role != admin.RoleCustomer || grantedBy != boss.UserID {
		t.Fatalf("role %q by %s: %v", role, grantedBy, err)
	}
	var method, meta string
	if err := e.pool.QueryRow(ctx, `SELECT metadata->>'method', metadata::text FROM audit_logs WHERE action = 'admin.user_created' AND target_id = $1`,
		u.ID.String()).Scan(&method, &meta); err != nil || method != "password" || strings.Contains(meta, pw) {
		t.Fatalf("audit: %q %s %v", method, meta, err)
	}
	// It signs in with the password. Its address counts as confirmed, so
	// it is never claimed: a registration of the same address only sends
	// the "account exists" notice and changes nothing.
	p := e.principal(e.login("new@example.com", pw))
	if p.UserID != u.ID || p.Status != string(users.StatusActive) {
		t.Fatalf("principal: %+v", p)
	}
	if claimable(u) {
		t.Fatal("a created account is claimable")
	}
	if err := e.svc.Register(ctxFrom(nextIP()), "new@example.com", "someone else's passphrase"); err != nil {
		t.Fatalf("register over it: %v", err)
	}
	if msgs := e.deliver(); len(msgs) != 1 || msgs[0].To != "new@example.com" || strings.Contains(msgs[0].Subject, "Confirm") {
		t.Fatalf("after a registration of the address: %+v", msgs)
	}
	if got, _ := users.GetByID(ctx, e.pool, u.ID); got.PasswordHash != u.PasswordHash || got.Status != users.StatusActive {
		t.Fatalf("the registration changed the account: %+v", got)
	}
	e.login("new@example.com", pw)
	if _, err := e.svc.CreateUser(ctx, boss, NewUser{Email: "new@example.com", Password: pw}); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("taken: %v", err)
	}
}

func TestCreateUserInvitationWithName(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	e.deliver()
	ctx := ctxFrom(nextIP())
	u, err := e.svc.CreateUser(ctx, boss, NewUser{Email: "invitee@example.com", Name: "Karim"})
	if err != nil || u.Status != users.StatusPendingVerification || u.PasswordHash != users.NoPassword ||
		u.Profile.DisplayName == nil || *u.Profile.DisplayName != "Karim" {
		t.Fatalf("invited: %+v %v", u, err)
	}
	got, _ := users.GetByID(ctx, e.pool, u.ID)
	if got.Profile.DisplayName == nil || *got.Profile.DisplayName != "Karim" {
		t.Fatal("display name not stored")
	}
	msgs := e.deliver()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Subject, "invited") {
		t.Fatalf("invitation: %+v", msgs)
	}
	var method string
	_ = e.pool.QueryRow(ctx, `SELECT metadata->>'method' FROM audit_logs WHERE action = 'admin.user_created' AND target_id = $1`,
		u.ID.String()).Scan(&method)
	if method != "invite" {
		t.Fatalf("audit method %q", method)
	}
}

func TestCreateUserOnAPlan(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	ctx := ctxFrom(nextIP())
	const pw = "a handed over passphrase"
	plan := uuid.New()
	paid := &PlanStart{PlanID: plan, Sale: SalePaid, Currency: "BDT", Reference: "BK-1", Note: "counter"}
	free := &PlanStart{PlanID: plan, Sale: SaleFree, Reason: "promo"}

	// Without PlanSales the service refuses plans, before creating anything.
	if _, err := e.svc.CreateUser(ctx, boss, NewUser{Email: "a@example.com", Password: pw, Plan: free}); !errors.Is(err, errPlanSalesMissing) {
		t.Fatalf("no plan sales: %v", err)
	}
	sales := &fakeSales{}
	e.svc.plans = sales

	// Each sale needs its own permission, checked before anything happens.
	only := func(perms ...authctx.Permission) *authctx.Principal {
		return &authctx.Principal{UserID: boss.UserID, Permissions: perms}
	}
	for _, tc := range []struct {
		p    *authctx.Principal
		plan *PlanStart
	}{
		{only(permUsersCreate), paid},
		{only(permUsersCreate), free},
		{only(permUsersCreate, permSubscriptionsWrite), paid},
		{only(permUsersCreate, permPaymentsWrite), free},
		{only(permPaymentsWrite, permSubscriptionsWrite), free},
	} {
		if _, err := e.svc.CreateUser(ctx, tc.p, NewUser{Email: "a@example.com", Password: pw, Plan: tc.plan}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%v %s: %v", tc.p.Permissions, tc.plan.Sale, err)
		}
	}
	if len(sales.calls) != 0 {
		t.Fatalf("calls: %v", sales.calls)
	}

	u, err := e.svc.CreateUser(ctx, only(permUsersCreate, permPaymentsWrite), NewUser{Email: "paid@example.com", Password: pw, Plan: paid})
	if err != nil || u.Status != users.StatusActive {
		t.Fatalf("paid: %+v %v", u, err)
	}
	if _, err := e.svc.CreateUser(ctx, only(permUsersCreate, permSubscriptionsWrite), NewUser{Email: "free@example.com", Password: pw, Plan: free}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sales.calls, "|") != "paid BDT BK-1 counter|grant promo" || sales.granted != 1 {
		t.Fatalf("calls %v, granted %d", sales.calls, sales.granted)
	}

	// A failing sale rolls everything back: no account, no audit.
	sales.err = errors.New("the reference was used")
	if _, err := e.svc.CreateUser(ctx, boss, NewUser{Email: "rollback@example.com", Password: pw, Plan: paid}); !errors.Is(err, sales.err) {
		t.Fatalf("failing sale: %v", err)
	}
	if _, err := users.GetByEmail(ctx, e.pool, "rollback@example.com"); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("account after a failed sale: %v", err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action IN ('admin.user_created', 'test.plan_started')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("audit rows %d (want 2 accounts + 2 sales): %v", n, err)
	}
	if sales.granted != 1 {
		t.Fatal("a failed creation was counted")
	}
}

// TestCreateUserAuditsAfterThePlan: a paid plan waits for the lock of its
// payment reference (billing.LockReference). The approval of a wallet
// top-up with the same reference holds that lock and needs the one of the
// audit log next, so the account's transaction must not hold it yet: they
// would wait for each other.
func TestCreateUserAuditsAfterThePlan(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	ctx := ctxFrom(nextIP())
	ran := false
	e.svc.plans = &fakeSales{before: func() {
		ran = true
		// The other transaction, while this one is where it would wait.
		if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.User(boss.UserID, "test.other"))
		}); err != nil {
			t.Errorf("the audit log is locked before the plan is sold: %v", err)
		}
	}}
	for _, plan := range []*PlanStart{
		{PlanID: uuid.New(), Sale: SalePaid, Currency: "BDT", Reference: "BK-1"},
		{PlanID: uuid.New(), Sale: SaleFree, Reason: "promo"},
	} {
		ran = false
		if _, err := e.svc.CreateUser(ctx, boss, NewUser{Email: string(plan.Sale) + "@example.com", Password: "a handed over passphrase", Plan: plan}); err != nil || !ran {
			t.Fatalf("%s: ran %t, %v", plan.Sale, ran, err)
		}
	}
}
