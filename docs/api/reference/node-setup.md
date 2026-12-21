<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Node setup

Endpoints a server being set up as a VPN node calls (ADR-0030): the setup
script, and with the node's enrolment token, its settings and the Agent
release.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/node-setup/script` | [The node setup script](#the-node-setup-script) |
| `GET` | `/api/v1/node-setup/manifest` | [The settings of the node being set up](#the-settings-of-the-node-being-set-up) |
| `GET` | `/api/v1/node-setup/files/{name}` | [A file of the Agent release](#a-file-of-the-agent-release) |

## The node setup script

`GET /api/v1/node-setup/script`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `nodeSetupScript` |

Public. The POSIX shell script the setup command runs as root on a new
server (ADR-0030). It holds the Core's public URL, its node gateway address
and its root CA certificate, nothing secret; the setup token is its argument.

### Example request

```bash
curl -sS -X GET "$API/api/v1/node-setup/script"
```

### Example response

`200 OK` (`text/x-shellscript`): The script.

### Errors

| Status | When |
|---|---|
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The settings of the node being set up

`GET /api/v1/node-setup/manifest`

| | |
|---|---|
| Authentication | Node setup token (`Authorization: Bearer <token>`), issued with the setup command |
| Operation ID | `nodeSetupManifest` |

The node's settings as `KEY=VALUE` lines: `NODE_ID`, `KIND` (`standard` or
`fleet`), `VPN_PORT`, `IPV4_POOL` and `EXPIRES_AT`; for `fleet`,
`FLEET_SUBNET=10.200.0.0/16` instead of `IPV4_POOL`. Authorised by the
node's enrolment token (`Authorization: Bearer rvn_enrol_...`), which
this does not consume.

### Example request

```bash
curl -sS -X GET "$API/api/v1/node-setup/manifest" \
  -H "Authorization: Bearer $SETUP_TOKEN"
```

### Example response

`200 OK` (`text/plain`): The settings.

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## A file of the Agent release

`GET /api/v1/node-setup/files/{name}`

| | |
|---|---|
| Authentication | Node setup token (`Authorization: Bearer <token>`), issued with the setup command |
| Operation ID | `nodeSetupFile` |

One file of the Agent release in `NODE_SETUP_AGENT_DIR`. The AmneziaWG
files (`amneziawg-go-linux-*`, `routevpn-awg@.service`,
`routevpn-netbase.service`, `routevpn-awg-helper.sh`,
`routevpn-awg.tmpfiles.conf`) are for `fleet` setups (Agent v0.3.1 or
later), and only a `fleet` node's token gets them (404 otherwise); 503
when the requested one is missing from the release. Authorised by the
node's enrolment token, which this does not consume.
Supports `Range`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `name` | path | enum: `SHA256SUMS`, `install.sh`, `routevpn-agent.service`, `routevpn-agent-linux-amd64`, `routevpn-agent-linux-arm64`, `amneziawg-go-linux-amd64`, `amneziawg-go-linux-arm64`, `routevpn-awg@.service`, `routevpn-netbase.service`, `routevpn-awg-helper.sh`, `routevpn-awg.tmpfiles.conf` | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/node-setup/files/SHA256SUMS" \
  -H "Authorization: Bearer $SETUP_TOKEN"
```

### Example response

`200 OK` (`application/octet-stream`): The file.

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `404 Not Found` | Resource or route not found. |
| `503 Service Unavailable` | A dependency of a security control (the rate limiter) is unavailable; the request was refused rather than processed unprotected. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
