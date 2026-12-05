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
- `cryptoutil` — AES-256-GCM `EncryptString`/`DecryptString` (random nonce, base64), `NormalizeEncryptionKey` (32 raw bytes or base64 of 32 bytes).
- `imapx` — the go-imap v2 client wrapper; see **IMAP** below.
- `imapfake` — the in-process IMAP server for tests; see **IMAP** below.
- `accounts` — mailbox accounts: `Input.Validate` (normalises in place: trimmed name/host, port 993 and security `tls` by default, merged folder duplicates), `Store` (every method scoped by user; passwords AES-GCM-encrypted with `ENCRYPTION_KEY`, `Credentials` decrypts, `ErrUndecryptable` when the key changed, `ErrNotIMAP` for import accounts; `Update` keeps the stored password only for the same host (case-insensitive), port, security and username, else `ErrPasswordRequired`), `Handler` (CRUD, `POST /accounts/test`, `POST /accounts/folders` with a 30 s timeout; `422` with the `imapx` code; the stored password is filled in only for the stored connection (`sameConnection`), else `400 password_required` before any connection). The JSON of an account never has a password field, only `hasPassword`. Logs carry account IDs and codes only.
- `server` — wiring and routes (`buildApp` → `app{handler, patterns, start, background}`), `/healthz`, `/readyz` (data dir writable: creates and removes a file in `DATA_DIR/tmp`), `/metrics`, `/api/version`, the SPA (`STATIC_DIR`, falls back to `index.html`, sends a `Content-Security-Policy` header on every file), graceful shutdown.

**Config:** see `.env.example` and `docs/self-hosting.md`. `ENCRYPTION_KEY` is required and must be 32 bytes or base64 of 32 bytes (`Config.EncryptionKeyBytes` holds the decoded key). `PORT` 1..65535, `LOG_FORMAT` `text|json`, `LOG_LEVEL` `debug|info|warn|error`, `JWT_SECRET` required and at least 32 bytes, `AUTH_RATE_LIMIT` ≥ 0, `AUTH_RATE_WINDOW` > 0; anything else fails at startup. `REGISTRATION_ENABLED` is parsed into `config.Registration`: unset = `RegistrationFirstUser`, a `strconv.ParseBool` true = `RegistrationOpen`, false = `RegistrationClosed`.

**Routes and auth:** public `POST /api/v1/auth/register` and `POST /api/v1/auth/login` (both behind `middleware.RateLimitPerIP`, 429 `rate_limited`), `GET /api/v1/auth/config`. Everything else under `/api/v1/` goes through `middleware.Auth` (JWT with token-version check against `auth.Store`; the user ID is in the context, `middleware.GetUserID`) into `apiMux`, which records every pattern for `TestEveryAPIRouteRequiresAuth`. Register new protected routes on `apiMux` so the test covers them.

**Storage schema** (migrations in `internal/db/migrations/NNNN_name.sql`, numbered without gaps, applied in one immediate transaction, version in `PRAGMA user_version`; never edit a released migration, add a new one):

- `users(id TEXT PK (UUID), email TEXT UNIQUE COLLATE NOCASE, password_hash, token_version INTEGER, created_at INTEGER unix seconds)` (`0001_users.sql`)
- `accounts(id TEXT PK (UUID), user_id → users ON DELETE CASCADE, kind 'imap'|'import', name, enabled, host, port, security ''|'tls'|'starttls'|'none', username, password_enc (base64 AES-GCM, '' for import accounts), folders_json ([{name, includeSubfolders}]), created_at, updated_at)`, index `(user_id, name)` (`0002_accounts.sql`)

**Server timeouts** (`newHTTPServer`): `ReadHeaderTimeout` 10 s, `ReadTimeout` 5 min, `IdleTimeout` 2 min, no `WriteTimeout` (large downloads).

**Shutdown:** `app.background` is the `*sync.WaitGroup` of everything that may still write after a request ended. `Server.serve` stops on SIGINT/SIGTERM with `srv.Shutdown` (10 s) or on a serve error, then cancels the background context and waits up to 15 s (`waitTimeout`).

## IMAP

`imapx` wraps `github.com/emersion/go-imap/v2` (pinned `v2.0.0-beta.9`; everything IMAP goes through this package so a later library swap touches one place).

- `Dialer{RootCAs, DialTimeout (15 s), GreetingTimeout (15 s)}.Connect(ctx, ConnParams)`: `net.Dialer.DialContext`, then implicit TLS (`tls.Client`, `ServerName` = host, TLS ≥ 1.2, explicit handshake), `imapclient.NewStartTLS`, or plain; greeting; `LOGIN`. Quirk: the client's read loop sets its own deadlines (30 s per response, 5 min per literal) and overrides conn deadlines, so the greeting timeout and `ctx` close the connection with `time.AfterFunc`/`context.AfterFunc` instead. `ctx` stays bound to the session after `Connect` (cancel aborts any read).
- Errors are `*imapx.Error{Code, Err}`; `Error()` is only `imap: <code>`, the cause (which may hold server text) must never be logged. Codes: `auth_failed` (tagged `NO` to `LOGIN`), `connect_failed` (dial/DNS), `tls_failed` (handshake, certificate, STARTTLS refused), `timeout`, `protocol_error`, `folder_missing` (used by backups). `imapx.Code(err)` reads the code.
- `Session.Folders()`: `LIST "" "*"` (with `RETURN (STATUS (MESSAGES))` only when the server has `LIST-STATUS`), at most `MaxFolders` (5000) entries (`Truncated` reports a full list; callers log a count-only warning), sorted; names decoded from modified UTF-7 by the library (`Entwürfe` ↔ `Entw&APw-rfe`); `Selectable` false for `\Noselect`/`\NonExistent`; special-use attributes lower-cased without the backslash.
- `Resolve(folders, selections)`: the selection itself when selectable plus, with `IncludeSubfolders`, every selectable folder starting with name + the folder's delimiter; `INBOX` matches case-insensitively; a selection that yields nothing is returned as missing.
- Known go-imap/IMAP quirk for later steps: `UID SEARCH UID n:*` returns the highest UID even when it is below `n`; filter results client-side.

`imapfake` (a normal package, used by tests of several packages): `New(t, WithMode(TLS|StartTLS|Plain), WithDelimiter, WithUser, WithListStatus)` starts an `imapserver` on `127.0.0.1:0` with a self-signed certificate (`RootCAs()`), folders in memory (`AddFolder(name, uidValidity, attrs...)`, `Append`, `AppendGenerated(folder, size, gen)` for streamed large bodies, `Remove`, `SetUIDValidity` renumbering from 1, `Flags`), fault injection (`DropAfterBodies(n)` closes the connection after n more full bodies, `RefuseUID(folder, uid)` answers `NO` to any body FETCH that reaches it), and recording: `Commands()` (verbs at session level: `LOGIN`, `LIST`, `STATUS`, `EXAMINE`/`SELECT`, `UID SEARCH`, `UID FETCH`, and every writing command, which is recorded and refused), `BodyFetches()` (full bodies served), `Wire()` (first MiB of plaintext traffic). Non-peek body fetches set `\Seen` like a real server. Every `NO` contains `imapfake.ServerText`, so tests can assert that server text never reaches responses or logs.

## Testing

- `server/app_test.go`: `newTestApp(t, opts...)` wires the full handler on a `t.TempDir()` data dir and database; `a.request(t, method, path, token, body)` runs a request through the whole middleware chain; `a.register(t, email)` returns the user and a token; `expectStatus`, `expectError(status, code)`, `decode`. Options: `withConfig(func(*config.Config))`, `withServer(WithIMAPDialer(...))`, `withLogger`; `captureLogs()` gives a concurrency-safe debug logger for canary tests; `a.db` is the app's database. `accounts_test.go` has `newIMAPApp(t, fakeServer)` (dialer trusting the fake, open registration).
- Privacy: tests that handle private data use canaries and assert they never reach the logs (see the root `AGENTS.md`).
