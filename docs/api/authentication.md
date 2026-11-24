# API Authentication

- **Status:** Design for Phase 2. In Phase 1 there are no authenticated
  endpoints. The `bearerAuth` security scheme is already declared in
  OpenAPI.

## Token model

| Token | Format | Lifetime | Storage (client) | Storage (server) |
|---|---|---|---|---|
| Access token | JWT, `alg=EdDSA` (Ed25519), `kid` header | 15 min | memory | not stored (stateless). Signing keys come from secret files. |
| Refresh token | 256-bit random, base64url, opaque | 30 days sliding, 90 days absolute | Android EncryptedSharedPreferences / Keystore | SHA-256 hash in `refresh_tokens`, with family ID and session ID |

Access token claims: `iss`, `aud` (`routevpn-api`), `sub` (user ID), `sid`
(session ID), `iat`, `nbf`, `exp`, `jti`, `roles`. Validation pins `alg`,
`iss` and `aud`, and allows 30 s clock skew.

## Flows

```mermaid
sequenceDiagram
  participant C as Client
  participant API
  participant DB
  C->>API: POST /api/v1/auth/login {email, password, device_info}
  API->>DB: verify Argon2id hash, lockout check, create session + refresh family
  API-->>C: {access_token, refresh_token, expires_in}
  C->>API: POST /api/v1/auth/refresh {refresh_token}
  API->>DB: lookup by hash (FOR UPDATE)
  alt token current
    API->>DB: mark used, insert successor (same family)
    API-->>C: new access + refresh tokens
  else token already used (reuse)
    API->>DB: revoke entire family + session, audit "refresh_token_reuse"
    API-->>C: 401 unauthenticated
  end
```

- Logout revokes the session's refresh family.
- Password change revokes all sessions except the current one.
- Account suspension blocks refresh immediately. Existing access tokens die
  within 15 minutes. For high-risk actions, the API additionally checks
  account status in the database.

See [security/token-security.md](../security/token-security.md) for key
management and rotation.
