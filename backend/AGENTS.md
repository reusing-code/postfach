# AGENTS.md

This file provides guidance to AI coding agents when working with code in this repository.

## Documentation maintenance

Follow the [repository documentation guidance](../AGENTS.md#documentation-maintenance). Keep backend architecture and storage details here; update the [REST API reference](../docs/api.md) when an endpoint changes and [self-hosting](../docs/self-hosting.md) when a setting changes.

## Commands

- `task dev` — Start with Air (live reload, `serve`), sets `CORS_ORIGIN` for the frontend dev server
- `task clean-db` — Delete the local dev data directory (`./data`)
- `task build` — Build the binary `./postfach`
- `task test` — Run tests
- `task lint` — Run golangci-lint (warns if the installed version differs from `.tool-versions`)

## Architecture

Go 1.27+ stdlib `net/http` with method+pattern routing. One binary, `postfach` (`cmd/postfach`): no arguments or `serve` starts the server; any other argument prints the usage on stderr and exits 2.

Packages under `internal/`:

- `config` — env config (`caarlos0/env`), validated at startup. Errors name the variable but never its value (`sanitize` maps the library's errors to `invalid value for PORT` / `PORT is required`).
- `version` — build info (`-ldflags -X`), `GET /api/version`.
- `httputil` — JSON helpers: `WriteJSON`, `ReadJSON` (1 MiB, unknown fields refused), `Decode[T]` (read + `Validate()`), `PathUUID`, `Error` (`{"error"}`), `WriteError` (`{"error","code"}`), 413 `body_too_large`.
- `middleware` — `RequestID`, `Recovery`, `Metrics` (Prometheus HTTP metrics labelled by route pattern), `Logging` (method, path without query string, status, duration, request ID), `SecurityHeaders` (`nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`), `CORS`, `MaxBody`. Chain order: RequestID → Recovery → Metrics → Logging → SecurityHeaders → CORS.
- `db` — `Open(ctx, path)` opens `DATA_DIR/postfach.db` (modernc.org/sqlite, pure Go) with WAL, `busy_timeout(30000)`, `foreign_keys(1)`, `synchronous(NORMAL)` and `_txlock=immediate` (every transaction takes the write lock up front, so a second process waits instead of failing), max 8 connections, and applies the embedded migrations. `InTx` runs a function in a transaction (rollback on error or panic). Sentinels `ErrNotFound`, `ErrConflict`; `IsUniqueViolation`.
- `auth` — users `Store` (`Create`, `ByEmail`, `ByID`, `HasUsers`, `TokenVersion`, `SetPassword` which bumps the token version) and `Handler` (register, login, config, me, password change). bcrypt (default cost), passwords 8..72 bytes, emails trimmed 3..254 bytes with one `@`. JWT HS256, 7 days, `sub` = user ID, `tv` = token version. An unknown email is compared against a dummy hash so login timing does not reveal it. Logs only user IDs and errors.
- `server` — wiring and routes (`buildApp` → `app{handler, patterns, start, background}`), `/healthz`, `/readyz` (data dir writable: creates and removes a file in `DATA_DIR/tmp`), `/metrics`, `/api/version`, the SPA (`STATIC_DIR`, falls back to `index.html`, sends a `Content-Security-Policy` header on every file), graceful shutdown.

**Config:** see `.env.example` and `docs/self-hosting.md`. `PORT` 1..65535, `LOG_FORMAT` `text|json`, `LOG_LEVEL` `debug|info|warn|error`, `JWT_SECRET` required and at least 32 bytes, `AUTH_RATE_LIMIT` ≥ 0, `AUTH_RATE_WINDOW` > 0; anything else fails at startup. `REGISTRATION_ENABLED` is parsed into `config.Registration`: unset = `RegistrationFirstUser`, a `strconv.ParseBool` true = `RegistrationOpen`, false = `RegistrationClosed`.

**Routes and auth:** public `POST /api/v1/auth/register` and `POST /api/v1/auth/login` (both behind `middleware.RateLimitPerIP`, 429 `rate_limited`), `GET /api/v1/auth/config`. Everything else under `/api/v1/` goes through `middleware.Auth` (JWT with token-version check against `auth.Store`; the user ID is in the context, `middleware.GetUserID`) into `apiMux`, which records every pattern for `TestEveryAPIRouteRequiresAuth`. Register new protected routes on `apiMux` so the test covers them.

**Storage schema** (migrations in `internal/db/migrations/NNNN_name.sql`, numbered without gaps, applied in one immediate transaction, version in `PRAGMA user_version`; never edit a released migration, add a new one):

- `users(id TEXT PK (UUID), email TEXT UNIQUE COLLATE NOCASE, password_hash, token_version INTEGER, created_at INTEGER unix seconds)` (`0001_users.sql`)

**Server timeouts** (`newHTTPServer`): `ReadHeaderTimeout` 10 s, `ReadTimeout` 5 min, `IdleTimeout` 2 min, no `WriteTimeout` (large downloads).

**Shutdown:** `app.background` is the `*sync.WaitGroup` of everything that may still write after a request ended. `Server.serve` stops on SIGINT/SIGTERM with `srv.Shutdown` (10 s) or on a serve error, then cancels the background context and waits up to 15 s (`waitTimeout`).

## Testing

- `server/app_test.go`: `newTestApp(t, opts...)` wires the full handler on a `t.TempDir()` data dir and database; `a.request(t, method, path, token, body)` runs a request through the whole middleware chain; `a.register(t, email)` returns the user and a token; `expectStatus`, `expectError(status, code)`, `decode`.
- Privacy: tests that handle private data use canaries and assert they never reach the logs (see the root `AGENTS.md`).
