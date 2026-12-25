# Changelog

Every release of RouteVPN Core, newest first. Each section is written by
the prepare-release workflow (`scripts/release.sh notes`) in the release
pull request, where it can be edited before the merge; the merge turns it
into the release's draft
([deployment.md](docs/operations/deployment.md#preparing-a-release)).
Releases up to v0.2.4 are described only on the repository's Releases page.

<!-- New releases go below this line (scripts/release.sh prepare). -->

## v0.3.7 (2026-12-25)

Changes since v0.3.6: 2.

### Features

- feat(reseller): all customers, their terms and monthly figures ([#151](https://github.com/rtlbd/routevpn-core/pull/151))
- feat(sessions): show where a VPN connection comes from ([#152](https://github.com/rtlbd/routevpn-core/pull/152))

### Before upgrading

- **Database migrations** (3), applied by `make up` and the CI deploy before the services start:
  - `00080_reseller_ledger_time_idx.sql`
  - `00081_vpn_session_origin.sql`
  - `00082_vpn_session_origin_validate.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/resellers/{resellerID}/business`
  - Added: `GET /api/v1/reseller/business`
- **Agent protocol:** changed (`api/proto/routevpn/agent/v1/agent.proto`).
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- New: ADR-0058: Where a VPN connection comes from (`docs/architecture/architecture-decisions/0058-vpn-connection-origin.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.6...v0.3.7

## v0.3.6 (2026-12-25)

Changes since v0.3.5: 9.

### Features

- feat(web): small printed cards, single cards and a tidier card manager ([#141](https://github.com/rtlbd/routevpn-core/pull/141))
- feat(reseller): API keys with spending limits ([#142](https://github.com/rtlbd/routevpn-core/pull/142))
- feat(web): reseller API page with keys and docs, and a request limit per key ([#143](https://github.com/rtlbd/routevpn-core/pull/143))
- feat(app): FAQ, privacy policy and terms written in the dashboard ([#144](https://github.com/rtlbd/routevpn-core/pull/144))
- feat(wallet): prepaid customer wallets ([#145](https://github.com/rtlbd/routevpn-core/pull/145))
- feat(wallet): automatic renewal from the wallet ([#147](https://github.com/rtlbd/routevpn-core/pull/147))
- feat(wallet): customers can change their plan ([#148](https://github.com/rtlbd/routevpn-core/pull/148))

### Fixes

- fix(web): wait and read again when the edge limits an IP address ([#146](https://github.com/rtlbd/routevpn-core/pull/146))
- fix(billing): a lost answer never charges twice ([#149](https://github.com/rtlbd/routevpn-core/pull/149))

### Before upgrading

- **Database migrations** (7), applied by `make up` and the CI deploy before the services start:
  - `00073_reseller_api_keys.sql`
  - `00074_reseller_api_keys_validate.sql`
  - `00075_app_pages.sql`
  - `00076_customer_wallets.sql`
  - `00077_wallet_auto_renewals.sql`
  - `00078_plan_changes.sql`
  - `00079_idempotency_applied.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `DELETE /api/v1/wallet/plan-changes`
  - Added: `GET /api/v1/admin/app-pages`
  - Added: `GET /api/v1/admin/resellers/{resellerID}/api`
  - Added: `GET /api/v1/admin/users/{userID}/wallet`
  - Added: `GET /api/v1/admin/users/{userID}/wallet/auto-renew`
  - Added: `GET /api/v1/admin/users/{userID}/wallet/transactions`
  - Added: `GET /api/v1/admin/wallet/settings`
  - Added: `GET /api/v1/admin/wallet/summary`
  - Added: `GET /api/v1/admin/wallet/topups`
  - Added: `GET /api/v1/app/pages/{page}`
  - Added: `GET /api/v1/reseller/api-keys`
  - Added: `GET /api/v1/wallet`
  - Added: `GET /api/v1/wallet/auto-renew`
  - Added: `GET /api/v1/wallet/plan-changes`
  - Added: `GET /api/v1/wallet/topups`
  - Added: `GET /api/v1/wallet/transactions`
  - Added: `POST /api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke`
  - Added: `POST /api/v1/admin/users/{userID}/wallet/adjust`
  - Added: `POST /api/v1/admin/users/{userID}/wallet/topups`
  - Added: `POST /api/v1/admin/wallet/topups/{topupID}/approve`
  - Added: `POST /api/v1/admin/wallet/topups/{topupID}/reject`
  - Added: `POST /api/v1/reseller/api-keys`
  - Added: `POST /api/v1/reseller/api-keys/{keyID}/revoke`
  - Added: `POST /api/v1/wallet/plan-changes`
  - Added: `POST /api/v1/wallet/purchases`
  - Added: `POST /api/v1/wallet/topups`
  - Added: `POST /api/v1/wallet/topups/{topupID}/cancel`
  - Added: `PUT /api/v1/admin/app-pages/{page}`
  - Added: `PUT /api/v1/admin/resellers/{resellerID}/api`
  - Added: `PUT /api/v1/admin/wallet/settings`
  - Added: `PUT /api/v1/wallet/auto-renew`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- Changed: ADR-0015: Idempotency-Key store in PostgreSQL (`docs/architecture/architecture-decisions/0015-idempotency-key-store.md`)
- Changed: ADR-0032: Scratch cards replace vouchers; the card manager (`docs/architecture/architecture-decisions/0032-card-manager-replaces-vouchers.md`)
- Changed: ADR-0048: Instant Connect — node revision sync, fleet-wide peers and local switching (`docs/architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md`)
- New: ADR-0052: API keys for resellers (`docs/architecture/architecture-decisions/0052-reseller-api-keys.md`)
- New: ADR-0053: The FAQ, privacy policy and terms are stored in the Core (`docs/architecture/architecture-decisions/0053-faq-privacy-and-terms-pages.md`)
- New: ADR-0054: Prepaid wallets for customers (`docs/architecture/architecture-decisions/0054-customer-wallet.md`)
- New: ADR-0055: Automatic renewal from the wallet (`docs/architecture/architecture-decisions/0055-automatic-renewal.md`)
- New: ADR-0056: Changing the plan of a current subscription (`docs/architecture/architecture-decisions/0056-plan-changes.md`)
- New: ADR-0057: A lost answer never charges twice (`docs/architecture/architecture-decisions/0057-charge-once.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.5...v0.3.6

## v0.3.5 (2026-12-24)

Changes since v0.3.4: 1.

### Features

- feat(app): banner on the app's main screen, and app info in tabs ([#139](https://github.com/rtlbd/routevpn-core/pull/139))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00072_app_home_banner.sql`
- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors).
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- New: ADR-0051: A banner on the apps' main screen (`docs/architecture/architecture-decisions/0051-main-screen-banner.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.4...v0.3.5

## v0.3.4 (2026-12-23)

Changes since v0.3.3: 1.

### Features

- feat(app): notice and banner on the app's login screen ([#137](https://github.com/rtlbd/routevpn-core/pull/137))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00071_app_login_notices.sql`
- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors).
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- New: ADR-0050: A notice and a banner on the apps' login screen (`docs/architecture/architecture-decisions/0050-login-screen-notice-and-banner.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.3...v0.3.4

## v0.3.3 (2026-12-23)

Changes since v0.3.2: 2.

### Features

- feat(vpn): connect to the best server in a country ([#135](https://github.com/rtlbd/routevpn-core/pull/135))

### Fixes

- fix(compose): pass the data retention settings to the worker ([#134](https://github.com/rtlbd/routevpn-core/pull/134))

### Before upgrading

- **Database migrations:** none.
- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors).
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `RETENTION_DEVICE_CONNECTIONS_DAYS`
  - New: `RETENTION_NODE_CHANGES_DAYS`
  - New: `RETENTION_NOTIFICATIONS_DAYS`
  - New: `RETENTION_PAYMENT_EVENTS_DAYS`
  - New: `RETENTION_PEER_EVENTS_DAYS`
  - New: `RETENTION_USAGE_LEDGER_DAYS`
  - New: `RETENTION_VPN_SESSIONS_DAYS`

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.2...v0.3.3

## v0.3.2 (2026-12-22)

Changes since v0.3.1: 3.

### Features

- feat(vpn): place Auto fleet connects by distance and load (ADR-0048 decision 56) ([#131](https://github.com/rtlbd/routevpn-core/pull/131))
- feat: record where accounts sign in and devices connect from (ADR-0049) ([#132](https://github.com/rtlbd/routevpn-core/pull/132))

### Fixes

- fix(nodes): let a new node reuse a decommissioned node's name ([#126](https://github.com/rtlbd/routevpn-core/pull/126))

### Before upgrading

- **Database migrations** (4), applied by `make up` and the CI deploy before the services start:
  - `00067_node_name_active_unique.sql`
  - `00068_drop_node_name_unique.sql`
  - `00069_client_location.sql`
  - `00070_client_location_validate.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/devices/{deviceID}/connections`
  - Added: `GET /api/v1/devices/{deviceID}/connections`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `AUDIT_RECORD_LOCATION`

### Details

Architecture decisions:

- Changed: ADR-0040: "Auto" places a device on a nearby, healthy node (`docs/architecture/architecture-decisions/0040-location-and-health-aware-auto.md`)
- Changed: ADR-0048: Instant Connect — node revision sync, fleet-wide peers and local switching (`docs/architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md`)
- New: ADR-0049: Recording where a customer signs in and connects from (`docs/architecture/architecture-decisions/0049-client-ip-and-location-records.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.1...v0.3.2

## v0.3.1 (2026-12-21)

Changes since v0.3.0: 1.

### Features

- feat(nodes): Fleet (AmneziaWG) kind in the one-command node setup (ADR-0048 decision 55) ([#124](https://github.com/rtlbd/routevpn-core/pull/124))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00066_node_setup_kind.sql`
- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors).
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- Changed: ADR-0030: One-command node setup, with a Core-chosen /16 and a real-connection probe before enabling (`docs/architecture/architecture-decisions/0030-one-command-node-setup.md`)
- Changed: ADR-0048: Instant Connect — node revision sync, fleet-wide peers and local switching (`docs/architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.3.0...v0.3.1

## v0.3.0 (2026-12-21)

Changes since v0.2.11: 10.

### Features

- feat(vpn): ADR-0048 instant connect and connect latency baseline ([#114](https://github.com/rtlbd/routevpn-core/pull/114))
- feat(vpn): ADR-0048 Phase 1 design review and node engine backend ([#115](https://github.com/rtlbd/routevpn-core/pull/115))
- feat(provisioning): node change log, sealer and retention (ADR-0048 step 2A) ([#116](https://github.com/rtlbd/routevpn-core/pull/116))
- feat(proto): node revision sync messages (ADR-0048 task 2.3) ([#117](https://github.com/rtlbd/routevpn-core/pull/117))
- feat(nodegw): revision sync for awg nodes (ADR-0048 step 2B) ([#119](https://github.com/rtlbd/routevpn-core/pull/119))
- feat(nodes): revision sync state on the admin node pages (ADR-0048 step 2C) ([#120](https://github.com/rtlbd/routevpn-core/pull/120))
- feat(vpn): fleet-wide peers for instant connect (ADR-0048 Phase 3) ([#121](https://github.com/rtlbd/routevpn-core/pull/121))
- feat(vpn): list fleet regions in GET /vpn/servers (ADR-0048 Phase 4) ([#122](https://github.com/rtlbd/routevpn-core/pull/122))

### Fixes

- fix(provisioning): stop endless reconciles on nodes with a probe peer ([#118](https://github.com/rtlbd/routevpn-core/pull/118))

### Documentation

- docs(roadmap): instant connect final architecture plan ([#113](https://github.com/rtlbd/routevpn-core/pull/113))

### Before upgrading

- **Database migrations** (19), applied by `make up` and the CI deploy before the services start:
  - `00047_node_engine_backend.sql`
  - `00048_node_sync.sql`
  - `00049_node_snapshot_started.sql`
  - `00050_fleet_addresses.sql`
  - `00051_fleet_peers.sql`
  - `00052_peers_live_session_index.sql`
  - `00053_peers_live_fleet_index.sql`
  - `00054_peers_session_live_index.sql`
  - `00055_drop_peers_one_live_per_device.sql`
  - `00056_validate_fleet_peer_constraints.sql`
  - `00057_node_fleet_capability.sql`
  - `00058_peers_fleet_address_index.sql`
  - `00059_peers_session_idle_index.sql`
  - `00060_peers_fleet_not_after_index.sql`
  - `00061_fleet_reclaim_key_share.sql`
  - `00062_node_fleet_enabled.sql`
  - `00063_peers_fleet_not_after_check.sql`
  - `00064_validate_peers_fleet_not_after.sql`
  - `00065_fleet_health.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/vpn/fleet`
  - Added: `GET /api/v1/devices/{deviceID}/network`
  - Added: `PUT /api/v1/admin/nodes/{nodeID}/fleet`
- **Agent protocol:** changed (`api/proto/routevpn/agent/v1/agent.proto`).
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `NODE_SYNC_ENABLED`
  - New: `VPN_FLEET_ADDRESSES_PER_USER`
  - New: `VPN_FLEET_IPV6_CIDR`
  - New: `VPN_FLEET_MODE`

### Details

Architecture decisions:

- Changed: ADR-0019: Agent commands through a PostgreSQL mailbox (`docs/architecture/architecture-decisions/0019-agent-command-mailbox.md`)
- Changed: ADR-0023: Data retention by periodic, batched pruning (`docs/architecture/architecture-decisions/0023-data-retention.md`)
- Changed: ADR-0035: The Core manages VPN engine settings and server keys (`docs/architecture/architecture-decisions/0035-core-managed-engine-settings.md`)
- New: ADR-0048: Instant Connect — node revision sync, fleet-wide peers and local switching (`docs/architecture/architecture-decisions/0048-instant-connect-fleet-wide-peers.md`)

Go modules (direct):

- `github.com/prometheus/client_model` v0.6.3 (added)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.11...v0.3.0

## v0.2.11 (2026-12-19)

Changes since v0.2.10: 4.

### Features

- feat(backups): test restores of a logical dump from the dashboard ([#108](https://github.com/rtlbd/routevpn-core/pull/108))
- feat(system): application metrics on the System page; Grafana optional ([#110](https://github.com/rtlbd/routevpn-core/pull/110))

### Fixes

- fix(backups): start the backup runner under systemd ([#109](https://github.com/rtlbd/routevpn-core/pull/109))
- fix: Grafana failed-jobs panel, e2e reconciled peers; backup-setup installs age and asks for its key ([#111](https://github.com/rtlbd/routevpn-core/pull/111))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00046_backup_verify.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/system/app-metrics`
  - Added: `POST /api/v1/admin/backups/verifications`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `PROMETHEUS_URL`

### Details

Architecture decisions:

- Changed: ADR-0042: Backups and restores from the dashboard, carried out by a runner on the database host (`docs/architecture/architecture-decisions/0042-backups-from-the-dashboard.md`)
- Changed: ADR-0044: A System page for the Core server, its processes and versions (`docs/architecture/architecture-decisions/0044-system-page.md`)
- New: ADR-0047: The System page shows the application's metrics from Prometheus, and Grafana is optional (`docs/architecture/architecture-decisions/0047-application-metrics-without-grafana.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.10...v0.2.11

## v0.2.10 (2026-12-19)

Changes since v0.2.9: 2.

### Features

- feat(reseller): one-step onboarding, every active plan, optional 2FA, list filters ([#105](https://github.com/rtlbd/routevpn-core/pull/105))
- feat(backups): one-command setup of the backup runner (make backup-setup) ([#106](https://github.com/rtlbd/routevpn-core/pull/106))

### Before upgrading

- **Database migrations:** none.
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/resellers/default-plans`
  - Added: `GET /api/v1/admin/resellers/summary`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- New: ADR-0046: One-step reseller creation, every active plan, and optional 2FA for resellers (`docs/architecture/architecture-decisions/0046-reseller-onboarding.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.9...v0.2.10

## v0.2.9 (2026-12-18)

Changes since v0.2.8: 2.

### Features

- feat(cards): one-click number reveal and the card's owner in listings ([#102](https://github.com/rtlbd/routevpn-core/pull/102))
- feat(users): create accounts with a password, and sell a plan at once ([#103](https://github.com/rtlbd/routevpn-core/pull/103))

### Before upgrading

- **Database migrations:** none.
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `POST /api/v1/reseller/cards/{cardID}/reveal`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- Changed: ADR-0041: Administrators see and control each scratch card (`docs/architecture/architecture-decisions/0041-administrators-control-each-card.md`)
- New: ADR-0045: Staff and resellers create accounts with a password, and can sell a plan at once (`docs/architecture/architecture-decisions/0045-create-accounts-with-password.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.8...v0.2.9

## v0.2.8 (2026-12-18)

Changes since v0.2.7: 1.

### Features

- feat(admin): System page with the Core's server, processes, database and versions ([#100](https://github.com/rtlbd/routevpn-core/pull/100))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00045_system.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/admin/system`
  - Added: `GET /api/v1/admin/system/metrics`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `SYSTEM_SAMPLES_DAYS`

### Details

Architecture decisions:

- New: ADR-0044: A System page for the Core server, its processes and versions (`docs/architecture/architecture-decisions/0044-system-page.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.7...v0.2.8

## v0.2.7 (2026-12-18)

Changes since v0.2.6: 1.

### Features

- feat(auth): sign in with a passkey (WebAuthn) on every account kind ([#98](https://github.com/rtlbd/routevpn-core/pull/98))

### Before upgrading

- **Database migrations** (1), applied by `make up` and the CI deploy before the services start:
  - `00044_passkeys.sql`
- **REST API** (`api/openapi/openapi.yaml`):
  - Added: `GET /api/v1/profile/passkeys`
  - Added: `PATCH /api/v1/profile/passkeys/{passkeyID}`
  - Added: `POST /api/v1/auth/passkey/options`
  - Added: `POST /api/v1/auth/passkey/verify`
  - Added: `POST /api/v1/profile/passkeys`
  - Added: `POST /api/v1/profile/passkeys/options`
  - Added: `POST /api/v1/profile/passkeys/{passkeyID}/remove`
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings** (`.env.example`; see `docs/operations/configuration.md`):
  - New: `WEBAUTHN_RP_ID`
  - New: `WEBAUTHN_RP_NAME`
  - New: `WEBAUTHN_RP_ORIGINS`

### Details

Architecture decisions:

- New: ADR-0043: Passkeys for every account, and a passkey session counts as two-factor (`docs/architecture/architecture-decisions/0043-passkeys.md`)

Go modules (direct):

- `github.com/go-webauthn/webauthn` v0.18.2 (added)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.6...v0.2.7

## v0.2.6 (2026-12-18)

Changes since v0.2.5: 1.

### Features

- feat(cards): sign in with a card number on the web, plan's device limit ([#96](https://github.com/rtlbd/routevpn-core/pull/96))

### Before upgrading

- **Database migrations:** none.
- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors).
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- Changed: ADR-0029: A web dashboard served from the same origin, with the refresh token in a cookie (`docs/architecture/architecture-decisions/0029-web-dashboard-and-cookie-token-transport.md`)
- Changed: ADR-0031: Scratch cards bound to one device, and e-mail sign-in codes (`docs/architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md`)

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.5...v0.2.6

## v0.2.5 (2026-12-18)

Changes since v0.2.4: 3.

### Dependencies

- chore(deps): web, Mailpit, Prometheus and Grafana updates, with their follow-ups ([#91](https://github.com/rtlbd/routevpn-core/pull/91))

### Build, CI and maintenance

- ci(release): prepare a release from Actions and draft it on merge ([#92](https://github.com/rtlbd/routevpn-core/pull/92))
- ci(release): start the release pull request's checks without a token ([#94](https://github.com/rtlbd/routevpn-core/pull/94))

### Before upgrading

- **Database migrations:** none.
- **REST API:** unchanged.
- **Agent protocol:** unchanged.
- **Minimum Agent version:** 0.1.0 (unchanged).
- **Settings:** none added or removed in `.env.example`.

### Details

Architecture decisions:

- Changed: ADR-0024: Release images with attested provenance, deployed by digest (`docs/architecture/architecture-decisions/0024-release-supply-chain.md`)

Images in the compose files:

- `axllent/mailpit` v1.34.1 → v1.35.0
- `grafana/grafana` 13.3.2 → 13.4.0
- `prom/prometheus` v3.16.0 → v3.17.0

Dashboard packages (`web/package.json`):

- `@hookform/resolvers` 7.0.12 → 7.0.14
- `@playwright/test` 1.65.2 → 1.66.0
- `@radix-ui/react-dialog` 1.3.3 → 1.3.4
- `@radix-ui/react-dropdown-menu` 2.2.3 → 2.2.4
- `@tanstack/react-query` 5.108.6 → 5.108.7
- `eslint` 10.16.0 → 10.17.0
- `i18next` 27.2.11 → 27.2.12
- `jsdom` 31.0.1 → 31.2.0
- `lucide-react` 1.88.0 → 1.90.0

**Full changelog:** https://github.com/rtlbd/routevpn-core/compare/v0.2.4...v0.2.5
