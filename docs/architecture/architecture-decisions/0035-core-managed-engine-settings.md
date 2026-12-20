# ADR-0035: The Core manages VPN engine settings and server keys

- **Status:** Accepted. Amends [ADR-0006](0006-vpn-engine-abstraction-and-3x-ui.md):
  the engine's obfuscation and server key are no longer the Agent's to
  choose once the Core manages the engine.
- **Date:** 2026-12-12

## Context

Each Agent sets up its 3x-ui AmneziaWG inbound itself:
- 3x-ui generates the server key pair and the obfuscation values.
- The Agent reports the public key and the values in its heartbeat
  (`EngineInfo`).
- The Core builds client configurations from what was reported.

As a result:
- Every node has its own obfuscation values, and nobody can change them
  from one place.
- When a node is reinstalled, 3x-ui generates a new server key and new
  values. Every customer configuration for that node stops working, and
  the Core cannot restore the old ones: it never had the private key, and
  it only keeps the latest reported values.
- What a node runs is decided on the node, not in the Core.

The operator wants the Core to hold everything. The Core hands
configurations to customers. The Agents only keep and apply what the Core
sends, in near real time. The same settings should apply to every node.

## Decision

### One settings set, held by the Core

- **The settings.** `vpn_engine_settings` holds the AmneziaWG client
  parameters:
  - a full set is required: `Jc`, `Jmin`, `Jmax`, `S1`–`S4`, `H1`–`H4`;
  - `I1`–`I5` and the 3.1 fields are optional
    ([ADR-0006 amendment](0006-vpn-engine-abstraction-and-3x-ui.md#amendment-amneziawg-31-fields-2026-12-12)).

  They are validated with the same rules as reported parameters. Each
  change increases the set's `generation`.
- **One set for all.** There is one set, `default`, for every engine of
  every node. The table is keyed by name so that more sets can be added
  later; nothing uses that yet.
- **No settings until an administrator saves them.** The Core never
  invents or adopts settings on its own. With no row, engines keep the
  values they report, and nothing is pushed. The admin page can take a
  running engine's current values as the starting point, so that its
  customers keep working.
- **`HeaderProtectionKey` is stored in plain text.** It is part of every
  customer configuration and of every heartbeat, so sealing it would
  protect nothing.

### Server keys, held by the Core

- **The keys.** `vpn_managed_engines` holds one row per node and engine:
  - the server's X25519 private key, sealed;
  - its public key;
  - where the key came from: `adopted` or `generated`;
  - the sync state: the generation last applied, attempts, and the last
    error.
- **Sealing.** The private key is sealed like a device key
  ([ADR-0034](0034-core-held-device-keys.md)):
  - AES-256-GCM under a key derived with HKDF-SHA-256 from
    `AUTH_TOTP_ENCRYPTION_KEY`, with its own label
    (`routevpn engine private keys v1`);
  - the row ID is the associated data;
  - `admin rotate-totp-key` re-seals these keys with the rest.
- **Adoption.** An engine of an Agent that advertises `engine_settings.v1`
  gets a row the first time the worker sees it:
  - If the engine has had peers, the Core asks the Agent for its current
    private key (`ExportEngineKey`). It checks that the key matches the
    reported public key, then seals it. Existing customers keep working.
  - If the engine has never had a peer and the settings exist, the Core
    generates a new key pair and pushes it. The Core is the key's origin
    from the start.
- **Restoring.** The Core keeps the key when the engine stops being
  reported. If a reinstalled node reports another public key, the Core
  pushes the old key and the settings again. Customer configurations then
  work as before. Without saved settings, only the key can be restored:
  the old obfuscation values were never stored. The engine shows as
  `key_mismatch` until settings exist.

### Keys never cross the database in plain text

Commands and their results pass through `agent_commands`
([ADR-0019](0019-agent-command-mailbox.md)), and that table keeps them for
24 hours. So no private key is ever written to it in plain text.

- **Core → Agent (`EnsureEngine`).**
  - The Agent generates its own X25519 *sealing key*. It keeps the private
    half on the node and reports the public half in each heartbeat
    (`HeartbeatRequest.sealing_public_key`). The heartbeat travels over the
    node's mTLS identity, which authenticates the report.
  - The worker encrypts the server private key to that sealing key with
    HPKE (RFC 9180): DHKEM(X25519, HKDF-SHA256), HKDF-SHA256 and
    AES-256-GCM, using Go's `crypto/hpke`.
  - The HPKE `info` binds the ciphertext to its purpose, the node and the
    engine.
  - Only that Agent can open it. The gateway and the database never can.
- **Agent → Core (`ExportEngineKey`).**
  - The command carries the Core's own HPKE public key. Its private half
    is derived from `AUTH_TOTP_ENCRYPTION_KEY` with HKDF (label
    `routevpn engine key export v1`).
  - The Agent seals the key to it with the same suite and `info`.
  - Only a process holding that secret (the worker) can open the result.
- **The worker needs `AUTH_TOTP_ENCRYPTION_KEY`.** Compose gives it the
  same secret file as the API. The node gateway does not get it.

### Pushing and checking

- **`vpn.sync_engine`.** This worker job converges one engine:
  1. If the engine has no key row, it adopts or generates the key.
  2. If the settings exist and the engine is not in sync, it sends
     `EnsureEngine` with the settings, their generation and the sealed
     key.
  3. On success it records the generation the Agent applied.

  The job is idempotent, and jobs for one engine are deduplicated in
  10-second windows.
- **When jobs are queued.**
  - Saving the settings queues a job for every managed engine, in the same
    transaction.
  - A periodic task, every 30 seconds, queues one for every engine that
    is unadopted or out of sync. It backs off per engine: 30 s, doubling
    to at most 15 minutes. A node that keeps refusing is therefore not
    flooded with commands, and it does not hide either.
- **In sync** means all three hold:
  - the engine's reported public key equals the Core's;
  - its reported parameters equal the settings (as JSON values);
  - the Agent has confirmed the current generation.
- **Scheduling gate.** A managed engine that is out of sync receives no
  new peers (`scheduler.Eligible`). Configurations are built from the
  *reported* parameters, as before, so a customer is never handed values
  the node does not run.
  - An engine whose Agent lacks `engine_settings.v1` is *unmanaged*. It is
    scheduled as before, and the admin page and a metric show it.
- **Visibility.**
  - Each engine is in one of these states: `unmanaged`, `adopting`,
    `key_mismatch`, `pending`, `failed` or `in_sync`.
  - The gauge `routevpn_vpn_engines{state}` counts engines by state.
  - An alert fires when an engine stays out of sync for 15 minutes.

### Changing the settings

- **Who and where.** `PUT /api/v1/admin/vpn/settings` (`nodes:write`)
  saves a new set:
  - The request must name how many live connections it affects, as
    `POST /api/v1/admin/vpn/settings/preview` counted them. The page
    shows that number, and a stale number is refused (`409`), as is a
    stale `base_generation`.
  - The change is audited.
- **Customers are told.** Every customer whose live connection is on a
  managed engine receives an email. It says that their configuration
  changed and that they should download it again from the dashboard. A
  change of settings invalidates every existing configuration on that
  engine.

### Protocol (additive, `routevpn.agent.v1`)

| Message | Field | Meaning |
|---|---|---|
| `HeartbeatRequest` | `sealing_public_key = 8` | The Agent's X25519 sealing key (32 bytes); required with `engine_settings.v1`. |
| `ConnectResponse.command` | `ensure_engine = 13` | Apply the settings and the server key to one engine. |
| `ConnectResponse.command` | `export_engine_key = 14` | Return the engine's current server private key, sealed to the Core. |
| `CommandResult.result` | `ensure_engine = 13`, `export_engine_key = 14` | The applied generation; the sealed key. |

Rules for the Agent (implemented in `routevpn-agent`):
- **Applying `EnsureEngine`.** The Agent applies it idempotently: it writes
  the key and exactly the parameters it was given (absent ones blank or
  off) to the inbound.
- **Reporting.** It then reports exactly those parameters in `EngineInfo`.
- **Caching.** It keeps the last applied command on disk (mode 0600), so
  that it can restore the inbound without the Core.
- **No local generation.** It never generates obfuscation values or server
  keys for a managed engine.

## Consequences

- **The Core decides; nodes converge.** One page changes every node, and a
  reinstalled node gets its old identity back.
- **Server private keys are now in the Core's database**, sealed under the
  same secret as TOTP secrets and device keys.
  - A database copy together with that secret exposes every server key.
  - With the key and the obfuscation values, an attacker could impersonate
    a node to customers whose traffic they can also redirect.
  - This is the same trade as for device keys
    ([ADR-0034](0034-core-held-device-keys.md)).
  - The worker now also holds the secret.
- **Settings changes are disruptive by nature.** All customers on managed
  engines need new configurations. The confirmation count and the email
  make this explicit.
- **The rollout is gradual.** Nodes whose Agent predates the capability
  stay unmanaged until the Agent is updated.
- **Listen port and tunnel subnet stay Agent-reported.** The Core already
  constrains the subnet through IP pools; moving the port is a separate
  decision.

## Alternatives considered

- **Push the key in plain text through the mailbox.** The key would sit in
  `agent_commands` (and in WAL and backups) for a day. Rejected.
- **Let the gateway fill in the key when it sends the command.** The
  internet-facing gateway would need the sealing secret. Rejected
  (ADR-0017 keeps that process's secrets minimal).
- **Encrypt to the node's TLS certificate key.** That reuses a signing key
  for encryption, and certificates may be Ed25519 keys, which cannot do key
  agreement. Rejected in favour of a dedicated sealing key.
- **Adopt one node's values as the settings automatically.** This could
  silently change every other node and invalidate its customers'
  configurations. Rejected: an administrator saves the first set.
- **Run 3x-ui next to the Core as the source of truth.** It has no
  multi-node sync and no knowledge of users or subscriptions, and a second
  database would drift. Rejected.

## Amendment: awg engines (2026-12-20)

[ADR-0048](0048-instant-connect-fleet-wide-peers.md) (decision 20) adds
the Agent's direct AmneziaWG engine. A new awg engine starts with no
server key, and the Core adopts only engines that report one. For an awg
engine with no stored settings, the Agent therefore generates one server
key once, seals it to itself at generation 0 and applies it, so that the
engine can be reported. This is the only exception to "No local
generation": the Agent still never generates obfuscation values, and it
never generates a key for an engine that already has a stored key. The
Core then adopts the engine as above (`internal/engines/sync.go`): when
settings are saved, the engine has never had a peer, so the Core generates
its own key pair and pushes it; without saved settings, the Core adopts
the Agent's key, as it does for a 3x-ui engine today.

