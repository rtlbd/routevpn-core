# ADR-0006: VPN engine abstraction; 3x-ui behind the Agent

- **Status:** Accepted. The Phase 5 verification gate was run against
  **3x-ui v3.10.0** on 2026-11-27. Results and open items are below. The
  Agent moved to **3x-ui v3.12.0** on 2026-12-06
  ([amendment](#amendment-3x-ui-v3120-2026-12-06)). The AmneziaWG 3.1
  fields are accepted since 2026-12-12
  ([amendment](#amendment-amneziawg-31-fields-2026-12-12)).
- **Date:** 2026-11-24, amended 2026-11-27 with the gate results,
  2026-12-06 for 3x-ui v3.12.0 and 2026-12-12 for the 3.1 fields.

## Context

The data plane is AmneziaWG, managed through 3x-ui on each node. The Core
must stay independent of the engine. 3x-ui credentials and its management
API must never be exposed to clients or the internet.

## Decision

- **The Core is engine-neutral.** It sends engine-neutral commands to the
  node Agent over the Agent's `Connect` stream:
  - `EnsurePeer`, `RevokePeer` and `Reconcile`;
  - commands are carried through the command mailbox
    ([ADR-0019](0019-agent-command-mailbox.md));
  - the commands are listed in [command-reference.md](../../grpc/command-reference.md).
- **The Agent hides 3x-ui.** It runs on each node and holds a `VPNEngine`
  interface. The first implementation is a **3x-ui adapter** over 3x-ui's
  local HTTP API, bound to `127.0.0.1`. The adapter is built in the separate
  `routevpn-agent` repository; it is not in this repository.
- **The Core is authoritative.** 3x-ui's own database is node-local runtime
  state. The Core never reads it as business data, and reconciliation
  always treats the Core as authoritative.
- **Reported engine info.** The Agent reports in every heartbeat
  (`EngineInfo`):
  - the engine kind;
  - the server public key;
  - the listen port;
  - the IPv4 tunnel subnet;
  - the client-relevant AmneziaWG parameters.

  The Core validates them with the rules verified below
  (`internal/nodes/amneziawg.go`) and builds client configurations from
  them.
- **Supported parameters.** The Core accepts the AmneziaWG 1.x/2.x client
  parameters:
  - `Jc`, `Jmin`, `Jmax`;
  - `S1` to `S4`;
  - `H1` to `H4`;
  - `I1` to `I5`.

  Since 2026-12-12 it also accepts the optional AmneziaWG 3.1 fields
  ([amendment](#amendment-amneziawg-31-fields-2026-12-12)). Until then they
  were rejected, and an Agent had to leave them blank or false on the
  inbound.
- **Subnet match.** A node receives peers only while its Core IP pool
  equals the engine's subnet. 3x-ui silently replaces addresses outside the
  inbound subnet (finding 5.4 below).

## Verification results (3x-ui v3.10.0, 2026-11-27)

**Method.**
- The official release tarball ran in two Debian 13 containers with
  `NET_ADMIN` and `/dev/net/tun`:
  - node A was the server;
  - node B was a client using 3x-ui's own AmneziaWG outbound.
- All panel calls went to `127.0.0.1` inside the container.
- Source references are to tag v3.10.0 (commit `74c3cc38821c`).
- "Verified" means observed in that run. "Not verified" says why.

| # | Item | Result |
|---|---|---|
| 1 | Pin | **Verified.** Release tarball sha256 `b647a3e7d6695600bdd18cbfd34959991be09d4b1ad1e05efa790c0cf69ca40d`. `x-ui -v` = 3.10.0. The binary's `vcs.revision` equals the tag commit. Xray 26.10.10; embedded amneziawg-go v3.1.20260828. |
| 2 | Binding | **Verified.** `x-ui setting -listenIP 127.0.0.1` binds the panel and API to loopback only. The subscription server listens on `0.0.0.0:2096` **by default**. It must be disabled (`subEnable=false`) or bound to loopback (`subListen`); both were observed. The Xray API, metrics and per-inbound SOCKS relays are loopback-only. The AmneziaWG UDP port binds `0.0.0.0` unless the inbound sets `listen`. IPv6 binding: **not verified** (no IPv6 in the containers). |
| 3 | Authentication | **Verified.** The Agent should use a Bearer API token (`x-ui setting -getApiToken -tokenName … -tokenScope admin`, or the token API). Token requests skip CSRF. **Admin** scope is required: the `node-sync` scope gets 403 on the handshake and traffic endpoints. Session login also works, with a CSRF token on every POST. Login limiter: 5 failures per 5 minutes. There is no general API rate limit. |
| 4 | Inbound and parameters | **Verified.** The inbound is created with `POST /panel/api/inbounds/add` (protocol `amneziawg`). Parameters belong to the inbound, so one interface is shared by all its peers. The engine runs in userspace (gVisor netstack, no TUN, no kernel module). **An inbound with no enabled peer does not listen at all.** The validation rules are listed in "Parameter rules" below; every rule was exercised against the panel. |
| 5 | Peers | **Verified.** Public-key-only peers work: `privateKey` stays empty in the API and the database, and a real handshake succeeded. Details are in "Peer findings" below. |
| 6 | Idempotency | **Verified, with caveats.** Every response is HTTP 200; only `success` tells the outcome. Re-adding an existing client is `success:false` "email already in use", unless the same `subId` is sent, which makes it a no-op success. Deleting or updating a missing client is `success:false`. Several invalid inputs are accepted silently (see the peer findings and the poison pill below). |
| 7 | Counters and handshakes | **Verified.** Handshakes and live byte counters come only from `POST /panel/api/server/amneziawglogs/:count` (admin scope). Handshake times are unix milliseconds with 1 s resolution; 0 means never. They count wire bytes and are held in memory only. They **reset for every peer of the inbound** on any peer-set change, any parameter change, or a process restart. Persistent per-client payload counters come from `GET /panel/api/clients/traffic/:email`; Xray updates them every 5 s and they survive restarts. |
| 8 | Real handshake | **Verified with 3x-ui as the client.** 20 MB passed through the tunnel with both the generated 2.x/3.1 set and a 1.x-style set; the origin saw node A's address. With the official AmneziaVPN or AmneziaWG clients or `amneziawg-tools`: **not verified**, because they cannot be installed in this environment (restricted egress, no kernel module). |
| 9 | Release notes | **Not verified.** The GitHub repository was not reachable from the verification environment. In-source comments name the fixes relevant here: per-tick IpcSet session teardown, duplicate e-mails on retried adds (#5770), and SOCKS account hot-swap. |

### Parameter rules (as enforced by 3x-ui v3.10.0 and by the Core)

- `Jc`, `Jmin`, `Jmax` are unsigned 32-bit integers, and `Jmin <= Jmax`.
- Padding sizes:
  - `S1` is at most 1552, `S2` at most 1608, `S3` at most 1636 and `S4`
    at most 32.
  - `S1 + 56 != S2`.
- `H1` to `H4`:
  - each is a value or a `low-high` range within 0..4294967295;
  - the four must not overlap;
  - an absent `Hn` counts as the engine default `n`.
- `I1` to `I5`:
  - each is a chain of `<tag …>` elements;
  - the allowed tags are `b`, `t`, `r`, `rc`, `rd`, `d`, `ds` and `dz`.

The Core is stricter than 3x-ui in these places:
- `Jc`, `Jmin`, `Jmax`, `S1` and `S2` are required.
- Values are canonicalised (`04` becomes `4`).
- An empty `I` value must be omitted.
- `I` values are at most 1024 characters, printable ASCII only, without
  `<`, `>` (inside a tag) or `#`. `#` would start a comment in a
  configuration file.

### Peer findings that bind the Agent design

1. **Always send the public key.** If a client is added with no key at all,
   3x-ui generates a private key, stores it and returns it.
2. **One malformed key or PSK freezes the whole inbound** (the poison pill).
   The API accepts it, but every later reconcile of that inbound fails, so
   no add or delete takes effect until it is removed. The Core only ever
   sends 32-byte keys (`device_keys`, CHECK). The Agent must still check
   them before calling 3x-ui, and should alert on `reconcile failed` events.
3. **Duplicate public keys are not detected.** 3x-ui merges them into one
   device peer. The Core prevents this: device keys are globally unique
   (`device_keys_public_key_uq`), and the Agent should check too.
4. **Address placement.**
   - Addresses outside the inbound subnet are **silently replaced** on add
     and ignored on update, with `success:true`. The Agent must read back
     `tunnelAllowedIPs` and fail the command if it differs.
   - The Core refuses to place peers on a node whose pool differs from the
     reported subnet.
   - Addresses inside the subnet are honoured; overlaps are rejected.
   - 3x-ui would allocate from `.2` itself. The Core always assigns the
     address, so this default is not relied on.
5. **Updates replace the whole client.** An update is a full replace:
   omitting `enable` disables the client, and an empty PSK does not clear it.
6. **Every peer-set change resets all sessions on the inbound.** 3x-ui uses
   `replace_peers`. The measured client outage was 0–28 s, plus an Xray
   restart within 30 s.
   - This is a property of 3x-ui v3.10.0 that the Core cannot fix.
   - Measured again with a real tunnel: about 15 s per change, the same for a
     bulk change of ten clients as for one. A disconnect therefore keeps the
     peer, idle peers are swept, and the Agent applies commands that arrive
     together in one bulk change
     ([ADR-0028](0028-peers-outlive-disconnect.md)).
   - See [known-limitations.md](../../roadmap/known-limitations.md).
7. **Per-client limits remove the peer.** 3x-ui's own `totalGB` and
   `expiryTime` limits remove the peer when reached. The Agent must keep
   both at 0; the Core enforces entitlements.

## Consequences

- Replacing 3x-ui (for example with direct `awg` management) changes only
  the Agent adapter.
- The Agent reports handshakes from `amneziawglogs`. That is the only
  source, because the userspace engine has no kernel interface for
  `awg show`.
- Counter resets on peer changes are expected. The `counter_epoch` field
  in the protocol exists for this. Usage accounting (a later phase) must
  bill from the persistent Xray counters, not the live device counters.
- The 3.1 obfuscation fields were kept off until a 3.1-capable official
  client was known to work. The Core accepts them since 2026-12-12; see
  the amendment below for what is and is not verified.

## Amendment: 3x-ui v3.12.0 (2026-12-06)

The Agent supports exactly one 3x-ui version, now **v3.12.0** (release
tarball sha256
`1ec662ba9339c97e827e8f6ddf6f3487421203dc95151bb587f68399416bafd2`); its
`docs/3x-ui.md` has the details. Checked against a real v3.12.0 panel in
containers, by the Agent's integration and end-to-end tests:

- **Sessions still reset on every client change.** Measured with a real
  tunnel: about 15 s without traffic for adding one client, adding ten in
  one bulk call, deleting one and deleting ten, as on v3.10.0. The release's
  in-place peer changes apply to plain WireGuard inbounds, not to
  AmneziaWG. Xray still restarts within 30 s of a change. ADR-0028's
  measures stay.
- **Updates are partial.** Fields left out of an update are kept, and some
  cannot be cleared by one (a pre-shared key). Finding 5 above no longer
  holds; the Agent recreates a client that carries anything it did not set
  (devices, forwarded ports, a pre-shared key) and reports it as drift.
- **New modes the Agent refuses.** Kernel mode (the AmneziaWG kernel module,
  whose traffic bypasses Xray's routing rules) on an inbound; a panel that
  manages other 3x-ui nodes, or holds an API token that would let another
  panel manage it. Inbounds of remote nodes are ignored. RouteVPN must be
  the panel's only manager.
- **Tighter parameter bounds.** v3.12.0 refuses `Jc` above 128, `Jmin` and
  `Jmax` above 65535, and `I1`–`I5` chains that build more than 65535 bytes
  (read in the source diff of `internal/amneziawg/params.go` between the
  tags). The Core now enforces the `Jc`, `Jmin` and `Jmax` bounds too; the
  chain size is left to the engine, which refuses such a value before the
  Agent could report it.
- **The official Linux client works with the Core's configuration.** The
  Agent's end-to-end test brings the configuration the Core issues up with
  the official AmneziaWG tools (amneziawg-go v3.1.20261116, awg-quick from
  amneziawg-tools v3.1.20260812, built from the upstream sources), with only
  the device's private key added. It completes a handshake, moves 2 MiB,
  and stops passing traffic once the connection is revoked. In the Agent's
  CI (2026-12-06, a kernel with IPv6) the file was used exactly as issued;
  where the test kernel has no IPv6, the IPv6 address and route are left
  out of the file, and the test says so. The official Amnezia apps (Android, iOS, Windows,
  macOS) are **not** verified.
- **Device failures are logged, not reported.** The API still has no
  per-inbound device state, but `server/amneziawglogs` returns the panel's
  AmneziaWG log lines, and 3x-ui logs every failed attempt to bring a
  device up or apply its clients (every 10 s). The Agent reports an engine
  whose device keeps failing in its health (DEGRADED; DOWN when all fail),
  so the Core stops scheduling on the node and reconciles it on recovery;
  checked against a real panel. A port already taken when an inbound's
  first client is added is not always logged: the device can start
  without listening on it. That case stays undetected.

## Amendment: AmneziaWG 3.1 fields (2026-12-12)

The operator runs 3x-ui inbounds with the AmneziaWG 3.1 fields and reports
that their client configurations work in the official apps. So the Core
now accepts them in `EngineInfo.params` and writes them into client
configurations.

- **Fields and form.** Each is optional and uses its configuration-file
  key:
  - `HeaderProtectionKey`;
  - `ContentPaddingAddition`;
  - `RekeyAfterTime`, `RekeyTimeout`, `RejectAfterTime`,
    `KeepaliveTimeout`, `MaxHandshakeAttempts`;
  - `RandomTrailers`, `DisableCookies`.

  They follow `I5` in a configuration, in this order, which is the order
  3x-ui v3.12.0 writes them (`internal/sub/service.go`,
  `amneziaWGConfigText`). The two switches are written as `on`, as 3x-ui
  writes them.
- **Rules.** They are taken from 3x-ui v3.12.0
  (`internal/amneziawg/params.go`, `ValidateObfuscation`, read at tag
  commit `0ed4e0355cf1`) and amneziawg-go v3.1.20261116 (`device/uapi.go`):
  - `HeaderProtectionKey` is the standard base64 form of 32 bytes, not all
    zeros (amneziawg-go reads the zero key as "off"). With it, `S1` to `S4`
    must each be at least 12, as amneziawg-go requires.
  - `ContentPaddingAddition` is a value or a `low-high` range within
    0..4294967295.
  - The five timing fields are values or ranges within 1..4294967295 (zero
    would switch the timer off).
  - The largest `RekeyAfterTime` must be below the smallest
    `RejectAfterTime`. An absent one counts as WireGuard's own 120 or 180
    seconds.
  - `RandomTrailers` and `DisableCookies` are `on` or `off`; `off` is the
    engine default and is not written.
- **Where the Core is stricter than 3x-ui.**
  - Ranges are written without spaces; 3x-ui removes them on saving.
  - A key with a line break is refused; base64 decoding would skip it.
  - Values are canonicalised as for the other fields (`05-5` becomes `5`).
- **The node probe** applies the fields to its own amneziawg-go device
  (the key in hex, the switches as booleans). Its tests complete a real
  handshake and an HTTP request with a full 3.1 set, and fail to connect
  when only the header protection key differs.
- **Changing them breaks existing configurations.** Every client of an
  inbound must have the same values. Turning the fields on, or changing
  them, on an inbound with customers means that all of them need a new
  configuration. The Core does not warn about this yet; moving these
  settings into the Core is planned.
- **Rolling upgrades.** A Core older than this change refuses a heartbeat
  with these fields, which takes the node out of scheduling. Turn them on
  only after every `nodegw` instance runs this version.
- **Not verified by the project.** The official Amnezia apps (Android, iOS,
  Windows, macOS) with the 3.1 fields are verified only by the operator's
  report, not by a test here or in the Agent. The Agent's end-to-end test
  with the official Linux tools has not been run with them yet.

## Alternatives considered

- **Core calls 3x-ui directly:** exposes panel credentials and the
  management API across the network, and couples the domain to 3x-ui.
  Rejected.
- **Skip 3x-ui and manage AWG directly from day one:** viable fallback, but
  3x-ui was mandated by the product requirements.
