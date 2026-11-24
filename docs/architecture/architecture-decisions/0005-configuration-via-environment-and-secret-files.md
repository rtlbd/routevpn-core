# ADR-0005: Configuration via environment variables and secret files

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

The processes run in containers on self-hosted infrastructure. Secrets must
not be baked into images or committed. Misconfiguration should fail fast and
be easy to understand.

## Decision

- All configuration comes from environment variables (12-factor). The
  complete reference is [operations/configuration.md](../../operations/configuration.md).
- Every secret variable `X` may instead be given as `X_FILE` (a path, for
  Docker or orchestrator secrets). Setting both is an error.
- Secret values are held in `config.Secret`, whose `String`, `GoString`,
  `MarshalText` and `LogValue` methods all print `[REDACTED]`.
- `config.Load` validates types, ranges and cross-field rules, and reports
  **all** errors at once. It never echoes secret values. The process exits
  with code 2 on invalid configuration.
- Each binary loads only the sections it needs (`ComponentAPI`,
  `ComponentWorker`, `ComponentMigrate`).
- Production rules: Valkey password required, `sslmode=disable` rejected
  unless `DATABASE_ALLOW_INSECURE=true`, CORS origins must be explicit
  `https` origins.

## Consequences

- No config files to template or ship. The same image runs in every
  environment.
- The configuration loader is a small in-house package with no
  dependencies, covered by tests.

## Alternatives considered

- **viper / koanf:** more features than we need, and more implicit behaviour.
- **Config files:** extra deploy artefacts, and secrets end up in files on disk.
