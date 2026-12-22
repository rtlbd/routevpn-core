package users_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestNormalizeEmail(t *testing.T) {
	ok := map[string]string{
		"  Alice@Example.COM ":      "alice@example.com",
		"a.b+tag@sub.example.co.uk": "a.b+tag@sub.example.co.uk",
		"x@example.museum":          "x@example.museum",
	}
	for in, want := range ok {
		got, err := users.NormalizeEmail(in)
		if err != nil || got != want {
			t.Errorf("NormalizeEmail(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "plain", "a@b", "a@localhost", "Alice <a@example.com>", "a@example.com, b@example.com",
		"a b@example.com", "a@@example.com", "a@.example.com", "a@example.com.", "a@exa..mple.com",
		"a\r\n@example.com", string(make([]byte, 255)) + "@example.com"} {
		if _, err := users.NormalizeEmail(in); !errors.Is(err, users.ErrInvalidEmail) {
			t.Errorf("NormalizeEmail(%q) should fail", in)
		}
	}
}

func strp(s string) *string { return &s }

func TestProfilePatchValidate(t *testing.T) {
	p := users.ProfilePatch{DisplayName: strp("  Rahim  "), Locale: strp("bn-BD"), Timezone: strp("Asia/Dhaka")}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid patch rejected (is tzdata embedded?): %v", err)
	}
	if *p.DisplayName != "Rahim" {
		t.Fatalf("display name not trimmed: %q", *p.DisplayName)
	}
	for _, bad := range []users.ProfilePatch{
		{DisplayName: strp("   ")},
		{DisplayName: strp(string(make([]rune, 101)))},
		{DisplayName: strp("bad\x07bell")},
		{Locale: strp("english language")},
		{Timezone: strp("Mars/Olympus")},
		{Timezone: strp("Local")},
	} {
		var ve *users.ValidationError
		if err := bad.Validate(); !errors.As(err, &ve) {
			t.Errorf("%+v should be invalid, got %v", bad, err)
		}
	}
	if err := users.ValidateMetadata(map[string]any{"": 1}); err == nil {
		t.Error("empty metadata key must be rejected")
	}
	if _, err := users.ValidateReason("  "); err == nil {
		t.Error("blank reason must be rejected")
	}
}

const testHash = `$argon2id$v=19$m=19456,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g`

func newUser(t *testing.T, db database.DBTX, email string, roles ...string) *users.User {
	t.Helper()
	u, err := users.Create(context.Background(), db, email, testHash)
	if err != nil {
		t.Fatalf("create %s: %v", email, err)
	}
	for _, r := range roles {
		if err := (admin.Repository{}).GrantRole(context.Background(), db, u.ID, r, nil); err != nil {
			t.Fatalf("grant %s: %v", r, err)
		}
	}
	return u
}

func principal(t *testing.T, db database.DBTX, u *users.User) *authctx.Principal {
	t.Helper()
	perms, err := (admin.Repository{}).UserPermissions(context.Background(), db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &authctx.Principal{UserID: u.ID, SessionID: uuid.New(), Email: u.Email, Status: string(u.Status), Permissions: perms}
}

func TestRepositoryLifecycle(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	u := newUser(t, pool, "life@example.com")
	if u.Status != users.StatusPendingVerification || u.EmailVerified() || u.Profile.Locale != "en" || u.Profile.Timezone != "UTC" {
		t.Fatalf("new user = %+v", u)
	}
	if _, err := users.Create(ctx, pool, "life@example.com", testHash); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := users.MarkEmailVerified(ctx, pool, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := users.MarkEmailVerified(ctx, pool, u.ID); err != nil {
		t.Fatalf("verification must be idempotent: %v", err)
	}
	got, _ := users.GetByEmail(ctx, pool, "life@example.com")
	if got.Status != users.StatusActive || !got.EmailVerified() {
		t.Fatalf("after verify: %+v", got)
	}
	if err := users.Suspend(ctx, pool, u.ID, "fraud"); err != nil {
		t.Fatal(err)
	}
	if err := users.Suspend(ctx, pool, u.ID, "again"); !errors.Is(err, users.ErrInvalidState) {
		t.Fatalf("double suspend: %v", err)
	}
	if err := users.Reactivate(ctx, pool, u.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = users.GetByID(ctx, pool, u.ID)
	if got.Status != users.StatusActive || got.SuspendedAt != nil {
		t.Fatalf("verified user must reactivate to active: %+v", got)
	}

	// Unverified suspended users return to pending_verification.
	p := newUser(t, pool, "pending@example.com")
	_ = users.Suspend(ctx, pool, p.ID, "x")
	_ = users.Reactivate(ctx, pool, p.ID)
	if got, _ := users.GetByID(ctx, pool, p.ID); got.Status != users.StatusPendingVerification {
		t.Fatalf("unverified reactivation: %s", got.Status)
	}

	// Anonymisation erases personal data and frees the address.
	if err := users.UpdateProfile(ctx, pool, u.ID, users.ProfilePatch{DisplayName: strp("Life")}); err != nil {
		t.Fatal(err)
	}
	if err := users.SetMetadata(ctx, pool, u.ID, map[string]any{"crm": "123"}); err != nil {
		t.Fatal(err)
	}
	if err := users.Anonymise(ctx, pool, u.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = users.GetByID(ctx, pool, u.ID)
	if got.Status != users.StatusDeleted || got.Email == "life@example.com" || got.PasswordHash != users.NoPassword ||
		got.Profile.DisplayName != nil || len(got.Metadata) != 0 {
		t.Fatalf("anonymised user still holds personal data: %+v", got)
	}
	if err := users.Anonymise(ctx, pool, u.ID); !errors.Is(err, users.ErrInvalidState) {
		t.Fatalf("double delete: %v", err)
	}
	if err := users.SetPasswordHash(ctx, pool, u.ID, testHash); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("deleted accounts must not get a password: %v", err)
	}
	if _, err := users.Create(ctx, pool, "life@example.com", testHash); err != nil {
		t.Fatalf("address must be reusable after deletion: %v", err)
	}
}

func TestSearch(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	for _, e := range []string{"a_b@example.com", "axb@example.com", "alpha@example.com", "beta@example.com", "a%c@example.com"} {
		newUser(t, pool, e)
		time.Sleep(2 * time.Millisecond)
	}
	// LIKE wildcards in the prefix are literal.
	res, _, err := users.Search(ctx, pool, users.SearchFilter{EmailPrefix: "a_", Limit: 10})
	if err != nil || len(res) != 1 || res[0].Email != "a_b@example.com" {
		t.Fatalf("prefix a_: %v %v", emails(res), err)
	}
	res, _, _ = users.Search(ctx, pool, users.SearchFilter{EmailPrefix: "a%", Limit: 10})
	if len(res) != 1 || res[0].Email != "a%c@example.com" {
		t.Fatalf("prefix a%%: %v", emails(res))
	}
	page1, next, err := users.Search(ctx, pool, users.SearchFilter{Limit: 2})
	if err != nil || len(page1) != 2 || next == nil {
		t.Fatalf("page1: %d %v", len(page1), err)
	}
	page2, next2, _ := users.Search(ctx, pool, users.SearchFilter{Limit: 2, After: next})
	page3, next3, _ := users.Search(ctx, pool, users.SearchFilter{Limit: 2, After: next2})
	if len(page2) != 2 || len(page3) != 1 || next3 != nil {
		t.Fatalf("pagination: %d %d next3=%v", len(page2), len(page3), next3)
	}
	seen := map[uuid.UUID]bool{}
	for _, u := range append(append(page1, page2...), page3...) {
		if seen[u.ID] {
			t.Fatal("pages overlap")
		}
		seen[u.ID] = true
	}
	if page1[0].Email != "a%c@example.com" {
		t.Fatalf("newest first expected, got %s", page1[0].Email)
	}
	res, _, _ = users.Search(ctx, pool, users.SearchFilter{Status: users.StatusActive, Limit: 10})
	if len(res) != 0 {
		t.Fatalf("status filter: %v", emails(res))
	}
}

func emails(us []*users.User) []string {
	var out []string
	for _, u := range us {
		out = append(out, u.Email)
	}
	return out
}

// fakeRevoker records calls (internal/auth provides the real one).
type fakeRevoker struct {
	revoked   []uuid.UUID
	purged    []uuid.UUID
	forgotten []uuid.UUID
}

func (f *fakeRevoker) RevokeAllSessions(_ context.Context, _ database.DBTX, id uuid.UUID, reason string) (int64, error) {
	f.revoked = append(f.revoked, id)
	return 2, nil
}

func (f *fakeRevoker) PurgeCredentials(_ context.Context, _ database.DBTX, id uuid.UUID) error {
	f.purged = append(f.purged, id)
	return nil
}

func (f *fakeRevoker) PurgePasskeys(context.Context, database.DBTX, uuid.UUID) (int64, error) {
	return 0, nil
}

func (f *fakeRevoker) ForgetSessionLocations(_ context.Context, _ database.DBTX, id uuid.UUID) error {
	f.forgotten = append(f.forgotten, id)
	return nil
}

func setup(t *testing.T) (*pgxpool.Pool, *users.Service, *fakeRevoker) {
	pool, _ := dbtest.NewMigratedPool(t)
	rev := &fakeRevoker{}
	return pool, users.NewService(pool, admin.Repository{}, rev, admin.Repository{}), rev
}

func TestAdminOperationsEnforceHierarchy(t *testing.T) {
	pool, svc, rev := setup(t)
	ctx := context.Background()
	super := newUser(t, pool, "super@example.com", admin.RoleSuperadmin)
	adm := newUser(t, pool, "admin@example.com", admin.RoleAdmin)
	sup := newUser(t, pool, "support@example.com", admin.RoleSupport)
	cust := newUser(t, pool, "customer@example.com", admin.RoleCustomer)
	superP, admP, supP := principal(t, pool, super), principal(t, pool, adm), principal(t, pool, sup)

	// Support lacks users:suspend.
	if _, err := svc.Suspend(ctx, supP, cust.ID, "spam"); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("support suspend: %v", err)
	}
	// Admin cannot act on a superadmin (superadmin holds roles:write).
	if _, err := svc.Suspend(ctx, admP, super.ID, "coup"); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("admin suspending superadmin: %v", err)
	}
	if err := svc.AdminDelete(ctx, admP, super.ID); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("admin deleting superadmin: %v", err)
	}
	// Nobody administers themselves.
	if _, err := svc.Suspend(ctx, superP, super.ID, "self"); !errors.Is(err, users.ErrSelfAction) {
		t.Fatalf("self suspend: %v", err)
	}
	// Admin may suspend a customer; sessions are revoked and the action audited.
	u, err := svc.Suspend(ctx, admP, cust.ID, "chargeback")
	if err != nil || u.Status != users.StatusSuspended || u.SuspendedReason != "chargeback" {
		t.Fatalf("suspend customer: %+v %v", u, err)
	}
	if len(rev.revoked) != 1 || rev.revoked[0] != cust.ID {
		t.Fatalf("sessions not revoked on suspension: %v", rev.revoked)
	}
	entries, _, err := audit.List(ctx, pool, audit.Filter{TargetType: "user", TargetID: cust.ID.String(), Limit: 10})
	if err != nil || len(entries) != 1 || entries[0].Action != "admin.user_suspended" || *entries[0].ActorID != adm.ID {
		t.Fatalf("audit: %+v %v", entries, err)
	}
	if _, err := svc.Reactivate(ctx, admP, cust.ID); err != nil {
		t.Fatal(err)
	}
	// Unknown target.
	if _, err := svc.Suspend(ctx, admP, uuid.New(), "ghost"); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	// Superadmin may delete the admin; credentials and roles are removed.
	if err := svc.AdminDelete(ctx, superP, adm.ID); err != nil {
		t.Fatal(err)
	}
	if roles, _ := (admin.Repository{}).UserRoles(ctx, pool, adm.ID); len(roles) != 0 {
		t.Fatalf("roles survived deletion: %v", roles)
	}
	if len(rev.forgotten) != 1 || rev.forgotten[0] != adm.ID {
		t.Fatalf("session locations not erased: %v", rev.forgotten)
	}
	if len(rev.purged) != 1 || rev.purged[0] != adm.ID {
		t.Fatalf("credentials not purged: %v", rev.purged)
	}
	if got, _ := users.GetByID(ctx, pool, adm.ID); got.Status != users.StatusDeleted {
		t.Fatalf("admin not deleted: %s", got.Status)
	}
	if res := mustVerify(t, pool); !res.OK() {
		t.Fatalf("audit chain broken: %+v", res)
	}
}

// TestCheckRead: the read-only hierarchy check needs the permission and
// every permission the target holds, allows the actor's own account, takes
// no lock (it runs on the pool) and reports an unknown account.
func TestCheckRead(t *testing.T) {
	pool, svc, _ := setup(t)
	ctx := context.Background()
	super := newUser(t, pool, "super@example.com", admin.RoleSuperadmin)
	adm := newUser(t, pool, "admin@example.com", admin.RoleAdmin)
	sup := newUser(t, pool, "support@example.com", admin.RoleSupport)
	cust := newUser(t, pool, "customer@example.com", admin.RoleCustomer)
	superP, admP, supP, custP := principal(t, pool, super), principal(t, pool, adm), principal(t, pool, sup), principal(t, pool, cust)
	const perm = authctx.Permission("devices:read")
	for name, tc := range map[string]struct {
		actor  *authctx.Principal
		target uuid.UUID
		want   error
	}{
		"support, customer":   {supP, cust.ID, nil},
		"support, superadmin": {supP, super.ID, users.ErrForbidden},
		"support, admin":      {supP, adm.ID, users.ErrForbidden},
		"admin, superadmin":   {admP, super.ID, users.ErrForbidden},
		"admin, self":         {admP, adm.ID, nil},
		"superadmin, admin":   {superP, adm.ID, nil},
		"customer, self":      {custP, cust.ID, users.ErrForbidden}, // lacks the permission
		"unknown account":     {supP, uuid.New(), users.ErrNotFound},
	} {
		u, err := svc.CheckRead(ctx, pool, tc.actor, tc.target, perm)
		if !errors.Is(err, tc.want) || (tc.want == nil && (u == nil || u.ID != tc.target)) {
			t.Errorf("%s: %v %v, want %v", name, u, err, tc.want)
		}
	}
}

func TestAdminUpdateAndOwnProfile(t *testing.T) {
	pool, svc, _ := setup(t)
	ctx := context.Background()
	adm := newUser(t, pool, "admin@example.com", admin.RoleAdmin)
	cust := newUser(t, pool, "c@example.com", admin.RoleCustomer)
	admP := principal(t, pool, adm)

	u, err := svc.AdminUpdate(ctx, admP, cust.ID, users.ProfilePatch{DisplayName: strp("Karim")}, map[string]any{"ticket": "T-1"})
	if err != nil || *u.Profile.DisplayName != "Karim" || u.Metadata["ticket"] != "T-1" {
		t.Fatalf("admin update: %+v %v", u, err)
	}
	custP := principal(t, pool, cust)
	if _, err := svc.AdminUpdate(ctx, custP, adm.ID, users.ProfilePatch{DisplayName: strp("x")}, nil); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("customer must not admin-update: %v", err)
	}
	u, err = svc.UpdateOwnProfile(ctx, custP, users.ProfilePatch{Timezone: strp("Asia/Dhaka"), ClearDisplayName: true})
	if err != nil || u.Profile.Timezone != "Asia/Dhaka" || u.Profile.DisplayName != nil {
		t.Fatalf("own profile: %+v %v", u, err)
	}
	var ve *users.ValidationError
	if _, err := svc.UpdateOwnProfile(ctx, custP, users.ProfilePatch{Locale: strp("??")}); !errors.As(err, &ve) {
		t.Fatalf("invalid patch: %v", err)
	}
	if _, _, err := svc.Search(ctx, custP, users.SearchFilter{Limit: 10}); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("customer search: %v", err)
	}
}

func mustVerify(t *testing.T, pool *pgxpool.Pool) audit.VerifyResult {
	t.Helper()
	res, err := audit.Verify(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

var _ = pgx.ErrNoRows
