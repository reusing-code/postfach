# Self-hosting

Postfach runs as one container. Build the image with `task build` (tag `postfach`) and start it with `docker compose up -d` (or `task up`). Data lives in the named volume mounted on `/app/data`.

## Configuration

All settings are environment variables, validated at startup. An invalid value stops the server with a message naming the variable (never its value).

| Variable | Default | Meaning |
|----------|---------|---------|
| `PORT` | `8080` | HTTP port (1..65535) |
| `DATA_DIR` | `./data` (`/app/data` in the image) | Database and message files |
| `LOG_FORMAT` | `text` (`json` in the image) | `text` or `json` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ENVIRONMENT` | `development` (`production` in the image) | Free-form label for the startup log |
| `CORS_ORIGIN` | unset | Allowed origin for cross-origin requests (only for development) |
| `STATIC_DIR` | unset (`/app/static` in the image) | Directory of the built frontend; unset serves the API only |
| `JWT_SECRET` | required | Secret for signing login tokens, at least 32 bytes. Generate with `openssl rand -hex 32`. Changing it signs everyone out |
| `REGISTRATION_ENABLED` | unset | Unset: sign-up is open until the first user exists. `true`: always open. `false`: always closed |
| `AUTH_RATE_LIMIT` | `10` | Login and sign-up requests per client IP and window; `0` disables the limit |
| `AUTH_RATE_WINDOW` | `1m` | Window of the rate limit (Go duration, positive) |
| `TRUST_PROXY` | `false` | Take the client IP from `X-Real-IP` / `X-Forwarded-For`. Only enable behind a reverse proxy that sets these headers |

## Health and metrics

- `GET /healthz` — the process is up.
- `GET /readyz` — the database answers and the data directory is writable.
- `GET /metrics` — Prometheus metrics.
