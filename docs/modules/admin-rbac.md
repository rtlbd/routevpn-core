# Admin & RBAC

- **Status:** Implemented (Phase 2). Code: `internal/admin` (permissions,
  roles, assignment), enforcement in `internal/app/api/v1` and in the domain
  services.
- **Purpose:** Decide what an authenticated principal may do.

## Model

- **Permissions** are fine-grained capabilities named `resource:action`
  (`^[a-z]+(:[a-z_]+)+$`). The catalogue is code
  (`internal/admin/permissions.go`) and is seeded by migration; a test keeps
  the two identical. New permissions are added by a migration together with
  the code.
- **Roles** are named permission sets. Users hold any number of roles; their
  effective permissions are the union.
- **System roles** (`is_system`) are seeded and cannot be modified or
  deleted. Custom roles can be created by holders of `roles:write`.

| Permission | Meaning |
|---|---|
| `users:read` | Search and view accounts |
| `users:create` | Create users (invitation or password, ADR-0045; a plan with it also needs `payments:write` or `subscriptions:write`) |
| `users:write` | Edit account profiles and metadata |
| `users:suspend` | Suspend and reactivate accounts |
| `users:delete` | Delete (anonymise) accounts |
| `roles:read` | View roles, the permission catalogue and users' roles |
| `roles:write` | Create, edit and delete custom roles |
| `roles:assign` | Change users' roles |
| `sessions:read` | View a user's sessions |
| `sessions:revoke` | Revoke a user's sessions |
| `audit:read` | Read the audit log |
| `plans:read` | View all plans, including archived and non-public ones |
| `plans:write` | Create and edit plans and their prices |
| `subscriptions:read` | View users' subscriptions and their history |
| `subscriptions:write` | Grant, extend, suspend, reactivate and cancel subscriptions |
| `devices:read` | View users' devices |
| `devices:revoke` | Revoke users' devices |
| `nodes:read` | View VPN nodes, their certificates and health (Phase 4) |
| `nodes:write` | Create and edit VPN nodes and change their administrative state (Phase 4) |
| `nodes:enrol` | Issue node enrolment tokens and revoke node certificates (Phase 4) |
| `peers:read` | View VPN peers (connections), their history and VPN sessions (Phase 5) |
| `peers:revoke` | Revoke a user's VPN peer (Phase 5; also needs the right to manage the owner) |
| `payments:read` | View invoices, payments and the transaction ledger (Phase 6) |
| `payments:write` | Record manual payments, approve payments held for review, top up and correct customers' wallets, and set the numbers customers send money to (Phase 6; wallets: ADR-0054) |
| `payments:refund` | Refund payments, or return payments held for review (Phase 6) |
| `cards:read` | View scratch card batches, cards and their statistics, and which card made a card account; never numbers (ADR-0032; was `vouchers:read`) |
| `cards:write` | Create, approve, suspend, reactivate and remove card batches; reset, suspend and reactivate one card (ADR-0032, ADR-0041; was `vouchers:write`). A staff batch needs a second holder to approve it (migration 00032), unless its creator holds `cards:approve_own`. Suspending a card in use also suspends its subscription, which needs `subscriptions:write`. |
| `cards:reveal` | Show the full number of any card, one at a time with a reason; audited and limited to 20 an hour (ADR-0041, migration 00042) |
| `cards:approve_own` | Make staff card batches that are approved when they are made, and approve one's own pending batch (ADR-0041, migration 00042) |
| `resellers:read` | View resellers, their wallets, plans and customers (Phase 6), including the customers' e-mail addresses, current plan and end date, without `users:read` or `subscriptions:read` |
| `resellers:write` | Create, suspend and edit resellers, credit or adjust their wallets and set their plans (Phase 6) |
| `usage:read` | View users' traffic usage (Phase 6) |
| `app:read` | View the links and texts the mobile apps show (ADR-0038, migration 00037) |
| `app:write` | Change the links and texts the mobile apps show (ADR-0038, migration 00037). Not given to `support`: a link the apps open is a phishing risk if misused. |
| `backups:read` | See the backups, the off-host destinations (never their secret keys), the backup runner and the backup operations (ADR-0042, migration 00043) |
| `backups:manage` | Start backups and off-host copies, test and list destinations, add, change and delete destinations, and set the backup schedule (ADR-0042, migration 00043) |
| `backups:restore` | Restore the database from a backup, with the password, a current authenticator code, a reason and the database's name; every superadmin is e-mailed (ADR-0042, migration 00043). Not given to `support`. |
| `system:read` | See the System page: the Core server (OS, CPU, memory, disk, load and their charts), the API, worker and node gateway processes, the database, Valkey, the Agent versions and the build (ADR-0044, migration 00045) |

| System role | Permissions |
|---|---|
| `superadmin` | all |
| `admin` | all except `roles:write` and `cards:approve_own` |
| `support` | `users:read`, `sessions:read`, `sessions:revoke`, `plans:read`, `subscriptions:read`, `devices:read`, `devices:revoke`, `nodes:read`, `peers:read`, `peers:revoke`, `payments:read`, `cards:read`, `resellers:read`, `usage:read` |
| `reseller` | none. Reseller access comes from a `resellers` record, not from a permission ([reseller.md](reseller.md)). |

**Rules for money operations.**
- Money-moving actions follow the same hierarchy rules as other
  administrative actions. These are recording or approving payments,
  refunds, and wallet credits and adjustments.
- Nobody acts on their own account, and nobody acts on a more privileged
  one. That includes paying for, refunding or crediting their own account
  or reseller wallet.
- An administrator also cannot redeem a card from a staff batch they created.
| `customer` | none (customer features are authorised by ownership, not permissions) |

New accounts get `customer`. The first `superadmin` is created with the admin
CLI ([installation.md](../operations/installation.md#first-administrator)).

## Enforcement

1. **Authentication** (`RequireAuth`): JWT plus a per-request database check
   of the session, the account status and the permissions. A role change or
   revocation applies to the very next request.
2. **Staff 2FA** (`RequireMFA`): every `/api/v1/admin/*` endpoint requires
   two-factor authentication to be enabled on the account (`403
   mfa_enrollment_required`). Enabling 2FA signs out the account's other
   sessions, so every admin-capable session has passed the second factor or
   enrolled it.
3. **Route permission** (`RequirePermission`): every admin route is declared
   in one table (`adminRoutes` in `internal/app/api/v1/routes.go`) together
   with its permission; there is no other way to mount an admin route.
   `TestAdminRoutesDeclarePermissions` walks the router and fails if any
   `/api/v1/admin` route is missing from the table or names an unknown
   permission.
4. **Service checks** (defence in depth and resource-level rules), inside the
   operation's transaction:
   - the permission again;
   - **no self-administration** (own account, own roles);
   - **hierarchy:** the actor must hold every permission the target account
     currently holds;
   - **no escalation:** a role can only be created, edited, deleted or
     assigned by an actor holding every permission involved (before and after
     the change);
   - **staff accounts have 2FA first** (Phase 7): a role set that carries any
     permission can only be assigned to an account with two-factor
     authentication enabled (`409 conflict` otherwise). A staff account is
     therefore never password-only. Otherwise whoever first enrolled an
     authenticator with its password would own it. The `customer` and
     `reseller` roles carry no permissions and are not affected. The
     superadmin created by `admin create-superadmin` enrols at first sign-in,
     before the admin endpoints admit it.

These rules make horizontal and vertical escalation impossible through the
API: a `support` agent cannot touch an `admin`, an `admin` cannot grant
`roles:write`, and nobody can raise their own privileges.

## API

| Endpoint | Permission |
|---|---|
| `GET /api/v1/admin/roles`, `GET /api/v1/admin/roles/{id}` | `roles:read` |
| `POST /api/v1/admin/roles` | `roles:write` |
| `PATCH /api/v1/admin/roles/{id}` (description, permission set) | `roles:write` |
| `DELETE /api/v1/admin/roles/{id}` (refused while assigned) | `roles:write` |
| `GET /api/v1/admin/permissions` | `roles:read` |
| `GET /api/v1/admin/users/{id}/roles` | `roles:read` |
| `PUT /api/v1/admin/users/{id}/roles` (replaces the whole set) | `roles:assign` |

The full list of admin endpoints and permissions:
[endpoint-reference.md](../api/endpoint-reference.md).

## Admin activity tracking

Every administrative change writes an audit entry in the same transaction:
`admin.role_created`, `admin.role_updated` (permission sets before and
after), `admin.role_deleted`, `admin.roles_assigned` (roles before and after),
plus the user and session events listed in [users](users.md) and
[auth](auth.md). Read them with `GET /api/v1/admin/audit-logs` (`audit:read`).

## Tests

`internal/admin/admin_test.go`: catalogue equals the seeded table, system-role
contents, custom role CRUD, escalation guards, self-assignment refusal,
role-in-use deletion refusal, and "remove all roles" (a nil slice regression).
Router coverage: `TestAdminRoutesDeclarePermissions`. HTTP: support versus
superadmin scenarios in `internal/app/api/identity_integration_test.go`;
for the node permissions (support may read nodes but not create, edit,
issue enrolment tokens or revoke certificates),
`internal/app/api/node_integration_test.go`; for `app:read` and `app:write`
(support has neither), `internal/app/api/app_info_integration_test.go`
and `app_pages_integration_test.go`.

## Not in Phase 2

- Reseller scoping (resellers acting on their own customers) arrived with
  the reseller module in Phase 6. It is authorised by the caller's reseller
  record (2FA optional since ADR-0046); the `reseller` role still grants
  nothing.
- Database-level GRANT separation arrived in Phase 7: the application role
  has no UPDATE or DELETE on `audit_logs` and the other append-only tables
  ([ADR-0022](../architecture/architecture-decisions/0022-least-privilege-database-roles.md)).
