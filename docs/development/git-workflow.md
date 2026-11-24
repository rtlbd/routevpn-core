# Git Workflow

- `main` is always releasable and protected: PRs only, required CI checks
  (one per workflow file in `.github/workflows/`: `lint`, `golangci-lint`, `gitleaks`, `test`, `migrations`, `vulncheck`, `build`, `docker`, `e2e`; exact check names in [integration-testing.md](../testing/integration-testing.md#ci)), at
  least one review, linear history (squash or rebase merge).
- Branches: `feat/<topic>`, `fix/<topic>`, `chore/<topic>`, `docs/<topic>`.
  Automation may use its own prefixes.
- Commits: imperative subject ≤ 72 chars, optionally prefixed by area
  (`queue: fence completion on attempt number`). The body explains *why*.
- One logical change per PR, with code, tests, docs and OpenAPI together.
- Never commit secrets. If one is committed, rotate it immediately.
  Rewriting history does not un-leak it.
- Releases: annotated tags `vMAJOR.MINOR.PATCH`. The image is tagged with the
  version and deployed by digest.
