---
paths:
  - "api/openapi/**"
  - "docs/api/**"
---

# OpenAPI rules

- `api/openapi/openapi.yaml` is canonical. `docs/api/openapi.yaml` is a
  copy made by `make openapi-sync`; never edit the copy.
- The spec is OpenAPI 3.2.1 (ADR-0033). Use no 3.2-only construct
  (`query`, `additionalOperations`, `querystring`, `itemSchema`,
  `dataValue`/`serializedValue`, tag `parent`/`kind`) until
  `openapi-typescript` supports it, and no deprecated field: in schemas
  use `examples: [...]`, not `example`.
- v1 is additive. Breaking changes need `/api/v2` and explicit approval.
- After a change:
  1. run `make openapi-sync` and `make api-docs` (regenerates
     `docs/api/reference/`; give new fields `examples` in the spec when
     the generated value would be meaningless);
  2. run `go test ./internal/app/api/...` (route coverage and error-code
     catalogue);
  3. run `cd web && npm run gen:api`, and commit `web/src/api/schema.d.ts`.
- New error codes go in `httpx`, the spec enum,
  `docs/api/error-codes.md` and the `errors.*` keys of both web
  translations.
- Load the `api-contract` skill.
