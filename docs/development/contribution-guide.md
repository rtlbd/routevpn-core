# Contribution Guide

The repository-wide rules are in [CONTRIBUTING.md](../../CONTRIBUTING.md)
(workflow, branches, commits, pull requests, merging) and
[CODE_REVIEW.md](../../CODE_REVIEW.md) (review standards). This page is the
short version for a change to the Core.

1. Read [system-architecture.md](../architecture/system-architecture.md),
   [coding-standards.md](coding-standards.md) and the doc for the module you
   are changing.
2. Set up with [development-setup.md](development-setup.md).
3. For significant design changes, open an ADR first (status *Proposed*)
   using [the template](../architecture/architecture-decisions/template.md).
4. Implement with tests. Run before pushing:

   ```bash
   make fmt-check vet staticcheck test-integration
   make compose-config test-edge   # if compose or nginx files changed
   make test-deploy                # if the deploy scripts or compose files changed
   make e2e                     # if HTTP behaviour changed (stack running)
   ```

5. Update documentation in the same PR: module doc, configuration
   reference, schema reference and migration log, OpenAPI plus endpoint
   reference, threat model if a trust boundary changed.
6. Fill in the PR description from the template
   (`.github/pull_request_template.md`): what, why, how it was tested
   (commands and results), security, migrations, API compatibility,
   deployment and rollback.
7. Work through the [security checklist](../security/security-checklist.md).

A PR is not done until CI is green and its documentation is accurate.
