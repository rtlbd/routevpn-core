# ADR-0058: Where a VPN connection comes from

- **Status:** Accepted (owner decision, 2026-12-25)
- **Date:** 2026-12-25
- **Extends:** [ADR-0049](0049-client-ip-and-location-records.md), whose
  records cover sign-ins and API requests, not the VPN connection itself
- **Migrations:** `00081_vpn_session_origin`, `00082_vpn_session_origin_validate`

## Context

ADR-0049 records where an account signs in and calls
`POST /api/v1/vpn/connect` from. The address a device's tunnel really comes
from is known only to the VPN server: a device keeps its tunnel for days,
changes networks meanwhile, and imported configurations never call
`connect`. Staff and customers want to see that address and its country on
sessions and devices.

Facts this rests on (verified in the code):

- The Agent reports peers whose latest handshake advanced every 15 s
  (`PeerHandshakes`); the Core opens and extends `vpn_sessions` from it.
- The `awg` engine's status output has the peer's `endpoint`; the Agent
  dropped it on purpose. The 3x-ui API does not return it.
- The connection does not pass Cloudflare, so nobody reports its country.

## Decision

1. **Contract.** `PeerHandshake.endpoint_ip = 6`: the address only, never
   the port. Empty when unknown. Additive: older Agents and 3x-ui nodes
   send nothing and their sessions show no address. The Agent neither logs
   it nor writes it to disk.
2. **What the Core accepts.** An IPv4 or IPv6 address (IPv4-mapped IPv6 is
   unmapped). A malformed, zoned, unspecified, loopback, multicast or
   link-local value is dropped; the handshake still counts. A node can
   report only its own peers, as before.
3. **Where it is kept.** On the session: `first_ip` and `first_country`
   when the node first reported an address for it, `last_ip` and
   `last_country` for the latest. An older or empty report never replaces a
   newer address. A device shows the address of its latest session that has
   one; nothing is copied to `devices`.
4. **Country.** Looked up in the gateway when the address is stored, in a
   compact copy of the DB-IP Lite country list built into the Core
   (`internal/ipcountry`). The customer's address is never sent to another
   service. No city: city lists are far larger and much less reliable.
   A stored country is not changed by a later list.
5. **The list.** `make ip-countries` builds it from the pinned npm package
   `@ip-location-db/dbip-country` and checks its integrity hash; the result
   is committed, so builds need no network. It is refreshed with releases.
   DB-IP Lite is CC BY 4.0: every page that shows a country from it links
   to <https://db-ip.com>, and the licence notice is kept beside the data.
6. **Who sees it.** The customer: their own sessions and devices. Staff:
   with `devices:read`, under the privilege hierarchy of ADR-0049 §5;
   otherwise the fields are null. The session list also shows the account's
   e-mail address (`users:read`) and the device's name (`devices:read`).
   Resellers: nothing through the reseller API; whoever holds a card
   number can sign in as its card account and sees what the customer sees
   (threat model A19).
7. **Retention.** The addresses and countries are cleared
   `RETENTION_DEVICE_CONNECTIONS_DAYS` (180; never forever) after the
   session ends, like ADR-0049's records, or go with the session when
   `RETENTION_VPN_SESSIONS_DAYS` is shorter. The session itself stays for
   its own window. Deleting an account clears them at once, and a handshake
   that arrives later does not bring them back; what a release from before
   this ADR left behind, the worker clears within the hour. Only a stored
   idempotent answer (`POST /devices/{id}/keys`) can hold a copy for up to
   24 hours more, as it does for `last_ip`.
8. **Logs and metrics.** Never the address or the country, as in ADR-0049
   §8.

## Consequences

- Staff can see from which network and country a device really connects.
- The Core holds one more kind of personal data; the privacy text must say
  that the VPN connection's address is kept, and for how long.
  Operators update their privacy page (App info) with this release.
- The country is an estimate. Mobile operators share addresses between
  many customers, and a customer behind another VPN shows that VPN's
  country. It is not evidence of who or where somebody is.
- The image and the gateway's memory grow by a few megabytes.

## Alternatives considered

- **An online lookup service.** Rejected: it would send customers'
  addresses to a third party.
- **MaxMind GeoLite2.** Rejected: needs an account and a licence key, and
  its terms require removing old copies.
- **A list the operator installs and updates.** Rejected (owner decision):
  one more thing to set up; monthly accuracy is not needed.
- **Look the country up when a page is read.** Rejected: the API and every
  reader would need the list, and old sessions would change their country.
- **A history of every address of a session.** Rejected: first and latest
  answer the question with less personal data.
