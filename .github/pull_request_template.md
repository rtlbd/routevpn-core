<!--
Fill in every section. Write "None" or "N/A, because ..." rather than
deleting one, so reviewers can see it was considered. Review standards:
CODE_REVIEW.md. Process: CONTRIBUTING.md. Never paste secrets, tokens,
customer data or production hostnames here.
-->

## Summary and purpose

<!-- What changes and why. Link the ADR for a design decision. -->

## Type of change

- [ ] Bug fix (non-breaking)
- [ ] New feature (additive)
- [ ] Breaking change (API v1, proto, config or migration; needs approval, see CONTRIBUTING.md)
- [ ] Security fix or hardening
- [ ] Refactor (no behaviour change)
- [ ] Performance
- [ ] Database migration
- [ ] Dashboard (`web/`)
- [ ] CI, build or operations (`.github/`, `deployments/`, `configs/`, `scripts/`)
- [ ] Documentation only
- [ ] Dependency update

## Changes made

<!-- The main changes, grouped by area (module, handler, page, workflow). -->

-

## Related issues

<!-- "Closes #123", "Part of #123", TODO.md item or known limitation. -->

## Testing and validation

<!-- Tick only what you ran, and paste the result line. Say "not run" and why
for anything skipped. Skipped integration tests count as not run. -->

- [ ] `make fmt-check vet`
- [ ] `make golangci-lint` / `make staticcheck`
- [ ] `make test-race` (unit)
- [ ] `make test-integration` (PostgreSQL + Valkey)
- [ ] `make migrate-validate` (migrations changed)
- [ ] `make proto-check` (`api/proto` changed)
- [ ] `make prom-check` (alerts changed)
- [ ] `make actionlint` (workflows changed)
- [ ] Web: `npm run lint && npm run typecheck && npm test && npm run build && npm run check:api`
- [ ] End-to-end: `make e2e` and/or `cd web && npm run e2e` against `make dev-up`
- [ ] New endpoint has a negative test (unauthenticated and forbidden)

Results:

```text

```

## Security checklist

<!-- docs/security/security-checklist.md. Explain any box left unticked. -->

- [ ] Authorisation is enforced in the route table (`adminRoutes()` permission) **and** in the service
- [ ] No cross-user or cross-reseller access; IDs from the request are checked against the caller
- [ ] Input is validated; unknown JSON fields are refused (422)
- [ ] No secrets, tokens, codes, bodies or query strings in logs, errors, metrics or audit details
- [ ] Secrets only through `config.Secret` / `_FILE`; nothing committed
- [ ] Privileged state changes are audited in the same transaction
- [ ] Rate limits considered for anything an anonymous or cheap caller can repeat
- [ ] Dashboard: no tokens in storage, CSP-safe (no inline script, remote assets or `dangerouslySetInnerHTML`)
- [ ] Node/Agent trust boundary unchanged, or the threat model is updated

## Database changes and migration

- [ ] No database change
- [ ] New migration `migrations/NNNNN_name.sql` with Up **and** Down; no merged migration edited
- [ ] Expand/contract safe: old and new application versions both work against the new schema
- [ ] Constraints named; `routevpn_app` granted least privilege; ledgers and audit stay append-only
- [ ] Long-running or locking statements considered (indexes `CONCURRENTLY` where needed)
- [ ] `docs/database/schema-reference.md` updated

<!-- Data backfill, lock duration and table sizes, if relevant. -->

## API compatibility and breaking changes

- [ ] No API change
- [ ] `api/openapi/openapi.yaml` updated, `make openapi-sync` and `make api-docs` run, `web/src/api/schema.d.ts` regenerated
- [ ] Additive only within v1 (no removed or renamed fields, no new required inputs, no changed status codes)
- [ ] New error codes in `httpx`, the spec enum and `docs/api/error-codes.md`
- [ ] Creating POSTs added to `idempotentRoutes`
- [ ] `agent.proto` change is additive; no field number reused (`make proto-check`)

<!-- Describe any breaking change and who approved it. -->

## Performance impact

<!-- New queries and their indexes, per-request work, job volume, memory,
Valkey keys, payload size. "None expected" with a reason is fine. -->

## Deployment requirements

- [ ] Nothing beyond the usual image rollout
- [ ] New configuration variables (validated in `internal/platform/config`, documented in `docs/operations/configuration.md`)
- [ ] New secrets or files to provision
- [ ] Migration to run before the rollout (`migrate up`)
- [ ] Ordering with the Agent (`routevpn-agent`) or node gateway
- [ ] Metrics, alerts or dashboards to watch after the rollout

<!-- Exact steps an operator follows, if any. -->

## Rollback considerations

<!-- Can the previous image digests be redeployed as-is? Is the migration
backward compatible? Any data written by this version that the old version
cannot read? Feature switch to turn it off? -->

## Developer checklist

- [ ] One logical change; no unrelated edits
- [ ] Code, tests, docs, OpenAPI, schema reference and both translations (`en`, `bn`) change together
- [ ] Follows `CLAUDE.md`, `docs/development/coding-standards.md` and `CODE_REVIEW.md`
- [ ] No new dependency, or the reason is given here and the version is pinned
- [ ] Known limitations, ADRs and `TODO.md` updated where relevant
- [ ] Commit messages follow CONTRIBUTING.md
- [ ] I reviewed my own diff before requesting review
