# User Management

- **Status:** Planned (Phase 2). No code yet. The package boundary is reserved at `internal/users`.
- **Purpose:** Own user profile data and the account lifecycle.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Profile (display name, locale, timezone) separate from credentials
- Account status: `pending_verification → active → suspended → deleted` (deletion = anonymisation plus a retention window)
- Arbitrary admin-visible metadata (JSONB, schema-validated keys)
- Admin search and filtering (email prefix, status, created range, reseller) with cursor pagination

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- `users`
- `user_profiles`

## Invariants and security rules

- Email is unique case-insensitively (`citext` or a lower() unique index).
- Status transitions are validated in the domain service and audited.
- Soft deletion only for users (legal and audit retention). PII is scrubbed on deletion.

## API surface (planned)

- `GET/PATCH /api/v1/profile`
- `GET /api/v1/admin/users`
- `GET/PATCH /api/v1/admin/users/{id}`
- `POST /api/v1/admin/users/{id}/suspend|reactivate`

## Required tests

- status transition matrix
- search pagination stability
- authorization: users see only themselves

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
