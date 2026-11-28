# RouteVPN Core

RouteVPN Core is the control plane for the RouteVPN service. It manages users,
subscriptions, devices and AmneziaWG peers across a fleet of VPN nodes. Each
node runs a RouteVPN Agent, which the Core talks to over gRPC with mTLS.

**Status:** Phase 1 (foundation), Phase 2 (identity: authentication, users, RBAC, audit log) Phase 3 (plans, subscriptions, devices with client-generated public keys, Idempotency-Key) Phase 4 (VPN node inventory, enrolment and mutual-TLS node identity through a separate gRPC node gateway, heartbeats and health) Phase 5 (VPN connections: IP address management, node scheduling, asynchronous peer provisioning over the Agent's command stream, reconciliation, client configurations without private keys, sessions from handshake telemetry) Phase 6 (business: invoices and an append-only money ledger, a payment provider interface with server-side confirmation and manual payments (**no real payment provider is integrated yet**), vouchers, prepaid reseller wallets, reset-safe usage accounting with bandwidth limits, e-mail notifications) Phase 7 (hardening: least-privilege database roles, data retention, audit chain verification, dashboards, load tests, backup and restore scripts, a release workflow) and Phase 8 (several engines per node, dual-stack IPv4/IPv6 tunnel addresses and node tiers; point-in-time recovery with continuous WAL archiving; an optional high-availability compose overlay with a PostgreSQL standby, Valkey Sentinel and replicated services, drilled on one host) are implemented in the Core. The RouteVPN Agent and its 3x-ui adapter are a separate program, not in this repository. Further business features are added phase by phase; see [docs/roadmap](docs/roadmap/implementation-plan.md). Production readiness is not claimed.

All documentation lives in [`docs/`](docs/README.md). Start with
[docs/README.md](docs/README.md), then
[docs/development/development-setup.md](docs/development/development-setup.md).
