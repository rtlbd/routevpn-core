<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Operations

Liveness and readiness probes.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/healthz` | [Liveness probe](#liveness-probe) |
| `GET` | `/readyz` | [Readiness probe](#readiness-probe) |

## Liveness probe

`GET /healthz`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `getLiveness` |

Returns 200 while the process can serve HTTP. Does not check
dependencies, so a database outage never causes mass restarts.

### Example request

```bash
curl -sS -X GET "$API/healthz"
```

### Example response

`200 OK` (`application/json`): Process is alive.

```json
{
  "status": "ok"
}
```


## Readiness probe

`GET /readyz`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `getReadiness` |

Returns 200 when every dependency check passes (PostgreSQL
connectivity, schema version, Valkey). Only check names and `ok`/`fail`
are returned; failure details are logged server-side. Returns 503 with
status `draining` once graceful shutdown has begun. The public Nginx
configuration does not expose this endpoint; it is intended for
orchestrators and internal load balancers.

### Example request

```bash
curl -sS -X GET "$API/readyz"
```

### Example response

`200 OK` (`application/json`): Instance is ready to receive traffic.

```json
{
  "status": "ready",
  "checks": {
    "database": "ok",
    "schema": "ok",
    "valkey": "ok"
  }
}
```

### Errors

| Status | When |
|---|---|
| `503 Service Unavailable` | Instance must not receive traffic (dependency failure or draining). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
