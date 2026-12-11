# ADR-0033: The API contract is written in OpenAPI 3.2.1

- **Status:** Accepted
- **Date:** 2026-12-11

## Context

The REST contract, `api/openapi/openapi.yaml`, was written in OpenAPI
3.1.0. Since then the OpenAPI Initiative has published 3.1.1 (2024-10-24),
3.1.2 and 3.2.0 (2025-09-19), and 3.2.1 (2026-09-10). Minor versions are
additive: a 3.1 description that uses no deprecated field is also a valid
3.2 description. 3.2 adds features the API might use later, such as the
`QUERY` method, `in: querystring` parameters, `itemSchema` for streamed
responses, and `summary`, `parent` and `kind` on tags. It also deprecates
some fields, for example the Example Object's `value` for non-JSON
targets and XML's `wrapped` and `attribute`.

Three tools read the spec:

1. `internal/app/api/api_test.go` reads it as plain YAML: router coverage,
   the error-code catalogue and the docs copy.
2. `internal/app/api/apidoc` reads it as YAML and generates
   `docs/api/reference/`.
3. `openapi-typescript` 7.13.0, the newest release, generates the
   dashboard's `web/src/api/schema.d.ts`. It parses the spec with
   `@redocly/openapi-core` 1.34, which reads every `3.2.x` description as
   3.1. Its source calls this "temporary support for 3.2".

## Decision

- The contract declares `openapi: 3.2.1`, the latest published version.
  `loadSpec` in `api_test.go` requires exactly that value.
- Deprecated fields are not used. The two schema-level `example` fields
  (deprecated since 3.1) became JSON Schema `examples`.
- Until `openapi-typescript` and its parser support 3.2 natively, the spec
  uses only constructs that 3.1 also has. In particular it uses no `query`
  operation or `additionalOperations`, no `querystring` parameter, no
  `itemSchema`, no Example Object `dataValue`/`serializedValue`, and no
  tag `parent`/`kind`.
- The reference generator refuses any Path Item field it cannot render,
  including `query` and `additionalOperations`, so the reference cannot
  silently leave an operation out (`TestGenerateRefusesUnsupportedPathItemFields`).

## Consequences

- The contract states the current version of the standard. Validators and
  editors that know 3.2 check it against the 3.2 rules.
- The upgrade changed no request or response shape. The generated
  `schema.d.ts` and `docs/api/reference/` are byte-for-byte unchanged.
- Adopting a 3.2-only feature takes more than a spec edit. First check
  that the `openapi-typescript` release in use supports it: generate the
  types and compare them, and teach `apidoc` the new construct. Then
  revise this ADR.
- No new dependency.

## Alternatives considered

- **Stay on 3.1.0.** This was safe, but it keeps the contract a minor
  version behind for no technical reason, since our tools read both
  versions alike.
- **3.1.2, the latest 3.1 patch.** This brings nothing over 3.2.1 here:
  patch releases change no rules.
- **Use 3.2 features now.** No endpoint needs them, and the dashboard's
  type generator does not yet understand them.
