// Package admin implements role-based access control: the permission
// catalogue, roles, and role assignment with privilege-escalation guards.
// Design: docs/modules/admin-rbac.md.
package admin

import (
	"slices"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Permissions. The catalogue below is the source of truth; migrations 00004,
// 00010, 00012, 00014, 00019, 00030, 00037, 00042 and 00043 seed the same rows
// (TestCatalogueMatchesDatabase keeps them equal). New permissions are added
// by a migration together with this list.
const (
	PermUsersRead      authctx.Permission = "users:read"
	PermUsersCreate    authctx.Permission = "users:create"
	PermUsersWrite     authctx.Permission = "users:write"
	PermUsersSuspend   authctx.Permission = "users:suspend"
	PermUsersDelete    authctx.Permission = "users:delete"
	PermRolesRead      authctx.Permission = "roles:read"
	PermRolesWrite     authctx.Permission = "roles:write"
	PermRolesAssign    authctx.Permission = "roles:assign"
	PermSessionsRead   authctx.Permission = "sessions:read"
	PermSessionsRevoke authctx.Permission = "sessions:revoke"
	PermAuditRead      authctx.Permission = "audit:read"

	PermPlansRead          authctx.Permission = "plans:read"
	PermPlansWrite         authctx.Permission = "plans:write"
	PermSubscriptionsRead  authctx.Permission = "subscriptions:read"
	PermSubscriptionsWrite authctx.Permission = "subscriptions:write"
	PermDevicesRead        authctx.Permission = "devices:read"
	PermDevicesRevoke      authctx.Permission = "devices:revoke"

	PermNodesRead  authctx.Permission = "nodes:read"
	PermNodesWrite authctx.Permission = "nodes:write"
	PermNodesEnrol authctx.Permission = "nodes:enrol"

	PermPeersRead   authctx.Permission = "peers:read"
	PermPeersRevoke authctx.Permission = "peers:revoke"

	PermPaymentsRead    authctx.Permission = "payments:read"
	PermPaymentsWrite   authctx.Permission = "payments:write"
	PermPaymentsRefund  authctx.Permission = "payments:refund"
	PermCardsRead       authctx.Permission = "cards:read"
	PermCardsWrite      authctx.Permission = "cards:write"
	PermCardsReveal     authctx.Permission = "cards:reveal"
	PermCardsApproveOwn authctx.Permission = "cards:approve_own"
	PermResellersRead   authctx.Permission = "resellers:read"
	PermResellersWrite  authctx.Permission = "resellers:write"
	PermUsageRead       authctx.Permission = "usage:read"

	PermAppRead  authctx.Permission = "app:read"
	PermAppWrite authctx.Permission = "app:write"

	PermBackupsRead    authctx.Permission = "backups:read"
	PermBackupsManage  authctx.Permission = "backups:manage"
	PermBackupsRestore authctx.Permission = "backups:restore"
	PermSystemRead     authctx.Permission = "system:read"
)

// Definition describes one permission.
type Definition struct {
	Name        authctx.Permission
	Description string
}

var catalogue = []Definition{
	{PermUsersRead, "View user accounts, profiles and roles"},
	{PermUsersCreate, "Create (invite) user accounts"},
	{PermUsersWrite, "Edit user profiles and admin metadata"},
	{PermUsersSuspend, "Suspend and reactivate user accounts"},
	{PermUsersDelete, "Delete (anonymise) user accounts"},
	{PermRolesRead, "View roles and permissions"},
	{PermRolesWrite, "Create, edit and delete custom roles"},
	{PermRolesAssign, "Assign roles to users"},
	{PermSessionsRead, "View a user's sessions"},
	{PermSessionsRevoke, "Revoke a user's sessions"},
	{PermAuditRead, "View the audit log"},
	{PermPlansRead, "View all plans, including archived and non-public ones"},
	{PermPlansWrite, "Create and edit plans and their prices"},
	{PermSubscriptionsRead, "View users' subscriptions and their history"},
	{PermSubscriptionsWrite, "Grant, extend, suspend, reactivate and cancel subscriptions"},
	{PermDevicesRead, "View users' devices"},
	{PermDevicesRevoke, "Revoke users' devices"},
	{PermNodesRead, "View VPN nodes, their certificates and health"},
	{PermNodesWrite, "Create and edit VPN nodes and change their administrative state"},
	{PermNodesEnrol, "Issue node enrolment tokens and revoke node certificates"},
	{PermPeersRead, "View VPN peers (device connections on nodes), their history and VPN sessions"},
	{PermPeersRevoke, "Revoke VPN peers"},
	{PermPaymentsRead, "View invoices, payments and the transaction ledger"},
	{PermPaymentsWrite, "Record manual payments, approve payments held for review, top up and correct customers' wallets, and set the numbers customers send money to"},
	{PermPaymentsRefund, "Refund payments"},
	{PermCardsRead, "View scratch card batches, cards and their statistics"},
	{PermCardsWrite, "Create, approve, suspend, reactivate and remove card batches, and reset cards"},
	{PermCardsReveal, "Show the full number of any card, one at a time with a reason"},
	{PermCardsApproveOwn, "Make staff card batches that are approved when they are made"},
	{PermResellersRead, "View resellers, their wallets, plans and customers"},
	{PermResellersWrite, "Create, suspend and edit resellers, credit or adjust their wallets and set their plans"},
	{PermUsageRead, "View users' traffic usage"},
	{PermAppRead, "View the links and texts the mobile apps show"},
	{PermAppWrite, "Change the links and texts the mobile apps show"},
	{PermBackupsRead, "See backups, off-host destinations, the backup runner and backup operations"},
	{PermBackupsManage, "Start backups and off-host copies, manage destinations and the backup schedule"},
	{PermBackupsRestore, "Restore the database from a backup (with password and authenticator code)"},
	{PermSystemRead, "View the Core server, processes, database and versions"},
}

// Catalogue returns every permission definition.
func Catalogue() []Definition { return slices.Clone(catalogue) }

// Known reports whether p is in the catalogue.
func Known(p authctx.Permission) bool {
	return slices.ContainsFunc(catalogue, func(d Definition) bool { return d.Name == p })
}

// System role names (seeded by migration 00004; immutable through the API).
const (
	RoleSuperadmin = "superadmin"
	RoleAdmin      = "admin"
	RoleSupport    = "support"
	RoleReseller   = "reseller"
	RoleCustomer   = "customer"
)
