# Branch Protection for `main`

The merge rules in [CONTRIBUTING.md](../../CONTRIBUTING.md#merge-requirements)
are enforced by GitHub repository settings. Files in the repository cannot
switch them on. This page says what to configure, where, and what is in the
way today.

## Status (checked 2026-12-11)

**Not enforced.** `rtlbd/routevpn-core` is a **private** repository of an
organisation on the **Free** plan. For such repositories GitHub offers
neither branch protection nor rulesets: the API answers
`403 Upgrade to GitHub Pro or make this repository public to enable this feature`.
`CODEOWNERS` review requests have the same limit.

To enforce the rules, do one of these:

1. **Upgrade the organisation** to GitHub Team (or Enterprise). This is the
   recommended option, because the repository stays private.
2. **Make the repository public.** Read the warnings in
   [Self-hosted runners](#self-hosted-runners-and-forks) first. The node
   Agent and the security design would become public as well.

Until then, CI still runs on every pull request, and the rules below are a
team agreement: no direct pushes to `main`, no force pushes, merge only
with green checks.

## One maintainer and required approvals

GitHub never counts an author's approval of their own pull request.

**The problem today:**
- every pull request is opened from the maintainer's account, including
  those an AI agent prepares;
- so "require 1 approval" would block every merge until a second person
  with write access reviews.

**Options:**
- **Recommended:** add a second reviewer (a collaborator with write access)
  and keep 1 approval.
- **Until then:** set *Required approvals* to `0`. Keep everything else:
  pull request only, required checks, resolved conversations, no force
  push.
- **Or:** add the *Repository admin* role as a bypass actor with
  *For pull requests only*. An admin can then merge a pull request without
  an approval, but can still not push directly. Every bypass is shown in
  the rule insights, so it stays visible.

Do not enable *Require review from Code Owners* while the only code owner
(`.github/CODEOWNERS`) authors the pull requests, for the same reason.

## Recommended ruleset

Settings → Rules → Rulesets → **New ruleset → Import a ruleset**, and choose
[`main-branch-ruleset.json`](main-branch-ruleset.json). Or with the API, as
an organisation or repository admin:

```bash
gh api -X POST repos/rtlbd/routevpn-core/rulesets --input docs/development/main-branch-ruleset.json
```

It targets the default branch (`main`) with no bypass actors. Each rule:

| Rule | Setting | Why |
|---|---|---|
| **Require a pull request before merging** | 1 approval; dismiss stale approvals on new commits; require approval of the most recent push; **require conversation resolution** | Every change is reviewed in its final form, and no open question is left behind. |
| Allowed merge methods | squash, rebase | Keeps `main` linear ([git-workflow.md](git-workflow.md)). |
| **Require status checks to pass** | The checks below; **require branches to be up to date** | `main` stays releasable. The checks ran against the code that will be merged. |
| **Block force pushes** | on | History on `main` is never rewritten. |
| **Restrict deletions** | on | `main` cannot be deleted. |
| Require linear history | on | Matches the merge methods. |
| No direct pushes | from the pull-request rule | A push to `main` that did not come through a merged pull request is refused, for admins too, since there are no bypass actors. |

If you use classic branch protection rules instead of a ruleset, the
settings are the same: Settings → Branches → Add rule for `main`.
- Turn on:
  - *Require a pull request before merging* (1 approval, dismiss stale,
    require approval of the most recent push);
  - *Require status checks to pass* (strict), with the list below;
  - *Require conversation resolution before merging*;
  - *Require linear history*;
  - *Do not allow bypassing the above settings*.
- Leave *Allow force pushes* and *Allow deletions* off.

### Required status checks

These are the job names of the workflows that run on every pull request.
GitHub matches them exactly. All come from the GitHub Actions app
(integration id 15368).

| Check | Workflow |
|---|---|
| `Format, vet, staticcheck, tidy` | `lint.yml` (also buf and actionlint) |
| `golangci-lint` | `golangci-lint.yml` |
| `Tests (unit + integration, race detector)` | `test.yml` |
| `Migration validation` | `migrations.yml` |
| `Build binaries` | `build.yml` |
| `Lint, type check, test, build` | `web.yml` |
| `Image build, scan and compose validation` | `docker.yml` (also promtool and Trivy) |
| `Dependency vulnerability scan` | `vulncheck.yml` (govulncheck) |
| `Dashboard dependency audit (npm)` | `vulncheck.yml` (npm audit) |
| `gitleaks` | `gitleaks.yml` |
| `End-to-end (compose stack)` | `e2e.yml` |
| `End-to-end with the Agent` | `agent-e2e.yml` |

**Do not require these:**
- `Off-host backup round trip` (`backups.yml`) runs on pull requests only
  when backup files change. A required check that never starts blocks the
  merge for ever.
- `dast.yml` (daily), `release.yml` (tags) and `prepare-release.yml`
  (started by hand) do not run on pull requests; `release-draft.yml` runs
  only when a pull request is closed.
- `update-go_modules-graph` is GitHub's dependency graph, not a check.

`End-to-end with the Agent` checks out `routevpn-agent` at `main`. A break
there turns this repository's pull requests red as well. That is
intentional: the Core and the Agent must keep working together. Fix the
cause rather than dropping the check.

**When you rename a job** (`name:` in a workflow), update this table,
[`main-branch-ruleset.json`](main-branch-ruleset.json) and the ruleset in
GitHub in the same pull request. Otherwise the old name stays required and
never reports.

## Other repository settings

These are manual too. They are recommended alongside the ruleset.

**Settings → General → Pull Requests:**
- allow squash merging, with the pull request title and description as the
  default message;
- allow rebase merging;
- turn off merge commits;
- turn on *Always suggest updating pull request branches*;
- turn on *Automatically delete head branches*.

**Settings → Actions → General:**
- *Workflow permissions*: **Read repository contents and packages
  permissions**. The workflows already declare least-privilege
  `permissions`, and `release.yml` raises only what it needs;
- turn off *Allow GitHub Actions to create and approve pull requests*;
- *Fork pull request workflows*: keep them off for this private repository,
  or require approval for all outside collaborators (see below).

**Settings → Code security:**
- turn on Dependabot alerts and security updates. Version updates are
  configured in `.github/dependabot.yml`;
- turn on secret scanning and push protection where the plan offers them.
  `gitleaks.yml` scans every pull request either way.

**Settings → Environments** (for a future deployment workflow):
- an environment `production` with required reviewers;
- deployment branches limited to protected branches and `v*` tags;
- its secrets stored there, not in repository secrets
  ([deployment.md](../operations/deployment.md#ci-vs-deployment)).

**Organisation:**
- members need 2FA (*Require two-factor authentication*);
- default repository permission is *Read*.

## Self-hosted runners and forks

Every workflow runs on GitHub-hosted runners (`ubuntu-latest`) by default
(ADR-0024, second amendment; see
[integration-testing.md](../testing/integration-testing.md#ci)). Each job gets
a fresh virtual machine, so code from a pull request cannot reach the next job.
The repository variables `RUNS_ON`, `RELEASE_RUNS_ON` and `DEPLOY_RUNS_ON` can
move jobs to self-hosted runners again; on those, code from a pull request
runs on your machines.

- **Private repository:** only people with access can open pull requests,
  and fork workflows are off by default. Keep it that way.
- **Public repository:** anyone can fork the repository and open a pull
  request. Before making it public:
  - check that `RUNS_ON` and `RELEASE_RUNS_ON` are unset or GitHub-hosted;
  - in the organisation's runner groups, do not allow public repositories
    on a self-hosted group;
  - require approval of workflows for all outside contributors
    (*Settings → Actions → General*);
  - make routevpn-agent public at the same time: each repository's
    end-to-end workflow uses an action from the other, and a public
    repository cannot use an action from a private one.

  Never give pull-request jobs secrets. The workflows use none today.
  `prepare-release.yml` starts the pull-request workflows on its release
  branch with `workflow_dispatch`; they keep no secrets that way either
  ([deployment.md](../operations/deployment.md#preparing-a-release)).
- **Releases:** `release.yml` runs on a fresh GitHub-hosted virtual machine,
  so a pull request cannot poison it
  ([ADR-0024](../architecture/architecture-decisions/0024-release-supply-chain.md)).
- **Deploy:** the deploy job connects to the server over SSH. GitHub-hosted
  runners have changing addresses, so either let the server's SSH port
  accept them (the key may only run the deploy command) or set
  `DEPLOY_RUNS_ON` to a dedicated self-hosted runner that runs no
  pull-request jobs ([ci-deploy.md](../operations/ci-deploy.md)).

## Checking the configuration

After enabling the ruleset:

1. Push a commit straight to `main` from a clone. It must be refused.
2. Open a pull request with a failing check. The merge button must stay
   blocked.
3. Leave a review comment unresolved. The merge must stay blocked.
4. Settings → Rules → Insights shows each evaluation and any bypass.
