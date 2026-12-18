# Contributing to RouteVPN Core

This is the entry point for changing this repository, for people and for AI
agents. Read it together with:

- [CLAUDE.md](CLAUDE.md): project rules in short;
- [CODE_REVIEW.md](CODE_REVIEW.md): what reviewers check;
- [docs/development/](docs/development/): setup, coding standards, testing
  strategy and the agent workflow;
- [docs/development/branch-protection.md](docs/development/branch-protection.md):
  the GitHub settings that enforce the merge rules below.

## Development workflow

1. **Set up** once ([development-setup.md](docs/development/development-setup.md)):
   ```bash
   ./scripts/gen-dev-env.sh        # development secrets (never commit .env or secrets/)
   make dev-up                     # full stack; `make deps-up` for PostgreSQL + Valkey only
   cd web && npm ci                # dashboard
   ```
2. **Design first when it matters.** A change to architecture, a trust
   boundary, the API contract, the Agent protocol or data retention needs an
   ADR with status *Proposed*
   ([template](docs/architecture/architecture-decisions/template.md)) before
   the code. A breaking change to API v1, a merged migration or a proto
   field number needs the maintainer's approval first.
3. **Branch from an up-to-date `main`** (see [naming](#branch-naming)).
4. **Implement with tests**, keeping code, tests, docs, OpenAPI, schema
   reference and both translations in the same branch
   ([testing requirements](#testing-requirements)).
5. **Keep the branch current.** Merge `main` into it, or rebase your own
   branch before anyone has reviewed it. Never rewrite a branch someone else
   pushed to.
6. **Run the checks locally**, then push and open a pull request
   ([PR process](#pull-request-process)).
7. **Address review**, get CI green, merge
   ([merge requirements](#merge-requirements)), and delete the branch.

## Branch naming

`<type>/<short-topic>`, lower case, words joined by hyphens. Add the issue
number when there is one.

| Type | Use for | Example |
|---|---|---|
| `feat/` | new behaviour | `feat/node-decommission` |
| `fix/` | bug fixes | `fix/123-card-pending-filter` |
| `security/` | security fixes and hardening (no exploit details in the name) | `security/refresh-reuse-window` |
| `refactor/` | changes with no behaviour change | `refactor/split-card-manager` |
| `perf/` | performance work | `perf/usage-ingest-batching` |
| `test/` | tests only | `test/billing-coverage` |
| `docs/` | documentation only | `docs/deployment-domains` |
| `ci/` | workflows, build, release | `ci/npm-audit` |
| `chore/` | dependencies, tooling, cleanup | `chore/bump-pgx` |

Automation keeps its own prefixes: `dependabot/…`, `claude/…` and
`release/vX.Y.Z` (the prepare-release workflow's release pull request).
Release tags are `vMAJOR.MINOR.PATCH` on `main` (`release.yml`): prepare
them with the prepare-release workflow, merge its pull request, then
publish the draft release
([deployment.md](docs/operations/deployment.md#preparing-a-release)).

## Commit message conventions

```text
<area>: <imperative summary, at most 72 characters>

Why the change is needed and what it does, wrapped at 72 columns.
Mention trade-offs, follow-ups and anything a reviewer could miss.

Closes #123
```

- **Area:**
  - the module or directory changed: `cards`, `vpn`, `nodes`, `auth`,
    `web`, `migrations`, `ci`, `docs`, `e2e`;
  - a Conventional Commits form such as `feat(nodes):` or `fix(cards):` is
    also accepted;
  - leave it out only when the change truly spans the repository.
- **Subject:**
  - imperative mood ("add", "fix", not "added" or "fixes");
  - no full stop at the end;
  - says what changes, not "update file".
- **Body:** explains *why*. The diff already shows *what*.
- **One logical change per commit** where practical; fixups are squashed
  before review or by the squash merge.
- **Never** put secrets, tokens, customer data or production hostnames in a
  commit message.
- **Trailers** (`Co-Authored-By:` and others) go at the end, after a blank
  line.

## Testing requirements

**Report a test only after running it and seeing the output.** Report
skipped integration tests as skipped.

| You changed | Run before pushing |
|---|---|
| Any Go code | `make fmt-check vet`, `make golangci-lint`, `make test-race` |
| Database access, services, handlers | `make test-integration` (PostgreSQL + Valkey through Docker) |
| A migration | `make migrate-validate`, and the integration tests that use the tables |
| `api/openapi/openapi.yaml` | `make openapi-sync` and `make api-docs`, then `cd web && npm run gen:api`, then `npm run check:api` |
| `api/proto` | `make proto`, then `make proto-check` |
| The dashboard (`web/`) | `cd web && npm run lint && npm run typecheck && npm test && npm run build && npm run check:api` |
| HTTP behaviour, auth flows, the dashboard's flows | `make dev-up`, then `make e2e …` and `cd web && npm run e2e` |
| Alerts and their delivery (`configs/prometheus/`, `configs/alertmanager/`) | `make prom-check`, `make test-alerting` |
| Compose, Nginx, Dockerfiles | `make compose-config`, `make docker-build` |
| Workflows (`.github/workflows/`) | `make actionlint` |
| Dependencies | `make vuln`, `make npm-audit` |

Rules for new code:
- **New behaviour has tests.** A bug fix has a test that failed before the
  fix.
- **New endpoints** have a negative test: unauthenticated and forbidden.
- **Integration tests** use a real database through `dbtest`, never SQL
  mocks.
- **Never skip, disable or weaken a test** to get green. Fix the cause, or
  say in the pull request why the test is wrong.

More detail: [testing-strategy.md](docs/development/testing-strategy.md)
and [integration-testing.md](docs/testing/integration-testing.md).

## Pull request process

1. **Open the pull request against `main`.** Open it as a draft early if
   you want feedback; mark it ready when it is complete.
2. **Title:** like a commit subject (`cards: accept the pending status
   filter`). With squash merge it becomes the commit on `main`.
3. **Description:** GitHub loads
   [the template](.github/pull_request_template.md). Fill in every section:
   - write "None" or "N/A, because …" rather than deleting a section;
   - paste the commands you ran and their results.
4. **Size:** keep it reviewable. Split large work into a series that each
   leaves `main` releasable. Generated files do not count toward the size,
   but say which files are generated.
5. **Self-review:** read your own diff, with [CODE_REVIEW.md](CODE_REVIEW.md)
   in hand, before asking for review.
6. **Reviewers:** `CODEOWNERS` requests the owners automatically. Add
   anyone else whose area you touch.

## Code review process

- **Reviewers:**
  - follow [CODE_REVIEW.md](CODE_REVIEW.md);
  - label comments **blocking**, **should** or **nit**;
  - try to give a first review within one working day.
- **Authors:**
  - answer every comment: push a fix, or explain why not;
  - do not resolve a reviewer's blocking thread yourself unless they
    agreed;
  - re-request review after addressing "changes requested".
- **Review state:** a new push dismisses earlier approvals (see the branch
  rules), so the reviewer approves the final code.
- **AI agents** can open pull requests and push fixes for review comments
  and CI failures on their own branches. They never approve or merge. A
  person approves.
- **Disagreements** about design go to an ADR or to the maintainer, not to
  an endless thread.

## Merge requirements

A pull request is merged only when all of these hold:

- **Required CI checks pass** on the latest commit, and the branch is up to
  date with `main`. The checks are listed in
  [branch-protection.md](docs/development/branch-protection.md#required-status-checks).
- **At least one approving review** from someone other than the author,
  given after the last push.
- **All review conversations resolved.**
- **No unapproved breaking change:**
  - API v1 stays additive;
  - merged migrations are not edited;
  - proto field numbers are not reused;
  - [CHANGE-READINESS](CODE_REVIEW.md#10-production-readiness) is complete.
- **Merge method:** **squash merge** by default, or **rebase merge** for a
  series of clean commits. `main` keeps a linear history. After merging,
  delete the branch.

**Direct pushes to `main` and force pushes are not allowed.** GitHub
enforces this only once the branch rules are switched on. Until then it
is a rule everyone follows. See
[branch-protection.md](docs/development/branch-protection.md) for why they
may not be on yet, and how to turn them on.

## Security

Never commit secrets. If one is committed, rotate it at once: rewriting
history does not un-leak it. Report vulnerabilities privately to the
maintainer, not in a public issue or pull request. See
[docs/security/](docs/security/).
