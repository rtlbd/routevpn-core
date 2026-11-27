# ADR-0018: Agent protocol tooling — protobuf, buf and committed generated code

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

The Core and the RouteVPN Agent (a separate program on every VPN node) need
a versioned, strongly typed contract with code generation for Go, and a way
to stop accidental breaking changes. CI runners have no `protoc` installed,
and network access during builds is restricted.

## Decision

- **Contract:** `api/proto/routevpn/agent/v1/agent.proto`, package
  `routevpn.agent.v1`, served with gRPC (`google.golang.org/grpc` v1.85.0,
  `google.golang.org/protobuf` v1.36.12).
- **Tooling:** `buf` v1.75.0 (run with `go run`, pinned in the Makefile)
  lints with the `STANDARD` rules and compiles the schema itself, so no
  `protoc` binary is needed. Code generation uses local plugins run from Go
  modules: `protoc-gen-go` at the version in `go.mod` and
  `protoc-gen-go-grpc` v1.6.2. No remote (BSR) plugins.
- **Generated code is committed** under `api/gen/go` (importable by the
  Agent's repository; outside `internal/`). `make proto` regenerates it and
  `make proto-check` (CI lint workflow) fails when it is stale or the schema
  is not lint-clean.
- **Compatibility:** only additive changes within `v1`; field numbers are
  never reused. `buf breaking` against the previous release is added once a
  release exists to compare against (the first release of the contract is
  this phase).

## Consequences

- Builds need no code generation step; reviewers see generated diffs.
- Generated files must never be edited by hand (they say so).
- The streaming `Connect` method and the peer commands are added in Phase 5
  as additive changes.

## Alternatives considered

- **Generate at build time:** requires the tools on every build host and in
  the Docker build; rejected.
- **`protoc` with plugins:** another binary to pin and install on runners;
  `buf` compiles the schema without it.
- **JSON over HTTPS instead of gRPC:** no schema evolution rules, no
  streaming for Phase 5 commands; rejected.
