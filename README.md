# RouteVPN Core

RouteVPN Core is the control plane for the RouteVPN service. It manages users,
subscriptions, devices and AmneziaWG peers across a fleet of VPN nodes. Each
node runs a RouteVPN Agent, which the Core talks to over gRPC with mTLS.

**Status:** Phase 1 (foundation), Phase 2 (identity: authentication, users, RBAC, audit log) Phase 3 (plans, subscriptions, devices with client-generated public keys, Idempotency-Key) and Phase 4 (VPN node inventory, enrolment and mutual-TLS node identity through a separate gRPC node gateway, heartbeats and health) are implemented. Further business features are added phase by phase; see [docs/roadmap](docs/roadmap/implementation-plan.md). Production readiness is not claimed.

All documentation lives in [`docs/`](docs/README.md). Start with
[docs/README.md](docs/README.md), then
[docs/development/development-setup.md](docs/development/development-setup.md).
