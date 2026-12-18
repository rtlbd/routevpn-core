#!/usr/bin/env bash
# scripts/release.sh on a made-up repository (no network, no Docker): the
# next version, the previous tag, the notes (grouping, migrations, API
# operations, Agent contract, settings, images, toolchain, modules,
# packages), the release files it edits, a CHANGELOG section and the
# changes a section is missing.
#
#   make test-release

# Backquotes in single quotes are Markdown code (and one Dockerfile ${...}).
# shellcheck disable=SC2016
set -euo pipefail

cd "$(dirname "$0")/../.."
script=$PWD/scripts/release.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
fail=0

check() { # description, command...
  local what=$1
  shift
  if "$@"; then echo "  ok   $what"; else echo "  FAIL $what"; fail=1; fi
}
has() { grep -qF -- "$2" "$1"; }      # file, fixed text
lacks() { ! grep -qF -- "$2" "$1"; }  # file, fixed text
fails() { ! "$@" >/dev/null 2>&1; }   # command...

export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
export RELEASE_REPO_URL=https://example.invalid/org/repo RELEASE_DATE=2030-01-02
unset GITHUB_REPOSITORY GITHUB_SERVER_URL

repo=$work/repo
mkdir -p "$repo"
cd "$repo"
git init -q -b main .
git config commit.gpgsign false
git config tag.gpgsign false

# --- the first release --------------------------------------------------------
mkdir -p migrations api/openapi api/proto/x docs/architecture/architecture-decisions deployments web
cat >go.mod <<'EOF'
module example.invalid/core

go 1.27.0

toolchain go1.27.5

require (
	github.com/a/one v1.0.0
	github.com/b/two v2.0.0 // indirect
)

require github.com/c/three v0.3.0
EOF
cat >api/openapi/openapi.yaml <<'EOF'
openapi: 3.2.1
paths:
  /healthz:
    get:
      summary: health
  /api/v1/things:
    get:
      summary: list
    delete:
      summary: drop all
components:
  schemas: {}
EOF
cat >.env.example <<'EOF'
# Settings
OLD_SETTING=1
# GONE_SETTING=2
EOF
cat >compose.yaml <<'EOF'
services:
  prometheus:
    image: prom/prometheus:v3.16.0
  api:
    image: ${ROUTEVPN_IMAGE:-routevpn-core:dev}
  nodegw:
    environment:
      NODEGW_MIN_AGENT_VERSION: ${NODEGW_MIN_AGENT_VERSION:-0.1.0}
EOF
printf 'services:\n  grafana:\n    image: "grafana/grafana:13.3.2"\n' >deployments/compose.production.yaml
printf 'ARG GO_VERSION=1.27.5\nFROM golang:${GO_VERSION}-alpine\n' >Dockerfile
printf 'syntax = "proto3";\n' >api/proto/x/agent.proto
printf -- '-- +goose Up\n' >migrations/00001_init.sql
printf '# ADR-0001: Old decision\n' >docs/architecture/architecture-decisions/0001-old.md
cat >web/package.json <<'EOF'
{
  "name": "routevpn-web",
  "private": true,
  "version": "0.1.0",
  "dependencies": {
    "react": "19.0.0",
    "zod": "4.0.0"
  },
  "devDependencies": {
    "eslint": "10.0.0"
  }
}
EOF
cat >web/package-lock.json <<'EOF'
{
  "name": "routevpn-web",
  "version": "0.1.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": {
    "": {
      "name": "routevpn-web",
      "version": "0.1.0",
      "dependencies": {
        "react": "19.0.0"
      }
    },
    "node_modules/react": {
      "version": "19.0.0"
    }
  }
}
EOF
cp "$OLDPWD/CHANGELOG.md" CHANGELOG.md
git add -A
git commit -qm "initial"
git tag v1.0.0

# merge_pr NUMBER BRANCH TITLE: a merge commit the way GitHub writes one.
merge_pr() {
  git merge -q --no-ff "$2" -m "Merge pull request #$1 from org/$2" -m "$3"
  git branch -q -D "$2"
}
on_branch() { git checkout -q -b "$1"; }

# A feature: a migration, an API operation, a setting, an ADR, the proto.
on_branch feat/widgets
printf -- '-- +goose Up\n' >migrations/00002_widgets.sql
sed -i 's#^components:#  /api/v1/widgets:\n    post:\n      summary: make\ncomponents:#' api/openapi/openapi.yaml
echo 'NEW_SETTING=on' >>.env.example
printf '# ADR-0002: Widgets\n' >docs/architecture/architecture-decisions/0002-widgets.md
echo '// widgets' >>api/proto/x/agent.proto
git add -A && git commit -qm "widgets"
git checkout -q main
merge_pr 11 feat/widgets "Widgets for everyone"

# A fix whose title has the prefix, and one that drops an operation and
# edits a shipped migration.
on_branch claude/fix-a
echo x >fix-a && git add -A && git commit -qm "fix a"
git checkout -q main
merge_pr 12 claude/fix-a "fix(api): the thing works"
on_branch other/cleanup
sed -i '/delete:/,+1d' api/openapi/openapi.yaml
echo '-- edited' >>migrations/00001_init.sql
sed -i '/GONE_SETTING/d' .env.example
git add -A && git commit -qm "cleanup"
git checkout -q main
merge_pr 13 other/cleanup "Tidy the API"

# Dependencies: a Dependabot branch and a "chore(deps)" title.
on_branch dependabot/docker/prom
sed -i 's#v3.16.0#v3.17.0#' compose.yaml
sed -i 's#13.3.2#13.4.0#' deployments/compose.production.yaml
git add -A && git commit -qm "bump prom"
git checkout -q main
merge_pr 14 dependabot/docker/prom "Bump prom/prometheus from v3.16.0 to v3.17.0"
on_branch chore/deps
sed -i 's#github.com/a/one v1.0.0#github.com/a/one v1.1.0#; s#github.com/b/two v2.0.0#github.com/b/two v2.1.0#' go.mod
sed -i 's#^toolchain go1.27.5#toolchain go1.27.6#' go.mod
sed -i 's#GO_VERSION=1.27.5#GO_VERSION=1.27.6#' Dockerfile
sed -i 's#"zod": "4.0.0"#"zod": "4.1.0"#; s#"eslint": "10.0.0"#"eslint": "10.1.0"#' web/package.json
sed -i 's#NODEGW_MIN_AGENT_VERSION:-0.1.0#NODEGW_MIN_AGENT_VERSION:-0.2.0#' compose.yaml
git add -A && git commit -qm "deps"
git checkout -q main
merge_pr 15 chore/deps "chore(deps): Go and web updates"

# Security, docs, a squash merge, a direct commit and a release PR.
on_branch security/tokens
echo s >sec && git add -A && git commit -qm "sec"
git checkout -q main
merge_pr 16 security/tokens "Tokens expire sooner"
echo d >doc && git add -A && git commit -qm "docs: explain widgets (#17)"
echo c >direct && git add -A && git commit -qm "Hand-made change on main"
direct=$(git rev-parse --short=7 HEAD)
on_branch release/v1.0.1
echo r >rel && git add -A && git commit -qm "release: v1.0.1"
git checkout -q main
merge_pr 18 release/v1.0.1 "release: v1.0.1"

# A later tag on another branch is not in main's history.
git checkout -q -b side v1.0.0
echo side >side && git add -A && git commit -qm side
git tag v1.5.0
git checkout -q main

echo "next"
check "patch after v1.5.0 (the highest tag anywhere)" [ "$("$script" next patch)" = v1.5.1 ]
check "minor" [ "$("$script" next minor)" = v1.6.0 ]
check "major" [ "$("$script" next major)" = v2.0.0 ]
check "an explicit X.Y.Z" [ "$("$script" next 1.7.0)" = v1.7.0 ]
check "an explicit vX.Y.Z" [ "$("$script" next v3.0.0)" = v3.0.0 ]
check "refuses an existing tag" fails "$script" next 1.5.0
check "refuses a lower version" fails "$script" next 1.2.0
check "refuses a malformed version" fails "$script" next 1.2
check "refuses a leading zero" fails "$script" next 1.02.0
check "refuses an unknown bump" fails "$script" next huge
check "refuses an unknown ref" fails "$script" next patch no-such-ref

echo "previous"
check "the newest tag before the version in main's history" [ "$("$script" previous v1.6.0 main)" = v1.0.0 ]
check "a tag on another branch counts in its history" [ "$("$script" previous v1.6.0 side)" = v1.5.0 ]
check "nothing before the first" [ -z "$("$script" previous v0.9.0 main)" ]

echo "notes"
"$script" notes v1.6.0 main >"$work/notes.md"
n=$work/notes.md
check "heading" [ "$(head -n1 "$n")" = "## v1.6.0 (2030-01-02)" ]
check "count without the release PR" has "$n" "Changes since v1.0.0: 8."
check "feature by branch" has "$n" "- Widgets for everyone ([#11](https://example.invalid/org/repo/pull/11))"
check "fix by title" has "$n" "- fix(api): the thing works ([#12](https://example.invalid/org/repo/pull/12))"
check "security by branch" has "$n" "- Tokens expire sooner ([#16]("
check "dependabot branch is a dependency" has "$n" "- Bump prom/prometheus from v3.16.0 to v3.17.0 ([#14]("
check "chore(deps) is a dependency" has "$n" "- chore(deps): Go and web updates ([#15]("
check "squash merge keeps its number" has "$n" "- docs: explain widgets ([#17](https://example.invalid/org/repo/pull/17))"
check "direct commit links the commit" has "$n" "- Hand-made change on main ([$direct](https://example.invalid/org/repo/commit/"
check "unknown branch is other" has "$n" "- Tidy the API ([#13]("
check "release PR left out" lacks "$n" "#18"
check "groups in order" [ "$(grep '^### ' "$n" | paste -sd'|' -)" = "### Features|### Fixes|### Security|### Dependencies|### Documentation|### Other|### Before upgrading|### Details" ]
check "new migration" has "$n" '  - `00002_widgets.sql`'
check "edited migration warned" has "$n" '  - `migrations/00001_init.sql`'
check "operation added" has "$n" '  - Added: `POST /api/v1/widgets`'
check "operation removed" has "$n" '  - **Removed** (breaks API v1 clients): `DELETE /api/v1/things`'
check "unchanged operation not listed" lacks "$n" 'GET /api/v1/things'
check "proto changed" has "$n" '**Agent protocol:** changed (`api/proto/x/agent.proto`).'
check "minimum Agent version" has "$n" '**Minimum Agent version:** 0.1.0 → 0.2.0'
check "new setting" has "$n" '  - New: `NEW_SETTING`'
check "setting gone (commented out before)" has "$n" '  - No longer in the example: `GONE_SETTING`'
check "new ADR with its title" has "$n" '- New: ADR-0002: Widgets ('
check "compose image" has "$n" '- `prom/prometheus` v3.16.0 → v3.17.0'
check "quoted compose image" has "$n" '- `grafana/grafana` 13.3.2 → 13.4.0'
check "variable image left out" lacks "$n" 'ROUTEVPN_IMAGE'
check "toolchain" has "$n" '- `go.mod`: go/toolchain 1.27.0 go1.27.5 → 1.27.0 go1.27.6'
check "Dockerfile argument" has "$n" '- `Dockerfile:GO_VERSION` 1.27.5 → 1.27.6'
check "direct Go module" has "$n" '- `github.com/a/one` v1.0.0 → v1.1.0'
check "indirect Go module left out" lacks "$n" 'github.com/b/two'
check "npm dependency" has "$n" '- `zod` 4.0.0 → 4.1.0'
check "npm dev dependency" has "$n" '- `eslint` 10.0.0 → 10.1.0'
check "unchanged package left out" lacks "$n" '`react`'
check "compare link" has "$n" "**Full changelog:** https://example.invalid/org/repo/compare/v1.0.0...v1.6.0"

"$script" notes v1.0.0 v1.0.0 >"$work/first.md"
check "the first release" has "$work/first.md" "The first release: 1 changes."
check "the first release links the history" has "$work/first.md" "**Full history:** https://example.invalid/org/repo/commits/v1.0.0"
"$script" notes v1.0.1 v1.0.0 >"$work/quiet.md"
check "quiet release: no migrations" has "$work/quiet.md" "- **Database migrations:** none."
check "quiet release: API unchanged" has "$work/quiet.md" "- **REST API:** unchanged."
check "quiet release: no details" lacks "$work/quiet.md" "### Details"

echo "prepare"
git checkout -q -b release/v1.6.0
"$script" prepare v1.6.0 "$n"
check "package.json version" [ "$(sed -n 's/^  "version": "\(.*\)",$/\1/p' web/package.json)" = 1.6.0 ]
check "lockfile: both root versions" [ "$(grep -c '"version": "1.6.0"' web/package-lock.json)" = 2 ]
check "lockfile: dependency versions untouched" has web/package-lock.json '"version": "19.0.0"'
check "CHANGELOG has the section under the marker" \
  [ "$(grep -A2 -F '<!-- New releases go below this line' CHANGELOG.md | tail -n1)" = "## v1.6.0 (2030-01-02)" ]
check "refuses the same version twice" fails "$script" prepare v1.6.0 "$n"
check "refuses notes of another version" fails "$script" prepare v1.7.0 "$n"

echo "section and missing"
"$script" section v1.6.0 >"$work/section.md"
check "section is the notes without the heading" diff -q <(tail -n +3 "$n") "$work/section.md"
check "no section for an unknown version" fails "$script" section v9.9.9
check "nothing missing" [ -z "$("$script" missing "$n" "$work/section.md")" ]
grep -v -e '#12' -e "$direct" "$work/section.md" >"$work/edited.md"
"$script" missing "$n" "$work/edited.md" >"$work/missing.txt"
check "a dropped pull request is missing" has "$work/missing.txt" "- fix(api): the thing works ([#12]("
check "a dropped commit is missing" has "$work/missing.txt" "- Hand-made change on main ([$direct]("
check "only those two" [ "$(grep -c . "$work/missing.txt")" = 2 ]

echo "pr-workflows"
wf=$work/workflows
mkdir -p "$wf"
printf 'name: a\non:\n  push:\n    branches: [main]\n  pull_request:\n  workflow_dispatch:\njobs: {}\n' >"$wf/block.yml"
printf 'name: b\non: [push, pull_request, workflow_dispatch]\njobs: {}\n' >"$wf/inline.yaml"
printf 'name: c\non:\n  pull_request:\n    types: [closed]\njobs: {}\n' >"$wf/pr-only.yml"
printf 'name: d\non:\n  workflow_dispatch:\n    inputs:\n      pull_request:\n        type: string\njobs: {}\n' >"$wf/dispatch-only.yml"
printf 'name: e\non:\n  pull_request_target:\n  workflow_dispatch:\njobs: {}\n' >"$wf/target.yml"
printf 'name: f\non: push\njobs:\n  pull_request:\n    runs-on: x\n' >"$wf/scalar.yml"
printf 'name: g\n# on:\n#   pull_request:\non:\n  # pull_request: (comment)\n  workflow_dispatch:\n  pull_request:\njobs: {}\n' >"$wf/comments.yml"
"$script" pr-workflows "$wf" >"$work/pr-workflows.txt"
check "pull_request and workflow_dispatch, block, inline list and comments" \
  [ "$(paste -sd' ' "$work/pr-workflows.txt")" = "block.yml comments.yml inline.yaml" ]
check "refuses a missing directory" fails "$script" pr-workflows "$work/none"

if [ "$fail" = 0 ]; then echo "release: all checks passed"; else echo "release: FAILED"; exit 1; fi
