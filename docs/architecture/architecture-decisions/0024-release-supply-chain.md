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
  only, in a job-local Docker configuration that is removed afterwards.
- **Pinned Actions.** Every workflow pins its Actions to commit SHAs (with
  the tag in a comment). Dependabot (`github-actions`) proposes updates.
- **Deploying.** A deployment verifies the image with `gh attestation
  verify` and pins it **by digest** (`ROUTEVPN_IMAGE=…@sha256:…`). The
  deploy itself (`migrate`, then `compose up`) stays manual and documented
  ([deployment.md](../../operations/deployment.md)): there is no deploy
  target to automate against yet.

## Consequences

- **What runs is what was scanned.** The digest ties production to the
  scanned image, and the attestations tie the image to a commit and a
  workflow run.
- **Not yet exercised.** The release workflow has passed actionlint, but
  has not run from this environment: it needs a tag push on GitHub.

## Alternatives considered

- **cosign with a long-lived key.** Rejected: a key to protect and rotate;
  keyless GitHub attestations need none.
- **An SSH deploy job.** Rejected for now: it needs a host and secrets that
  do not exist yet, and could not be tested.
