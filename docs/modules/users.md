# User Management

- **Status:** Implemented (Phase 2). Code: `internal/users`.
- **Purpose:** Own accounts and profiles: the account lifecycle, profile
  editing and administrative user management. Credentials belong to
  [auth](auth.md), roles to [admin-rbac](admin-rbac.md).

## Data model

`users` (credentials columns included) and `user_profiles` (1:1); see
[schema-reference.md](../database/schema-reference.md#00003_identity).

- E-mail addresses are trimmed and lower-cased (local part included, a
  deliberate product decision against look-alike duplicates), must be a single
  bare address with a dotted domain, and are unique (`users_email_uq`). The
  database also rejects any address that is not lower case.
- `metadata` is a free-form JSON object for administrators (at most 16 KiB,
  keys 1–64 characters).
- Profile: `display_name` (≤ 100 characters, no control characters), `locale`
  (BCP 47 tag, default `en`), `timezone` (IANA name, default `UTC`; the time
  zone database is embedded in the binary because the runtime image has none).

## Account lifecycle

```mermaid
stateDiagram-v2
  [*] --> pending_verification: register / invite / CLI
  pending_verification --> active: e-mail verified (or password reset)
  pending_verification --> suspended: admin
  active --> suspended: admin
  suspended --> pending_verification: reactivate (never verified)
  suspended --> active: reactivate (verified)
  pending_verification --> deleted
  active --> deleted
  suspended --> deleted
  deleted --> [*]
```

Database CHECK constraints keep the columns consistent with the status
(`active` requires a verified address, `pending_verification` requires an
unverified one, `suspended` if and only if `suspended_at` is set, `deleted` if
and only if `deleted_at` is set), so an inconsistent row cannot be written
even by a buggy caller. The service additionally requires a suspension reason
(1–500 characters).

**Deletion is anonymisation.** In one transaction: every session is revoked,
2FA material and pending single-use tokens are deleted, roles are removed, the
e-mail becomes `deleted-<id>@deleted.invalid` (freeing the address), the
password hash becomes unusable, metadata and profile fields are cleared, and
the event is audited. The row stays so that audit records and future foreign
keys (subscriptions, payments) remain meaningful.

## Authorization rules

Implemented in the service (not only in HTTP middleware):

- A user reads and edits only their own profile (`/api/v1/profile`). There is
  no endpoint that takes another user's ID without an admin permission.
- Administrative operations require the permission (`users:read`,
  `users:write`, `users:suspend`, `users:delete`).
- **No self-administration:** an administrator cannot update, suspend,
  reactivate or delete their own account through the admin API.
- **Privilege hierarchy:** an administrator can modify only accounts whose
  permissions are a subset of their own (a `support` agent cannot suspend an
  `admin`; an `admin` cannot delete a `superadmin`). Checked inside the
  transaction with the target row locked.
- Suspended and deleted accounts cannot edit their profile.

## Lifecycle hooks

Other modules register `users.LifecycleHook` implementations and run inside
the same transaction as suspension and deletion: suspension queues removal
of the account's VPN peers ([devices](devices.md#account-lifecycle));
deletion revokes and anonymises its devices and cancels its subscription
([subscriptions](subscriptions.md#account-lifecycle)). Hooks never write audit
records (the deletion's own entry covers them), because `audit.Record` must be
the last statement of a transaction.

`CheckManage` (permission, no self-administration, hierarchy) is exported so
the subscriptions and devices modules apply the same rule to a user's
resources.

## API

| Endpoint | Permission |
|---|---|
| `GET /api/v1/profile`, `PATCH /api/v1/profile` | authenticated |
| `GET /api/v1/admin/users` (search: `email_prefix`, `status`, `created_after`, `created_before`, cursor) | `users:read` |
| `GET /api/v1/admin/users/{id}` | `users:read` |
| `PATCH /api/v1/admin/users/{id}` (profile fields, `metadata`) | `users:write` |
| `POST /api/v1/admin/users/{id}/suspend` (`reason`, 1–500 characters) | `users:suspend` |
| `POST /api/v1/admin/users/{id}/reactivate` | `users:suspend` |
| `DELETE /api/v1/admin/users/{id}` | `users:delete` |

Search is newest first with a keyset cursor on `(created_at, id)`, so pages
stay stable while new accounts are created. `email_prefix` is matched with
`LIKE` after escaping `%`, `_` and `\`, and uses a `text_pattern_ops` index.
Account creation by staff (`POST /api/v1/admin/users`: an invitation, or a
password with an optional plan, ADR-0045) is implemented by [auth](auth.md).

## Audit events

`users.profile_updated` (changed field names only), `users.self_deleted`,
`admin.user_updated`, `admin.user_suspended` (with reason and number of
revoked sessions), `admin.user_reactivated`, `admin.user_deleted`.

## Tests

`internal/users/users_test.go`: normalisation, profile validation, status
transitions and anonymisation, search pagination and filters (including LIKE
escaping), and authorization (permission, self-action,
hierarchy) for every administrative operation. HTTP coverage in
`internal/app/api/identity_integration_test.go`.

## Not in Phase 2

- Changing the e-mail address (needs re-verification of the new address).
- Reseller scoping of user management (Phase 6, with the reseller module).
- A retention job that purges anonymised rows (not needed while rows hold no
  personal data).
