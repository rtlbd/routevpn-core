# ADR-0024: Release images with attested provenance, deployed by digest

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Production should run exactly the image that CI built and scanned, and an
operator should be able to prove where an image came from. Production
hosts must not build images.

## Decision

- **Release workflow.** A `vX.Y.Z` tag on `main` runs
  `.github/workflows/release.yml`, which:
  - builds the image;
  - checks that it runs as non-root;
  - fails on fixable HIGH or CRITICAL Trivy findings;
  - generates an SPDX SBOM;
  - pushes to `ghcr.io/<owner>/<repo>:<tag>`;
  - attaches **Sigstore-signed build provenance and SBOM attestations**
    (`actions/attest-build-provenance`, `actions/attest-sbom`).
- **The token.** Only the workflow's `GITHUB_TOKEN` is used, with
  `packages: write`, `attestations: write` and `id-token: write` on that job
  only, in a job-local Docker configuration (`DOCKER_CONFIG`, also used by
  the attest actions to push) that is removed afterwards.
- **An isolated runner.** The job runs on `RELEASE_RUNS_ON`, by default
  `["ubuntu-latest"]`: a fresh GitHub-hosted VM per run.
  - It must never share runners or a Docker daemon with pull-request jobs.
    Code from a pull request could then re-tag the image between the scan
    and the push, or read the job's token (Phase 7 review).
  - The push step also checks that the tag still points to the image ID
    that was built and scanned.
- **Pinned images.** Trivy, ZAP and k6 are pinned by digest as well as by
  tag. The compose service images are pinned by tag only (see known
  limitations).
- **Pinned Actions.** Every workflow pins its Actions to commit SHAs (with
  the tag in a comment). Dependabot (`github-actions`) proposes updates.
- **Deploying.** A deployment verifies the image with `gh attestation
  verify` and pins it **by digest** (`ROUTEVPN_IMAGE=…@sha256:…`). The
  deploy itself (`migrate`, then `compose up`) stays manual and documented
  ([deployment.md](../../operations/deployment.md)): there is no deploy
  target to automate against yet.

## Amendment (2026-12-01): release runner

To avoid GitHub-hosted minutes, the owner decided that the release job runs
on the self-hosted `rtlbd/gh-runners` pool like every other job:
`RELEASE_RUNS_ON`, then `RUNS_ON`, then `["self-hosted","docker-runner"]`.

- This replaces "an isolated runner" above: the job now shares runners with
  pull-request jobs.
- Still holding: the runners are ephemeral (one job per runner, so no
  pull-request job runs beside the release or reads its token), and the push
  checks that the tag still points to the scanned image ID.
- Accepted risk: each runner's Docker daemon keeps images and build cache,
  and the runners share a tool cache, between jobs. A pull request could
  leave a poisoned base image or tool that a later release builds with.
- Reverting: set `RELEASE_RUNS_ON` to `["ubuntu-latest"]`, or to a dedicated
  runner that never runs pull-request jobs.

## Amendment (2026-12-13): GitHub-hosted runners by default

Before making the repositories public, the owner decided that every job,
the release and deploy jobs included, runs on GitHub-hosted runners by
default: `["ubuntu-latest"]` after `RUNS_ON` (and, for the release,
`RELEASE_RUNS_ON`; for the deploy, `DEPLOY_RUNS_ON`).

- This restores "an isolated runner" above and ends the accepted risk of the
  2026-12-01 amendment: each job gets a fresh VM, so no pull request can
  leave anything behind for a release.
- In a public repository anyone may open a pull request, and its jobs would
  run on self-hosted machines if a variable pointed there
  ([branch-protection.md](../../development/branch-protection.md#self-hosted-runners-and-forks)).
- Cost: GitHub-hosted minutes are billed while a repository is private and
  free once it is public.
- The deploy job's address now changes from run to run (ADR-0037).

## Consequences

- **What runs is what was scanned.** The digest ties production to the
  scanned image, and the attestations tie the image to a commit and a
  workflow run.
- **Attestations depend on the GitHub plan.** For private repositories,
  GitHub offers artifact attestations only on some plans. The first real
  release (`v0.0.2`) built, scanned and pushed the image, then failed at
  "Attest build provenance" ("Feature not available for the rtlbd
  organization"). The attest steps therefore run only when the repository
  variable `ATTESTATIONS` is `true`. Without them, the image is still the
  scanned one pinned by digest, but nothing signed ties it to a commit and a
  run; the SBOM is kept as an artifact of the release run. Turning them on
  again is that variable, once the plan allows it or the repository is
  public.
- **Repository settings to make.** Protect `v*` tags with a ruleset (only
  maintainers may create them), so that a release always means a reviewed
  commit on `main`.

## Alternatives considered

- **cosign with a long-lived key.** Rejected: a key to protect and rotate;
  keyless GitHub attestations need none.
- **An SSH deploy job.** Rejected for now: it needs a host and secrets that
  do not exist yet, and could not be tested.

## Amendment (2026-12-07): the edge image

Since the web dashboard (ADR-0029), a release has two images: the Core and
the edge (`ghcr.io/<owner>/<repo>-web`, nginx with the dashboard built from
`web/`). The same job builds both, checks each, scans both with the Trivy
gate and generates an SBOM for each before pushing either, so a finding in
one publishes neither. Each gets its own provenance and SBOM attestation,
and the run summary gives both digests. Production pins both:
`ROUTEVPN_IMAGE` and `ROUTEVPN_WEB_IMAGE`.

## Amendment (2026-12-17): prepared releases

Until now a person wrote each release by hand on the Releases page, and the
notes were GitHub's list of pull requests. Two workflows now prepare it:

- **prepare-release** (run by hand on `main`) chooses the next version,
  writes the notes with `scripts/release.sh` and opens the pull request
  `release/vX.Y.Z`. That pull request sets the version in
  `web/package.json` and `web/package-lock.json` and adds the notes to
  `CHANGELOG.md`.
- **release-draft** (on the merge of such a pull request) creates the draft
  release on the merge commit with those notes.

The trust model of the release itself does not change. The tag is created
only when a person publishes the draft, and the tag still runs
`release.yml`, which checks that the tag is on `main`. The workflows add no
permission to `release.yml`.

- prepare-release writes only its own `release/` branch, using
  `--force-with-lease` against the commit it read. Its pull request goes
  through the same checks and review as any other.
- release-draft runs only for a merged pull request from this repository's
  `release/vX.Y.Z` branch. It checks the version pattern, the
  `web/package.json` version and that the tag does not exist yet, and it
  never changes a published release.
- *(Superseded by the amendment of 2026-12-18 below.)* To start the checks
  on its pull request, prepare-release needs a token that is not
  `GITHUB_TOKEN`: a GitHub App's (preferred: scoped to this
  repository, one hour) or a fine-grained personal access token. Both are
  limited to Contents and Pull requests. Without either, it falls back to
  `GITHUB_TOKEN` and warns that a person must reopen the pull request.
- *(Superseded, 2026-12-18.)* The App token comes from
  `actions/create-github-app-token`, pinned to a commit like every other
  action.

Details and the repository settings:
[deployment.md](../../operations/deployment.md#preparing-a-release).

## Amendment (2026-12-18): release checks without a token

The App token and the personal access token are dropped, and so is
`actions/create-github-app-token`. prepare-release uses only
`GITHUB_TOKEN`, as routevpn-android's release workflow does. Its pull
request starts no workflow by itself, so the job, with `actions: write`,
starts every workflow that runs on pull requests and can be started by
hand (`scripts/release.sh pr-workflows`) on the release branch. A
`workflow_dispatch` made with `GITHUB_TOKEN` is the documented exception to
"events made with `GITHUB_TOKEN` start no workflow". The check runs land on
the branch's head commit under the same names, so the required checks
report as for any pull request.

- No secret is stored for releases; there is no long-lived token to steal
  or renew.
- `actions: write` lets the manually started job on `main` start
  workflows. It starts only the pull-request workflows, on the release
  branch it just pushed. Those workflows hold no secret (branch protection:
  "Never give pull-request jobs secrets").
- Opening a pull request with `GITHUB_TOKEN` needs "Allow GitHub Actions to
  create and approve pull requests" (repository or organization).
