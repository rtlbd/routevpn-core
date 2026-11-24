# Admin & RBAC

- **Status:** Planned (Phase 2). No code yet. The package boundary is reserved at `internal/admin`.
- **Purpose:** Decide what an authenticated principal may do.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Roles (`customer`, `reseller`, `support`, `admin`, `superadmin`) and fine-grained permissions (`users:read`, `nodes:write`, ...)
- Many-to-many role↔permission. Users may hold several roles.
- Resource-level checks (ownership, reseller-scope) in domain services, not only in middleware
- Staff accounts require 2FA
- Admin activity is tracked through the audit module

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `roles`
- `permissions`
- `role_permissions`
- `user_roles`

## Invariants and security rules

- Deny by default: every admin route declares its required permission, and a test walks the router to assert that.
- Resellers can act only on their own customers.
- Permission changes take effect on the next token refresh (permissions in the access token) or immediately for revocation-sensitive actions (checked against the DB).

## API surface (planned)

- `GET/POST/PATCH /api/v1/admin/roles`
- `PUT /api/v1/admin/users/{id}/roles`

## Required tests

- route-permission coverage test
- horizontal privilege escalation (user A → user B resources)
- reseller scoping

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
