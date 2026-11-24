# RouteVPN Core

RouteVPN Core is the control plane for the RouteVPN service. It manages users,
subscriptions, devices and AmneziaWG peers across a fleet of VPN nodes. Each
node runs a RouteVPN Agent, which the Core talks to over gRPC with mTLS.

**Status:** Phase 1 (project foundation) is done. Business features are being added phase by phase.

All documentation lives in [`docs/`](docs/README.md). Start with
[docs/README.md](docs/README.md), then
[docs/development/development-setup.md](docs/development/development-setup.md).
