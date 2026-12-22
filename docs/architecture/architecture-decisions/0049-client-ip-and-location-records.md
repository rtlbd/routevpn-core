# ADR-0049: Recording where a customer signs in and connects from

- **Status:** Accepted (owner decision, 2026-12-22)
- **Date:** 2026-12-22
- **Supersedes in part:** [ADR-0040](0040-location-and-health-aware-auto.md) §2
  ("the client's address and location may be used for this decision only,
  never stored or logged"). Everything else in ADR-0040 stands.
- **Migrations:** `00069_client_location`, `00070_client_location_validate`

## Context

Staff want to see, in the audit log, on a user's sessions and devices,
and in a per-device connect history, where a customer signs in and
connects from. The customer should see the same for their own account.
Before this ADR the Core stored the client address (`audit_logs.client_ip`,
`user_sessions.ip`) but no country or city, and nothing on a device or a
connect. Location reached the API only for the Auto placement of
`POST /api/v1/vpn/connect`, and ADR-0040 §2 forbade keeping it.

Facts this rests on (verified in the code and Cloudflare's documentation):

- Production accepts connections only from Cloudflare's ranges, and Nginx
  takes the client address from `CF-Connecting-IP`
  (`configs/nginx/site-https.conf.template`, ADR-0036). The API then
  resolves it through `HTTP_TRUSTED_PROXIES` (`middleware.ClientIP`).
- Nginx passes Cloudflare's location headers through unchanged. The
  "Add visitor location headers" managed transform sends `cf-ipcity`,
  `cf-ipcountry`, `cf-iplatitude` and `cf-iplongitude` (among others);
  IP geolocation alone sends `cf-ipcountry`. Cloudflare converts
  non-ASCII values to UTF-8.
- A device with its tunnel up calls the API through its node, so
  Cloudflare reports the node's location (ADR-0040 §2). The Core knows
  the nodes' public addresses (`vpn.NodeAddresses`).
- Resellers have no endpoint that returns a customer's devices, sessions
  or audit entries.

## Decision

1. **The request origin.** A middleware in the API resolves, once per
   request and before any transaction, the request's *origin*: the client
   address, whether it is one of our nodes' addresses (`via_node`), and the
   Cloudflare-reported country, city and point. The node address check
   uses only the address set already loaded: a background loop owned by
   the API process reloads it (`NodeAddressTTL`), so the check never waits
   on DNS. Until the first load completes the origin's location is
   dropped (treated as through a node), never guessed.
2. **What is recorded.** The address is recorded as before. Country, city
   and point are recorded only when the origin is not through a node.
   A Tor exit (`T1`), `XX`, a malformed value, or a city that is not valid
   UTF-8, is longer than 100 characters or contains control characters is
   dropped (the field is `NULL`). Values are labelled "as reported by
   Cloudflare" wherever they are shown.
3. **Where.**
   - `audit_logs`: `client_country`, `client_city` on every new record.
   - `user_sessions`: the sign-in location, and the latest address and
     location, refreshed with `last_seen_at` (at most every 5 minutes). A
     request through a node updates `last_ip` and keeps the location.
   - `devices`: the last address, whether it came through a node, and the
     last known country, city and point (latitude and longitude rounded
     to 0.1°, about 11 km), on every successful connect.
   - `device_connections`: one row per successful connect (address,
     `via_node`, country, city, requested region, scope, the node and
     region that answered). Failed connects are not recorded.
4. **Audit chain.** `audit_logs.hash_version` says which canonical form a
   record's hash covers. Existing records are version 1 and are verified
   as before. Records written from this release on are version 2, whose
   canonical form adds `client_country` and `client_city`. The verifier
   chooses the form by the stored version. Migration 00069's Down refuses
   while version-2 records exist.
5. **Who sees it.**
   - Staff: the audit log (`audit:read`), a user's sessions
     (`sessions:read`), devices and connect history (`devices:read`).
   - The customer: their own sessions, devices and connect history.
   - Resellers: nothing. No reseller response embeds a device, session or
     connect view; negative tests keep it so.
   - The point is never returned by the API; it only steers placement.
   - Sign-in notice e-mails keep the address only; no city is added.
6. **Retention.** `device_connections` rows and a device's last address
   and location are removed after `RETENTION_DEVICE_CONNECTIONS_DAYS`
   (default 180, minimum 7). Sessions keep their current rule (pruned 30
   days after they end). Audit records are kept, as every audit record is;
   their country and city stay with them. Deleting an account removes its
   connect history and clears its devices' address and location; its
   audit records stay (append-only).
7. **Auto with the tunnel up.** When an Auto connect has no recordable
   location (the request came through a node), placement uses the
   device's last known point when it is at most 7 days old, else its last
   known country's centroid when that is at most 7 days old, else no
   location (ADR-0040 as before). This applies to session and fleet
   placement alike.
8. **Logs and metrics.** The location is still never written to
   application logs, traces or metric labels. `geo.Client` keeps redacting
   itself.

## Consequences

- Staff can see where an account signs in and connects from, and spot a
  sign-in from an unexpected country, without a GeoIP database.
- Auto keeps choosing a nearby node after the tunnel is up.
- The Core now holds location data about customers. The privacy text that
  said "used once and not stored" must change, and the data is personal
  data: it is shown only to its owner and to staff with the permissions
  above, kept for a bounded time (except in the audit log), and erased
  with the account (except in the audit log).
- Spoofed location headers would be stored. Production accepts only
  Cloudflare's connections and Cloudflare sets these headers; a
  development stack without Cloudflare accepts whatever a client sends.
- Writes: one more row per connect and a slightly wider session update;
  no extra query on an ordinary API request.

## Alternatives considered

- **Keep ADR-0040 §2 and show only the address.** Rejected: the owner
  asked for the location, and an address alone needs a lookup staff do
  not have.
- **A GeoIP database in the Core.** Rejected for now: a new dependency
  and licence, and Cloudflare already provides the data. It may return
  with the Agent reporting the real WireGuard endpoint (a later change).
- **Put the location in audit metadata.** Rejected: it mixes request
  context into event data and cannot be searched or validated as a column.
- **Rehash the whole audit chain.** Rejected: it would destroy the
  evidence the chain exists to keep.
- **Record failed connects.** Rejected: most failures are already explained
  by their error, and recording them invites cheap writes.
