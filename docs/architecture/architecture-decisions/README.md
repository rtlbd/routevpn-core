# Architecture Decision Records

ADRs record significant decisions, the context behind them, and what they
cost us. They are immutable once accepted. A changed decision gets a new
ADR that supersedes the old one, and the old one is marked *Superseded by
ADR-NNNN*.

| ADR | Title | Status |
|---|---|---|
| [0001](0001-modular-monolith-with-separate-worker.md) | Modular monolith with a separate worker process | Accepted |
| [0002](0002-go-toolchain-and-core-dependencies.md) | Go 1.27 toolchain and core dependencies | Accepted |
| [0003](0003-postgresql-job-queue.md) | PostgreSQL-backed durable job queue | Accepted |
| [0004](0004-migrations-with-goose-and-separate-migrate-binary.md) | Migrations with goose and a separate migrate binary | Accepted |
| [0005](0005-configuration-via-environment-and-secret-files.md) | Configuration via environment variables and secret files | Accepted |
| [0006](0006-vpn-engine-abstraction-and-3x-ui.md) | VPN engine abstraction; 3x-ui behind the Agent | Accepted (3x-ui v3.10.0 verified 2026-11-27, with listed gaps; amended for v3.12.0 2026-12-06 and for the AmneziaWG 3.1 fields 2026-12-12) |
| [0007](0007-client-generated-keys.md) | Client-generated WireGuard/AWG keys | Superseded in part by 0034 |
| [0008](0008-health-readiness-and-ops-listener.md) | Health, readiness and a separate ops listener | Accepted |
| [0009](0009-repository-structure.md) | Repository structure deviations | Accepted |
| [0010](0010-api-envelope-and-error-model.md) | REST response envelope and error model | Accepted |
| [0011](0011-per-request-session-validation.md) | Validate the session on every request | Accepted |
| [0012](0012-enumeration-safe-flows-and-worker-generated-tokens.md) | Enumeration-safe account flows and worker-generated e-mail tokens | Accepted |
| [0013](0013-hash-chained-append-only-audit-log.md) | Hash-chained, append-only audit log in PostgreSQL | Accepted |
| [0014](0014-identity-dependencies.md) | Identity dependencies | Accepted |
| [0015](0015-idempotency-key-store.md) | Idempotency-Key store in PostgreSQL | Accepted |
| [0016](0016-entitlement-snapshots-expiry-and-revocation-outbox.md) | Entitlement snapshots, scheduled expiry and the revocation outbox | Accepted |
| [0017](0017-node-gateway-and-node-pki.md) | A separate node gateway and a private PKI for node identity | Accepted |
| [0018](0018-agent-protocol-tooling.md) | Agent protocol tooling: protobuf, buf and committed generated code | Accepted |
| [0019](0019-agent-command-mailbox.md) | Agent commands through a PostgreSQL mailbox | Accepted |
| [0020](0020-payment-provider-interface-and-ledgers.md) | Payment provider interface, server-side confirmation and append-only ledgers | Accepted |
| [0021](0021-reset-safe-usage-accounting.md) | Reset-safe usage accounting from cumulative counters | Accepted |
| [0022](0022-least-privilege-database-roles.md) | Least-privilege database roles | Accepted |
| [0023](0023-data-retention.md) | Data retention by periodic, batched pruning | Accepted |
| [0024](0024-release-supply-chain.md) | Release images with attested provenance, deployed by digest | Accepted |
| [0025](0025-multi-engine-nodes-ipv6-and-tiers.md) | Several engines per node, dual-stack tunnel addresses and node tiers | Accepted |
| [0026](0026-native-postgresql-pitr.md) | Point-in-time recovery with PostgreSQL's own tools | Accepted |
| [0027](0027-ha-compose-topology.md) | An HA topology for compose: a manually promoted standby, Sentinel and replicated services | Accepted |
| [0028](0028-peers-outlive-disconnect.md) | Peers outlive a disconnect; idle peers are swept and the Agent batches peer changes | Accepted |
| [0029](0029-web-dashboard-and-cookie-token-transport.md) | A web dashboard served from the same origin, with the refresh token in a cookie | Accepted |
| [0030](0030-one-command-node-setup.md) | One-command node setup, with a Core-chosen /16 and a real-connection probe before enabling | Accepted; probe of live nodes superseded by 0039; amended 2026-12-21 (fleet setups, 0048 decision 55) |
| [0031](0031-scratch-cards-and-email-sign-in-codes.md) | Scratch cards bound to one device, and e-mail sign-in codes | Accepted (amended by 0032 and 0041, and on 2026-12-18: card sign-in on the web, the plan's device limit) |
| [0032](0032-card-manager-replaces-vouchers.md) | Scratch cards replace vouchers; the card manager | Accepted (amended by 0041) |
| [0033](0033-openapi-3-2.md) | The API contract is written in OpenAPI 3.2.1 | Accepted |
| [0034](0034-core-held-device-keys.md) | The Core can generate and keep device keys | Accepted |
| [0035](0035-core-managed-engine-settings.md) | The Core manages VPN engine settings and server keys | Accepted |
| [0036](0036-cloudflare-edge.md) | The site and the API are served only through Cloudflare | Accepted |
| [0037](0037-ci-deploy-over-ssh.md) | A release deploys the Core to production over SSH | Accepted |
| [0038](0038-app-info-for-mobile-apps.md) | The links and texts the mobile apps show are stored in the Core | Accepted |
| [0039](0039-permanent-probe-peer.md) | The connection probe keeps its own peer on the node, so enabled nodes are probed routinely | Accepted |
| [0040](0040-location-and-health-aware-auto.md) | "Auto" places a device on a nearby, healthy node | Proposed; §2 (location never stored) superseded in part by 0049 |
| [0041](0041-administrators-control-each-card.md) | Administrators see each card's number, suspend one card, and a superadmin's batches need no second approver | Accepted |
| [0042](0042-backups-from-the-dashboard.md) | Backups and restores from the dashboard, carried out by a runner on the database host | Accepted |
| [0043](0043-passkeys.md) | Passkeys for every account, and a passkey session counts as two-factor | Accepted |
| [0044](0044-system-page.md) | A System page for the Core server, its processes and versions, sampled by the Core itself | Accepted |
| [0045](0045-create-accounts-with-password.md) | Staff and resellers create accounts with a password, and can sell a plan at once | Accepted |
| [0046](0046-reseller-onboarding.md) | One-step reseller creation, every active plan, and optional 2FA for resellers | Accepted |
| [0047](0047-application-metrics-without-grafana.md) | The System page shows the application's metrics from Prometheus, and Grafana is optional | Accepted |
| [0048](0048-instant-connect-fleet-wide-peers.md) | Instant Connect: node revision sync, fleet-wide peers and local switching | Accepted |
| [0049](0049-client-ip-and-location-records.md) | Recording where a customer signs in and connects from (supersedes 0040 §2 in part) | Accepted |
| [0050](0050-login-screen-notice-and-banner.md) | A notice and a banner on the apps' login screen | Accepted |
| [0051](0051-main-screen-banner.md) | A banner on the apps' main screen | Accepted |
| [0052](0052-reseller-api-keys.md) | API keys for resellers, with spending limits | Accepted |
| [0053](0053-faq-privacy-and-terms-pages.md) | The FAQ, privacy policy and terms are stored in the Core | Accepted |
| [0054](0054-customer-wallet.md) | Prepaid wallets for customers | Accepted |
| [0055](0055-automatic-renewal.md) | Automatic renewal from the wallet | Accepted (extended by 0056) |
| [0056](0056-plan-changes.md) | Changing the plan of a current subscription | Accepted |
| [0057](0057-charge-once.md) | A lost answer never charges twice | Accepted (amends 0015, extends 0052) |
| [0058](0058-vpn-connection-origin.md) | Where a VPN connection comes from | Accepted (extends 0049) |

New ADRs: copy [template.md](template.md) and take the next number.
