# VPN Engine Settings and Server Keys

- **Status:** Implemented in the Core:
  - server key custody;
  - the HPKE key transport;
  - the `vpn.sync_engine` job and its scan;
  - the scheduling gate;
  - the heartbeat sealing key;
  - the admin API and the customer e-mail;
  - the dashboard page `/admin/vpn-settings`.

  The Agent side is implemented in `routevpn-agent` (branch
  `claude/routevpn-core-setup-y7u893`, not yet released): an Agent built
  from it advertises `engine_settings.v1`. Engines of older Agents stay
  `unmanaged`. Run together in the Agent's end-to-end test (2026-12-12,
  this Core's stack, a real 3x-ui v3.12.0 node and the official Linux
  client, 65/65 checks): key adoption, a generated key pushed to a new
  node, a settings change, the old configuration stopping, the e-mail, and
  the configuration issued again working through the tunnel.
- **Code:** `internal/engines`: `Syncer` (worker) and `Service` (API).
  - Wired in `internal/app/worker` and `internal/app/api`.
  - The gate is in `internal/scheduler`.
  - The heartbeat key is in `internal/nodes/agent.go`.
  - The handlers are in `internal/app/api/v1/engine_handlers.go`.
- **Design:**
  [ADR-0035](../architecture/architecture-decisions/0035-core-managed-engine-settings.md).
- **Purpose:** The Core holds the AmneziaWG settings every engine runs and
  each engine's server private key. Agents apply what the Core sends.
  - One page will change every node.
  - A reinstalled node gets its old key back, so customer configurations
    keep working.

## Data

| Table | What |
|---|---|
| `vpn_engine_settings` | The parameter set (`default`), its `generation`, who saved it |
| `vpn_managed_engines` | Per node and engine: sealed private key, public key, `adopted`/`generated`, applied generation, attempts, last error |
| `vpn_node_status.sealing_public_key` | The Agent's X25519 sealing key from its heartbeat |

Details: [schema reference, 00035](../database/schema-reference.md#00035_engine_settings).

## Who is managed

An engine is **managed** when its Agent advertises the capability
`engine_settings.v1`. Such an Agent must send its sealing key in every
heartbeat: a heartbeat with the capability and no 32-byte key is refused
(`InvalidArgument`). Engines of older Agents are `unmanaged` and are
scheduled exactly as before.

## States

`engines.ListStatus` computes one state per reported engine:

| State | Meaning | New peers? |
|---|---|---|
| `unmanaged` | The Agent lacks `engine_settings.v1` | yes |
| `adopting` | Managed, but the Core holds no key yet | yes |
| `key_mismatch` | The engine reports another public key than the Core's, and no settings exist to push with it | no |
| `pending` | Settings or the key differ from what the engine reports, or the Agent has not confirmed the current generation | no |
| `failed` | As `pending`, after 3 or more attempts that ended in an error | no |
| `in_sync` | Reported key = the Core's; without settings, nothing else; with settings, reported params = settings and the applied generation = the current one | yes |

Parameters are compared in canonical form (`nodes.ValidateEngineParams`,
the same for saved settings and reported values): integers without leading
zeros, a single-value H range as the value, switches only when `on`, and
`S3`/`S4` only when not 0. Agents report `S3 = 0`, `S4 = 0` and switches
that are off as absent, so settings saved with them must drop them too, or
the engine could never be `in_sync` (found by the Agent's end-to-end test).

The gauge `routevpn_vpn_engines{state}` counts them; the alert
`RouteVPNEngineOutOfSync` fires when an engine is `key_mismatch`, `pending`
or `failed` for 15 minutes.

## The sync job

`vpn.sync_engine` (`engines.Syncer.Sync`) converges one engine. It does
nothing for an engine that is not reported, not capable, or whose node is
offline: the scan comes back.

1. **Key.** If the Core holds no key:
   - **Adopt.** This happens if the engine has ever had a peer, or no
     settings exist. The Core sends `ExportEngineKey` with its export
     public key. It opens the HPKE-sealed answer and checks that the key's
     public half equals the reported one. Then it seals the key and stores
     it (`key_source = adopted`).
   - **Generate.** This happens for a fresh engine once settings exist.
     The Core generates a pair and stores it (`generated`). The key is
     then pushed in step 2.
2. **Push.** If settings exist and the engine is not in sync, the Core
   sends `EnsureEngine`:
   - the server key, HPKE-sealed to the Agent's sealing key;
   - the parameters;
   - the generation.

   On success it records `applied_generation`.
3. **Errors.** Each attempt counts in `sync_attempts` and keeps
   `last_error`. A success resets both. A key that does not match is
   refused and recorded as an error; nothing is stored.

Jobs for one engine are deduplicated in 10-second windows
(`engines.EnqueueSync`).

The periodic task `vpn_engine_sync_scan` runs every 30 s. It queues a job
for each managed engine that is not `in_sync`. Each engine backs off from
its last attempt: 30 s, doubling to 15 min.

The counter `routevpn_vpn_engine_syncs_total{action,outcome}` counts:
- actions: `adopt`, `generate`, `ensure`;
- outcomes: `ok`, `failed`.

## Saving the settings

Administrators read and save the settings through the admin API
([endpoint reference](../api/endpoint-reference.md#vpn-engine-settings-adr-0035)):
- `GET /api/v1/admin/vpn/settings` (`nodes:read`): the settings and every
  engine's state.
- `POST /api/v1/admin/vpn/settings/preview` (`nodes:read`): validates a set
  and counts what it would affect. It writes nothing.
- `PUT /api/v1/admin/vpn/settings` (`nodes:write`): saves.

**Affected** connections are the `provisioning` and `active` peers on
managed engines (capable Agent, enrolled node, engine not withdrawn)
whose reported values differ from the new set. Those connections stop
working once their engine applies the settings. Connections on unmanaged
engines, or on engines that already run these values, are not affected.

A save:
1. **Is refused** (409) unless both of these are current:
   - `base_generation`, the generation the form was loaded with (`0` for
     the first set);
   - `confirm_affected_peers`, the count the preview showed.

   Two administrators cannot overwrite each other unknowingly, and nobody
   saves without having seen the impact.
2. **Runs in one transaction**, serialised by an advisory lock:
   - stores the set with the next generation;
   - queues `vpn.sync_engine` for every managed engine;
   - records a `vpn_configuration_changed` notification for each affected
     customer. It is e-mailed and shown in the inbox, once per generation,
     and tells them to import their configuration again;
   - audits `admin.vpn_settings_changed` with the generation, the changed
     keys, the counts and the number of syncs queued. The values are
     never recorded.
3. **Changes nothing for the saved values.** Saving them again adds no
   generation, no e-mail and no audit entry.

Until an engine confirms the new generation it is `pending` and gets no
new connections. Configurations are always built from what the engine
*reports*, so no customer is handed values the engine does not run yet.

### The dashboard page

`/admin/vpn-settings` is in the admin menu for staff with `nodes:read`.
- **Figures.** The current generation, how many managed engines are in
  sync, how many are not (they get no new connections), and how many are
  unmanaged. All are counted from the full engine list the API returns.
- **Values.** The current values, in configuration-file form.
- **Engines.** One row per engine: state, connections, applied
  generation, where the key came from, and the last error.

With `nodes:write`, an administrator can:
- **Edit the values** as `Key = Value` lines. A whole `[Interface]`
  section of a working configuration can be pasted: the browser keeps
  only the managed parameters (`web/src/lib/awgparams.ts`), names the
  lines it drops, and never sends them.
- **Start from an engine's own values** ("Use these values"). Taking the
  values of the engine most customers use keeps them working.
- **Save in two steps.** *Check* calls the preview. *Save* is enabled
  only after that, and, when connections are affected, only once the
  administrator ticks that they understand how many stop working. A 409
  (stale generation or count) clears the check, so it must be repeated.

## Keys and transport

- **At rest.** The key is sealed with AES-256-GCM under
  HKDF-SHA-256(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn engine private keys v1`),
  with the row ID as the associated data.
- **In commands.** Keys are HPKE-sealed (RFC 9180: DHKEM(X25519,
  HKDF-SHA256), HKDF-SHA256, AES-256-GCM, Go `crypto/hpke`).
  - The `info` is `routevpn engine key v1 <direction>\x00<node uuid>\x00<engine id>`.
  - The direction is `core-to-agent` or `agent-to-core`.
  - A ciphertext therefore opens only for that node, engine and direction.
- **The Core's export key.** It is an X25519 key derived from the same
  secret (`routevpn engine key export v1`). Rotating the secret changes it;
  a later export simply uses the new one.
- **Rotation.** `admin rotate-totp-key` re-seals the stored keys with the
  TOTP secrets, cards and device keys. The **worker** must be stopped as
  well as the API ([key rotation](../operations/key-rotation.md)).
- **Logging.** No key, sealed or not, is ever logged or put in
  `last_error`.

## Configuration

The worker needs `AUTH_TOTP_ENCRYPTION_KEY(_FILE)`, the same secret as the
API ([configuration](../operations/configuration.md)). The node gateway
does not get it: it only relays sealed bytes.

## Agent side (`routevpn-agent`)

Not in this repository; implemented there (`internal/sealing`,
`internal/agent/engines.go`, `internal/engine/settings.go`; its
`docs/architecture.md#engine-settings`). What an Agent does to advertise
`engine_settings.v1`:

- **Sealing key.** Generate an X25519 sealing key once. Keep the private
  half on disk (mode 0600) and send the public half in every heartbeat
  (`sealing_public_key`).
- **`EnsureEngine`.**
  - Open the key with HPKE (the `core-to-agent` info above).
  - Write the key and exactly the given parameters to the inbound. Absent
    optional fields are blank or off.
  - Change the inbound only if the key or a parameter differs. 3x-ui
    v3.12.0 then reconfigures the running device in place.
  - Report those parameters and the public key in `EngineInfo`, and answer
    with the generation.
  - Cache the last applied command (still sealed) on disk, so the inbound
    can be restored without the Core.
- **`ExportEngineKey`.** Read the inbound's private key and seal it to the
  given recipient key (the `agent-to-core` info). Never send it in clear.
- **No local generation.** Never generate obfuscation values or server keys
  for a managed engine.
- **Restore.** The Agent also puts the last applied settings back when the
  inbound no longer runs them (edited in the panel), without the Core.

The transport was checked across the two code bases: the Agent's tests
open a key sealed by this repository's `SealToAgent`, and a key the Agent
sealed was opened by `OpenFromAgent` (a one-off check, 2026-12-12).
