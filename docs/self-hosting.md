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
| `ENCRYPTION_KEY` | required | Key for the stored mailbox passwords (AES-256-GCM): 32 bytes, or base64 of 32 bytes. Generate with `openssl rand -base64 32` |
| `REGISTRATION_ENABLED` | unset | Unset: sign-up is open until the first user exists. `true`: always open. `false`: always closed |
| `AUTH_RATE_LIMIT` | `10` | Login and sign-up requests per client IP and window; `0` disables the limit |
| `AUTH_RATE_WINDOW` | `1m` | Window of the rate limit (Go duration, positive) |
| `TRUST_PROXY` | `false` | Take the client IP from `X-Real-IP` / `X-Forwarded-For`. Only enable behind a reverse proxy that sets these headers |

## Health and metrics

- `GET /healthz` — the process is up.
- `GET /readyz` — the database answers and the data directory is writable.
- `GET /metrics` — Prometheus metrics.

## Secrets

Create the two required secrets once and keep them in `.env` next to `compose.yml` (readable only by you):

```sh
umask 077
printf 'JWT_SECRET=%s\nENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -base64 32)" > .env
```

`ENCRYPTION_KEY` encrypts the mailbox passwords in the database. Keep it with your backups: without it the stored passwords cannot be decrypted, and every mailbox has to get its password entered again (the API answers `credentials_unreadable`). Mail itself is not encrypted by Postfach; use disk encryption for that.

## Mailboxes

Mailboxes are added in the web UI under "Mailboxes". Postfach only reads from them.

- **Security:** `TLS` (implicit TLS, usually port 993) is the default and recommended. `STARTTLS` (usually port 143) upgrades a plain connection. `None` sends the password and all mail unencrypted and is only for a trusted network. Certificates are always verified; self-signed server certificates are not supported.
- **Gmail:** use `imap.gmail.com`, port 993, TLS, and an [app password](https://myaccount.google.com/apppasswords) (needs 2-step verification and IMAP enabled in the Gmail settings).
- "Test connection" and "Load folders" make the server open a connection to the host and port entered by a signed-in user. With registration closed after the first user, that is only you.
