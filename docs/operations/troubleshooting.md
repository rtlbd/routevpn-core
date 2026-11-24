# Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Process exits with code 2 and logs `configuration error` | Invalid or missing environment variables. All problems are listed in the message. | Fix them per [configuration.md](configuration.md) |
| `set POSTGRES_PASSWORD in .env` from compose | No `.env` | `./scripts/gen-dev-env.sh` |
| `dependency not available yet` repeated, then exit | PostgreSQL or Valkey unreachable within `STARTUP_DEPENDENCY_TIMEOUT` | Check the containers and credentials. Passwords inside `DATABASE_URL` must be URL-safe. |
| Worker exits: `database schema version X is behind required version Y; run migrations` | New image, migrations not applied | `docker compose run --rm migrate /app/migrate up` |
| API `/readyz` 503 with `"schema":"fail"` | Same as above | Same as above |
| API `/readyz` 503 with `"valkey":"fail"` | Valkey down or wrong password | `docker compose logs valkey`. The API log line `readiness check failed` carries the error detail. |
| Nginx `Restarting` | Config error | `docker compose logs nginx`. Test with `nginx -t` (see `make` / CI). |
| All clients share one IP in logs and rate limits | A proxy in front of Nginx is not configured as trusted | Configure the Nginx `realip` module for that proxy, or `HTTP_TRUSTED_PROXIES` if the API is reached directly |
| 429 from Nginx during load tests | Edge limit of 20 r/s per IP | Expected. Adjust `limit_req_zone` for test environments only. |
| `migrate down` refused | `APP_ENV=production` guard | Take a backup, then rerun with `--confirm` |
| Jobs stuck `running` | Worker died. The lease has not expired yet (timeout + grace). | Wait for the reaper (`WORKER_REAPER_INTERVAL`). Check `locked_until`. |
| Integration tests skipped | `ROUTEVPN_TEST_*` not set | `make test-integration` (starts dependencies via compose) |
| `docker build` fails behind a TLS-inspecting proxy | Build containers do not trust the proxy CA | Build on a runner without TLS interception, or provide the CA to the build (`--build-context` plus a CA layer in a local Dockerfile variant). Do not disable verification. |
