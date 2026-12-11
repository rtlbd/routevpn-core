# Claude Code Workflow

How Claude Code is set up for this repository, and how to use it for feature
work. Everything here is project-scoped and committed. Nothing changes a
developer's global Claude Code configuration.

## Files

| Path | What it is | Loaded |
|---|---|---|
| `CLAUDE.md` | Short project guide: stack, conventions, commands, checklists | every session |
| `.claude/rules/*.md` | Hard rules scoped by `paths` (Go, migrations, proto/nodegw, OpenAPI, web) | when Claude reads or edits a matching file |
| `.claude/skills/<name>/SKILL.md` | Task playbooks | on demand, by description or `/<name>` |
| `.claude/agents/<name>.md` | Subagent roles, each with preloaded skills | when the main session delegates |
| `.claude/settings.json` | Shared permissions: verification commands allowed; restore and failover scripts ask first; `.env` and `secrets/` denied | every session, after the folder is trusted |

Formats follow the current Claude Code documentation:

- skills: <https://code.claude.com/docs/en/skills>
- subagents: <https://code.claude.com/docs/en/sub-agents>
- memory and rules: <https://code.claude.com/docs/en/memory>
- settings: <https://code.claude.com/docs/en/settings>

Personal overrides belong in `.claude/settings.local.json`, which is not
committed.

## Skills

| Skill | Use for |
|---|---|
| `go-backend` | Go services, handlers, repositories, jobs, config |
| `api-contract` | OpenAPI-first endpoint changes, error codes, web type generation |
| `database-migrations` | goose migrations, expand/contract, grants, schema docs |
| `vpn-control-plane` | peers, provisioning, reconciliation, IPAM, scheduler, nodes, sessions, usage |
| `agent-protocol` | `agent.proto`, node gateway, mTLS and PKI, command mailbox |
| `dashboard-design-system` | visual and UX design of dashboard screens |
| `dashboard-frontend` | React and TypeScript implementation in `web/` |
| `security-review-routevpn` | security review against the project threat model |
| `test-strategy` | choosing, writing and running tests; reporting results honestly |
| `operations-observability` | metrics, alerts, dashboards, compose, images, CI, backups |
| `change-readiness` | pre-merge sync matrix, review rules, final report |

Several areas from the original setup brief are folded into these skills
instead of having their own, because they did not add independent value:

| Area from the brief | Where it went | Why |
|---|---|---|
| distributed systems, performance | `vpn-control-plane`, `go-backend`, `database-migrations` | covered there |
| Linux networking, WireGuard host configuration | — | The Core does no host networking; that lives in the Agent repository. |
| responsive layout, accessibility | `dashboard-design-system` | covered there |

## Agents and coordination

The **main Claude Code session acts as the Lead Architect**. It talks to
the user, asks `lead-architect` for a plan when the work spans several
areas, starts the engineers, and integrates their results. Claude Code can
nest subagents, but these agents are not given the Agent tool, so all
coordination stays in the main session.

| Agent | Edits files | Preloaded skills |
|---|---|---|
| `lead-architect` | no | go-backend, api-contract, database-migrations, vpn-control-plane, change-readiness |
| `go-backend-engineer` | yes, assigned paths | go-backend, api-contract, database-migrations, test-strategy |
| `vpn-networking-engineer` | yes, assigned paths | vpn-control-plane, agent-protocol, go-backend, test-strategy |
| `dashboard-designer` | no (writes specs) | dashboard-design-system |
| `frontend-engineer` | yes, assigned paths under `web/` | dashboard-frontend, dashboard-design-system, test-strategy |
| `security-engineer` | no | security-review-routevpn |
| `qa-engineer` | test files only | test-strategy, change-readiness |

"No" means the agent has no Edit or Write tool. These agents still have
Bash so they can run read-only commands. Treat that as a role boundary
enforced by the prompt, not a sandbox.

### Preventing conflicting edits

- The lead's plan gives every work package an explicit list of files and
  directories. **No path belongs to two packages.**
- Shared files have one owner and run in order. These are
  `api/openapi/openapi.yaml`, `web/src/api/schema.d.ts`,
  `web/src/i18n/en.ts` and `bn.ts`, `internal/app/api/v1/routes.go`,
  `internal/admin/permissions.go`, and new migration numbers.
- Engineers run in parallel only on disjoint paths. Otherwise run them one
  after another, or start them with worktree isolation (the Agent tool's
  `isolation: "worktree"`) and merge in the main session.
- Engineers report changes they need outside their paths instead of making
  them.

## Feature workflow

For every significant feature:

1. **Inspect.** The main session, or `lead-architect`, reads the current
   implementation, module docs and ADRs.
2. **Requirements.** Confirm scope and non-goals with the user, and say
   which existing behaviour must not change.
3. **Plan.** `lead-architect` produces a plan:
   - the affected modules;
   - the contracts (OpenAPI, migration, proto, permissions);
   - the work packages, each with its paths;
   - the order of the work.
4. **Architecture and security review of the plan.** `security-engineer`
   reviews the plan when it touches auth, data, money or nodes. Breaking
   changes go back to the user for approval.
5. **Design before UI.** `dashboard-designer` writes the screen spec from
   real API fields.
6. **Contract first.** OpenAPI, migration or proto changes land first,
   followed by `make openapi-sync`, `make proto` and `npm run gen:api`.
7. **Implement.** Use `go-backend-engineer` and `vpn-networking-engineer`,
   then `frontend-engineer`, with the coordination rules above.
8. **Tests.** Engineers write tests with their code. `qa-engineer` fills
   the gaps and adds negative and phone-layout cases.
9. **Verify.** Run the formatting, lint, unit, integration and web
   commands from `CLAUDE.md` §12. Run e2e when a stack is available.
10. **Review.**
    - `security-engineer` on the diff;
    - `dashboard-designer` on the UI diff (UX, responsiveness,
      accessibility);
    - `lead-architect` on integration;
    - optionally the built-in `/code-review` and `/security-review`
      commands.
11. **Docs.** Work through the `change-readiness` sync matrix (module
    docs, schema reference, error codes, ADR, known limitations, both
    translations).
12. **Report.** Use the `change-readiness` final report. Every check is
    listed as passed, failed, skipped (with the reason) or not run.

**Never report a test as passed if it was not run.**

## Official Anthropic plugins (optional)

These were verified on 2026-12-11 against `anthropics/claude-plugins-official`
(commit `60e6c44`) and `anthropics/skills` (commit `c82f95b`). None is
required: the project skills above are self-contained. Install them per
developer (default user scope), or with `--scope project` if the team agrees
to enable them in the committed settings.

The `claude-plugins-official` marketplace is added automatically on the
first interactive session. On a fresh machine or in CI, add it first:

```bash
claude plugin marketplace add anthropics/claude-plugins-official
```

### Recommended

| Plugin | Contents | Install | Needs |
|---|---|---|---|
| `feature-dev` | `/feature-dev` command; agents `code-explorer`, `code-architect`, `code-reviewer` | `claude plugin install feature-dev@claude-plugins-official` | — |
| `pr-review-toolkit` | `review-pr` command; agents including `silent-failure-hunter`, `pr-test-analyzer` and `type-design-analyzer` | `claude plugin install pr-review-toolkit@claude-plugins-official` | — |
| `gopls-lsp` | gopls language server for `.go` | `claude plugin install gopls-lsp@claude-plugins-official` | `go install golang.org/x/tools/gopls@latest`, with `$GOPATH/bin` on `PATH` |
| `typescript-lsp` | TypeScript language server for `web/` | `claude plugin install typescript-lsp@claude-plugins-official` | `npm install -g typescript-language-server typescript` |

In a session, use `/plugin install <name>@claude-plugins-official`.

### Use with care

- **`frontend-design`** (also in `anthropics/skills`) pushes toward
  distinctive new aesthetics. **The project design system takes
  precedence.** Use it only for brand-new surfaces, and only together with
  `dashboard-design-system`.
- **`security-guidance`** is hooks-only. It runs an LLM review on edits
  and commits. It needs Python 3.8+, installs the Agent SDK with pip on
  first use, and costs tokens on every edit.
- **`skill-creator`** and **`plugin-dev`** are only useful when you
  maintain the skills in `.claude/skills/`.

### Not recommended here

| Plugin or skill | Why not |
|---|---|
| `code-review` plugin | Built around `gh pr` commands; Claude Code's built-in `/code-review` covers local diffs. |
| `webapp-testing` skill | Python Playwright; this project uses TypeScript Playwright in `web/e2e`. |
| `claude-security` | Proprietary licence. Needs legal review first. |
| `web-artifacts-builder`, `theme-factory`, `canvas-design`, `brand-guidelines` | Unrelated to this product, or they would impose another visual identity. |

## Maintaining this setup

- Keep `CLAUDE.md` under about 200 lines. Put detail in `docs/` or in a
  skill.
- When a convention changes, update the doc first, then the skill or rule
  that points to it.
- Skill and agent names are referenced from `CLAUDE.md`, this page and the
  agents' `skills:` lists. Rename them everywhere at once.
