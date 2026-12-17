# Git Workflow

The full process (branches, commits, pull requests, review, merging) is in
[CONTRIBUTING.md](../../CONTRIBUTING.md); review standards are in
[CODE_REVIEW.md](../../CODE_REVIEW.md). In short:

- `main` is always releasable. Changes reach it only through pull requests,
  with every required CI check green (exact check names in
  [branch-protection.md](branch-protection.md#required-status-checks)),
  at least one approval and resolved conversations. History is linear
  (squash or rebase merge). GitHub enforces this only once the ruleset is
  enabled, which the current plan does not allow
  ([branch-protection.md](branch-protection.md#status-checked-2026-12-11)).
- Branches: `<type>/<topic>` with `feat`, `fix`, `security`, `refactor`,
  `perf`, `test`, `docs`, `ci` or `chore`. Automation uses its own prefixes
  (`dependabot/`, `claude/`).
- Commits: imperative subject ≤ 72 chars, prefixed by area
  (`queue: fence completion on attempt number`). The body explains *why*.
- One logical change per PR, with code, tests, docs and OpenAPI together.
- Never commit secrets. If one is committed, rotate it immediately.
  Rewriting history does not un-leak it.
- Releases: tags `vMAJOR.MINOR.PATCH` on `main`, created by publishing the
  draft release that the prepare-release workflow's pull request leads to
  ([deployment.md](../operations/deployment.md#preparing-a-release)).
  The image is tagged with the version and deployed by digest.
