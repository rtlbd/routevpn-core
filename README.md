# RouteVPN Core

RouteVPN Core is the control plane for the RouteVPN service. It manages users,
subscriptions, devices and AmneziaWG peers across a fleet of VPN nodes. Each
node runs a RouteVPN Agent, which dials out to the Core's node gateway over
gRPC with mTLS.

**Status:** Phases 1–8 are implemented in the Core. Production readiness is
not claimed ([known limitations](docs/roadmap/known-limitations.md)).

| Phase | What it added |
|---|---|
| 1 | Foundation: configuration, logging, HTTP stack, PostgreSQL, Valkey, job queue |
| 2 | Identity: authentication, users, RBAC, audit log |
| 3 | Plans, subscriptions, devices with client-generated public keys, Idempotency-Key |
| 4 | Node inventory, enrolment and mutual-TLS node identity through a separate gRPC node gateway, heartbeats and health |
| 5 | VPN connections: IP address management, scheduling, asynchronous peer provisioning over the Agent's command stream, reconciliation, client configurations (complete files for Core-held device keys, ADR-0034), sessions from handshakes |
| 6 | Business: invoices and an append-only money ledger, a payment provider interface with manual payments (**no real payment provider yet**), scratch cards with a card manager (ADR-0031, ADR-0032), prepaid reseller wallets, reset-safe usage accounting with bandwidth limits, e-mail notifications |
| 7 | Hardening: least-privilege database roles, data retention, audit chain verification, dashboards, load tests, backup and restore, a release workflow |
| 8 | Several engines per node, dual-stack IPv4/IPv6 tunnel addresses, node tiers, point-in-time recovery, an optional high-availability compose overlay drilled on one host |

- **Dashboard:** customers, resellers and staff, in Bangla and English, for
  phones and desktops, in [`web/`](web/README.md), served by the edge Nginx on
  the API's origin ([ADR-0029](docs/architecture/architecture-decisions/0029-web-dashboard-and-cookie-token-transport.md)).
- **Not in this repository:** the RouteVPN Agent and its 3x-ui adapter.
- **Next:** [docs/roadmap](docs/roadmap/implementation-plan.md) and the
  backlog in [TODO.md](TODO.md).

All documentation lives in [`docs/`](docs/README.md). Start with
[docs/README.md](docs/README.md), then
[docs/development/development-setup.md](docs/development/development-setup.md).
To contribute, read [CONTRIBUTING.md](CONTRIBUTING.md) and
[CODE_REVIEW.md](CODE_REVIEW.md).
