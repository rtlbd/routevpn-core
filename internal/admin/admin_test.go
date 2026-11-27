package admin_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

const testHash = `$argon2id$v=19$m=19456,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g`

func TestCatalogueMatchesDatabase(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	rows, err := pool.Query(context.Background(), `SELECT name, description FROM permissions ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	db := map[authctx.Permission]string{}
	for rows.Next() {
		var n, d string
		if err := rows.Scan(&n, &d); err != nil {
			t.Fatal(err)
		}
		db[authctx.Permission(n)] = d
	}
	cat := admin.Catalogue()
	if len(cat) != len(db) {
		t.Fatalf("catalogue has %d permissions, database %d", len(cat), len(db))
	}
	for _, d := range cat {
		if db[d.Name] != d.Description {
			t.Errorf("%s: database %q, code %q", d.Name, db[d.Name], d.Description)
		}
	}
	// Constants declared in other modules must exist in the catalogue.
	for _, p := range []authctx.Permission{users.PermUsersRead, users.PermUsersWrite, users.PermUsersSuspend, users.PermUsersDelete} {
		if !admin.Known(p) {
			t.Errorf("users module uses unknown permission %s", p)
		}
	}
}

type fixture struct {
	svc  *admin.Service
	repo admin.Repository
	db   database.DBTX
	t    *testing.T
}

func newFixture(t *testing.T) *fixture {
	pool, _ := dbtest.NewMigratedPool(t)
	return &fixture{svc: admin.NewService(pool), db: pool, t: t}
}

func (f *fixture) user(email string, roles ...string) (*users.User, *authctx.Principal) {
	f.t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, f.db, email, testHash)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range roles {
		if err := f.repo.GrantRole(ctx, f.db, u.ID, r, nil); err != nil {
			f.t.Fatal(err)
		}
	}
	return u, f.principal(u.ID)
}

// enrolMFA marks two-factor authentication as enabled for id (the secret is
// a placeholder: these tests never verify codes).
func (f *fixture) enrolMFA(id uuid.UUID) {
	f.t.Helper()
	if _, err := f.db.Exec(context.Background(), `INSERT INTO user_totp (user_id, secret_ciphertext, enabled_at)
		VALUES ($1, decode(repeat('00', 48), 'hex'), now())`, id); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) principal(id uuid.UUID) *authctx.Principal {
	perms, err := f.repo.UserPermissions(context.Background(), f.db, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return &authctx.Principal{UserID: id, Permissions: perms}
}

func TestRoleManagement(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, super := f.user("super@example.com", admin.RoleSuperadmin)
	_, adm := f.user("admin@example.com", admin.RoleAdmin)

	if _, err := f.svc.CreateRole(ctx, adm, "auditor", "", []authctx.Permission{admin.PermAuditRead}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("admin lacks roles:write: %v", err)
	}
	r, err := f.svc.CreateRole(ctx, super, "auditor", "Reads the audit log", []authctx.Permission{admin.PermAuditRead, admin.PermAuditRead, admin.PermUsersRead})
	if err != nil || r.IsSystem || !slices.Equal(r.Permissions, []authctx.Permission{admin.PermAuditRead, admin.PermUsersRead}) {
		t.Fatalf("create: %+v %v", r, err)
	}
	if _, err := f.svc.CreateRole(ctx, super, "auditor", "", nil); !errors.Is(err, admin.ErrRoleExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := f.svc.CreateRole(ctx, super, "flyer", "", []authctx.Permission{"nodes:fly"}); !errors.Is(err, admin.ErrUnknownPermission) {
		t.Fatalf("unknown permission: %v", err)
	}
	if _, err := f.svc.CreateRole(ctx, super, "Bad Name", "", nil); !errors.Is(err, admin.ErrInvalidRole) {
		t.Fatalf("bad name: %v", err)
	}
	desc := "updated"
	r, err = f.svc.UpdateRole(ctx, super, r.ID, &desc, []authctx.Permission{admin.PermAuditRead}, true)
	if err != nil || r.Description != "updated" || len(r.Permissions) != 1 {
		t.Fatalf("update: %+v %v", r, err)
	}
	roles, _ := f.svc.ListRoles(ctx, super)
	var superRole *admin.Role
	for _, x := range roles {
		if x.Name == admin.RoleSuperadmin {
			superRole = x
		}
	}
	if _, err := f.svc.UpdateRole(ctx, super, superRole.ID, &desc, nil, false); !errors.Is(err, admin.ErrSystemRole) {
		t.Fatalf("system role update: %v", err)
	}
	if err := f.svc.DeleteRole(ctx, super, superRole.ID); !errors.Is(err, admin.ErrSystemRole) {
		t.Fatalf("system role delete: %v", err)
	}
	// In-use roles cannot be deleted.
	target, _ := f.user("t@example.com")
	f.enrolMFA(target.ID)
	if _, err := f.svc.AssignRoles(ctx, super, target.ID, []string{"auditor"}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteRole(ctx, super, r.ID); !errors.Is(err, admin.ErrRoleInUse) {
		t.Fatalf("in-use delete: %v", err)
	}
	if _, err := f.svc.AssignRoles(ctx, super, target.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteRole(ctx, super, r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := f.svc.DeleteRole(ctx, super, r.ID); !errors.Is(err, admin.ErrRoleNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestCustomRoleCannotEscalate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, super := f.user("super@example.com", admin.RoleSuperadmin)
	// A delegated role manager: may write roles but holds few permissions.
	if _, err := f.svc.CreateRole(ctx, super, "role-manager", "", []authctx.Permission{admin.PermRolesWrite, admin.PermRolesRead, admin.PermUsersRead}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateRole(ctx, super, "deleter", "", []authctx.Permission{admin.PermUsersDelete}); err != nil {
		t.Fatal(err)
	}
	_, mgr := f.user("mgr@example.com", "role-manager")

	if _, err := f.svc.CreateRole(ctx, mgr, "evil", "", []authctx.Permission{admin.PermUsersDelete}); !errors.Is(err, admin.ErrEscalation) {
		t.Fatalf("creating a more powerful role: %v", err)
	}
	if _, err := f.svc.CreateRole(ctx, mgr, "reader", "", []authctx.Permission{admin.PermUsersRead}); err != nil {
		t.Fatalf("creating a role within own permissions: %v", err)
	}
	roles, _ := f.svc.ListRoles(ctx, super)
	var deleter uuid.UUID
	for _, r := range roles {
		if r.Name == "deleter" {
			deleter = r.ID
		}
	}
	desc := "x"
	if _, err := f.svc.UpdateRole(ctx, mgr, deleter, &desc, nil, false); !errors.Is(err, admin.ErrEscalation) {
		t.Fatalf("editing a role more powerful than yourself: %v", err)
	}
	if err := f.svc.DeleteRole(ctx, mgr, deleter); !errors.Is(err, admin.ErrEscalation) {
		t.Fatalf("deleting a role more powerful than yourself: %v", err)
	}
}

func TestAssignRolesGuards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	superU, super := f.user("super@example.com", admin.RoleSuperadmin)
	admU, adm := f.user("admin@example.com", admin.RoleAdmin)
	cust, _ := f.user("c@example.com", admin.RoleCustomer)
	_, sup := f.user("support@example.com", admin.RoleSupport)

	if _, err := f.svc.AssignRoles(ctx, sup, cust.ID, []string{admin.RoleSupport}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("support lacks roles:assign: %v", err)
	}
	// Roles with permissions need the target's second factor; roles without
	// permissions (customer) and removing roles do not.
	if _, err := f.svc.AssignRoles(ctx, adm, cust.ID, []string{admin.RoleCustomer, admin.RoleSupport}); !errors.Is(err, admin.ErrTargetMFARequired) {
		t.Fatalf("staff role to an account without 2FA: %v", err)
	}
	if got, err := f.svc.AssignRoles(ctx, adm, cust.ID, []string{admin.RoleCustomer}); err != nil || !slices.Equal(got, []string{admin.RoleCustomer}) {
		t.Fatalf("customer role without 2FA: %v %v", got, err)
	}
	if p := f.principal(cust.ID); len(p.Permissions) != 0 {
		t.Fatalf("refused assignment left permissions: %v", p.Permissions)
	}
	f.enrolMFA(cust.ID)
	got, err := f.svc.AssignRoles(ctx, adm, cust.ID, []string{admin.RoleCustomer, admin.RoleSupport})
	if err != nil || !slices.Equal(got, []string{admin.RoleCustomer, admin.RoleSupport}) {
		t.Fatalf("admin assigns support: %v %v", got, err)
	}
	if _, err := f.svc.AssignRoles(ctx, adm, cust.ID, []string{admin.RoleSuperadmin}); !errors.Is(err, admin.ErrEscalation) {
		t.Fatalf("admin granting superadmin: %v", err)
	}
	if _, err := f.svc.AssignRoles(ctx, adm, superU.ID, []string{admin.RoleCustomer}); !errors.Is(err, admin.ErrEscalation) {
		t.Fatalf("admin demoting a superadmin: %v", err)
	}
	if _, err := f.svc.AssignRoles(ctx, adm, admU.ID, []string{admin.RoleSuperadmin}); !errors.Is(err, admin.ErrSelfAction) {
		t.Fatalf("self assignment: %v", err)
	}
	if _, err := f.svc.AssignRoles(ctx, super, cust.ID, []string{"no-such-role"}); !errors.Is(err, admin.ErrUnknownRole) {
		t.Fatalf("unknown role: %v", err)
	}
	if _, err := f.svc.AssignRoles(ctx, super, uuid.New(), []string{admin.RoleCustomer}); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if err := users.Anonymise(ctx, f.db, cust.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AssignRoles(ctx, super, cust.ID, []string{admin.RoleCustomer}); !errors.Is(err, users.ErrInvalidState) {
		t.Fatalf("deleted user: %v", err)
	}
	// The assignment changed effective permissions immediately.
	if p := f.principal(cust.ID); !p.Has(admin.PermSessionsRead) {
		t.Fatalf("support permissions not effective: %v", p.Permissions)
	}
	entries, _, err := audit.List(ctx, f.db, audit.Filter{Action: "admin.roles_assigned", Limit: 10})
	if err != nil || len(entries) != 2 { // customer only, then customer and support
		t.Fatalf("audit: %d %v", len(entries), err)
	}
}
