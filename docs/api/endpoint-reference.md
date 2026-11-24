# Endpoint Reference

Every implemented endpoint, with examples. The machine-readable contract is
[openapi.yaml](openapi.yaml). `TestOpenAPICoversRoutes` fails if the router
and the spec disagree.

## Implemented (Phase 1)

### `GET /healthz` — liveness

Public: yes (through Nginx). Auth: none.

```http
GET /healthz HTTP/1.1
Host: api.routevpn.example
```

```http
HTTP/1.1 200 OK
Content-Type: application/json
Cache-Control: no-store
X-Request-ID: 286a0563953b490715ac106be32fab1b

{"status":"ok"}
```

### `GET /readyz` — readiness

Public: **no**. Nginx returns 404 for it. It is reachable on the API's public
listener inside the private network and on the ops listener (`:9091`).
Auth: none.

```http
HTTP/1.1 200 OK
{"status":"ready","checks":{"database":"ok","schema":"ok","valkey":"ok"}}
```

```http
HTTP/1.1 503 Service Unavailable
{"status":"not_ready","checks":{"database":"ok","schema":"ok","valkey":"fail"}}
```

```http
HTTP/1.1 503 Service Unavailable
{"status":"draining"}
```

### `GET /metrics` — Prometheus metrics (ops listener only)

Not part of the public API and not in OpenAPI. Served only on `OPS_ADDR`.
Contents: [modules/monitoring.md](../modules/monitoring.md#metrics).

### Unmatched routes

Any other path returns the error envelope:

```http
GET /api/v1/users HTTP/1.1

HTTP/1.1 404 Not Found
{"error":{"code":"not_found","message":"resource not found","request_id":"39ca921df8bf26cf168797f5035e6e05"}}
```

A known path with the wrong method returns 405 `method_not_allowed`.

## Planned endpoints

Listed per module in `docs/modules/*.md` ("API surface"). Each gets full
request and response examples here when implemented.

| Prefix | Module | Phase |
|---|---|---|
| `/api/v1/auth/` | auth | 2 |
| `/api/v1/profile/`, `/api/v1/users/` | users | 2 |
| `/api/v1/admin/` | admin-rbac + all admin surfaces | 2+ |
| `/api/v1/plans/`, `/api/v1/subscriptions/` | plans, subscriptions | 3 |
| `/api/v1/devices/` | devices | 3 |
| `/api/v1/vpn/servers/` | nodes | 4 |
| `/api/v1/vpn/connect/`, `/api/v1/vpn/disconnect/` | vpn-provisioning | 5 |
| `/api/v1/vpn/sessions/` | sessions | 5 |
| `/api/v1/vpn/statistics/`, `/api/v1/usage/` | usage | 6 |
| `/api/v1/payments/`, `/api/v1/transactions/` | payments, billing | 6 |
| `/api/v1/vouchers/` | vouchers | 6 |
| `/api/v1/reseller/` | reseller | 6 |
| `/api/v1/notifications/` | notifications | 6 |
