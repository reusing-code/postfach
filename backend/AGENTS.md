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

Go 1.27+ stdlib `net/http` with method+pattern routing. One binary, `postfach` (`cmd/postfach`): no arguments or `serve` starts the server; `import-eml --user <email> --account-label <label> <dir>` runs the importer (flags before or after the directory; exit 2 on usage errors, 1 when the import cannot start or is interrupted, else 0); anything else prints the usage on stderr and exits 2.

Packages under `internal/`:

- `config` — env config (`caarlos0/env`), validated at startup. Errors name the variable but never its value (`sanitize` maps the library's errors to `invalid value for PORT` / `PORT is required`).
- `version` — build info (`-ldflags -X`), `GET /api/version`.
- `httputil` — JSON helpers: `WriteJSON`, `ReadJSON` (1 MiB, unknown fields refused), `Decode[T]` (read + `Validate()`), `PathUUID`, `Error` (`{"error"}`), `WriteError` (`{"error","code"}`), 413 `body_too_large`.
- `middleware` — `RequestID`, `Recovery`, `NewHTTPMetrics(registry).Metrics` (Prometheus HTTP metrics labelled by route pattern), `Logging` (method, path without query string, status, duration, request ID), `SecurityHeaders` (`nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`), `CORS`, `MaxBody`. Chain order: RequestID → Recovery → Metrics → Logging → SecurityHeaders → CORS.
- `db` — `Open(ctx, path)` opens `DATA_DIR/postfach.db` (modernc.org/sqlite, pure Go) with WAL, `busy_timeout(30000)`, `foreign_keys(1)`, `synchronous(NORMAL)` and `_txlock=immediate` (every transaction takes the write lock up front, so a second process waits instead of failing), max 8 connections, and applies the embedded migrations. `InTx` runs a function in a transaction (rollback on error or panic). Sentinels `ErrNotFound`, `ErrConflict`; `IsUniqueViolation`.
- `auth` — users `Store` (`Create`, `ByEmail`, `ByID`, `HasUsers`, `TokenVersion`, `SetPassword` which bumps the token version) and `Handler` (register, login, config, me, password change). bcrypt (default cost), passwords 8..72 bytes, emails trimmed 3..254 bytes with one `@`. JWT HS256, 7 days, `sub` = user ID, `tv` = token version. An unknown email is compared against a dummy hash so login timing does not reveal it. Logs only user IDs and errors.
- `cryptoutil` — AES-256-GCM `EncryptString`/`DecryptString` (random nonce, base64), `NormalizeEncryptionKey` (32 raw bytes or base64 of 32 bytes).
- `imapx` — the go-imap v2 client wrapper; see **IMAP** below.
- `imapfake` — the in-process IMAP server for tests; see **IMAP** below.
- `accounts` — mailbox accounts: `Input.Validate` (normalises in place: trimmed name/host, port 993 and security `tls` by default, merged folder duplicates), `Store` (every method scoped by user; passwords AES-GCM-encrypted with `ENCRYPTION_KEY`, `Credentials` decrypts, `ErrUndecryptable` when the key changed, `ErrNotIMAP` for import accounts; `Update` keeps the stored password only for the same host (case-insensitive), port, security and username, else `ErrPasswordRequired`), `Handler` (CRUD, `POST /accounts/test`, `POST /accounts/folders` with a 30 s timeout; `422` with the `imapx` code; the stored password is filled in only for the stored connection (`sameConnection`), else `400 password_required` before any connection). The JSON of an account never has a password field, only `hasPassword`. Logs carry account IDs and codes only.
- `blobstore` — content-addressed message files: `Stage(r, max)` streams into `DATA_DIR/tmp/stage-*.eml` while hashing (more than `max` bytes → `ErrTooLarge`, nothing kept) and fsyncs; `Commit` renames to `messages/ab/cd/<sha>.eml` and fsyncs the directory (an existing file wins, the staged copy is removed); `Open` re-hashes the whole file first (`ErrCorrupt` on mismatch); `Path` accepts only 64 lower-case hex characters; `Remove` ignores missing files; `CleanStale(age)` removes old `stage-*` files. `WithoutSync()` for performance tests only.
- `mailparse` — `Parse(r, Limits)` never fails: streaming go-message walk (charsets via `go-message/charset`, Windows-1252 assumed for invalid 8-bit text), decoded `Message-ID` (without `<>`), `Date`, From/To/Cc/Reply-To (addresses lower-cased), RFC 2047 subject, the first `text/plain` and `text/html` outside attachments and attached messages (capped: index 1 MiB text / 4 MiB HTML), and attachments with IMAP part IDs (`1`, `1.2`, nested `message/rfc822` parts numbered below the message part), RFC 2231/2047 file names, decoded size (drained, never buffered), `Inline` for parts with a `Content-ID` that are not `attachment`. A MIME error sets `Broken` and falls back to the raw body text. `IndexText` (plain text, else `HTMLToText`), `OpenPart(r, partID, depth)` returns a part's decoded body. Fixtures in `mailparse/testdata/`.
- `archive` — `Ingester.Ingest(ctx, user, staged, Location, IngestOptions)` and `Store` (`Count`, `DeleteAccountMessages`, `RemoveUnreferencedBlobs`); see **Ingest and dedup**.
- `importer` — `Run` for `import-eml`; see **Import**.
- `server` — wiring and routes (`buildApp` → `app{handler, patterns, start, background}`), `/healthz`, `/readyz` (data dir writable: creates and removes a file in `DATA_DIR/tmp`), `/metrics`, `/api/version`, the SPA (`STATIC_DIR`, falls back to `index.html`, sends a `Content-Security-Policy` header on every file), graceful shutdown.

**Config:** see `.env.example` and `docs/self-hosting.md`. `ENCRYPTION_KEY` is required and must be 32 bytes or base64 of 32 bytes (`Config.EncryptionKeyBytes` holds the decoded key). `PORT` 1..65535, `LOG_FORMAT` `text|json`, `LOG_LEVEL` `debug|info|warn|error`, `JWT_SECRET` required and at least 32 bytes, `AUTH_RATE_LIMIT` ≥ 0, `AUTH_RATE_WINDOW` > 0; anything else fails at startup. `REGISTRATION_ENABLED` is parsed into `config.Registration`: unset = `RegistrationFirstUser`, a `strconv.ParseBool` true = `RegistrationOpen`, false = `RegistrationClosed`.

**Routes and auth:** public `POST /api/v1/auth/register` and `POST /api/v1/auth/login` (both behind `middleware.RateLimitPerIP`, 429 `rate_limited`), `GET /api/v1/auth/config`. Everything else under `/api/v1/` goes through `middleware.Auth` (JWT with token-version check against `auth.Store`; the user ID is in the context, `middleware.GetUserID`) into `apiMux`, which records every pattern for `TestEveryAPIRouteRequiresAuth`. Register new protected routes on `apiMux` so the test covers them.

**Storage schema** (migrations in `internal/db/migrations/NNNN_name.sql`, numbered without gaps, applied in one immediate transaction, version in `PRAGMA user_version`; never edit a released migration, add a new one):

- `users(id TEXT PK (UUID), email TEXT UNIQUE COLLATE NOCASE, password_hash, token_version INTEGER, created_at INTEGER unix seconds)` (`0001_users.sql`)
- `accounts(id TEXT PK (UUID), user_id → users ON DELETE CASCADE, kind 'imap'|'import', name, enabled, host, port, security ''|'tls'|'starttls'|'none', username, password_enc (base64 AES-GCM, '' for import accounts), folders_json ([{name, includeSubfolders}]), created_at, updated_at)`, index `(user_id, name)` (`0002_accounts.sql`)
- `messages(id INTEGER PK (the FTS rowid, the message ID in the API), user_id → users, sha256, size, message_id ('' when missing, without <>), date (Date header, unix s, NULL when missing), internal_date (IMAP INTERNALDATE or file mtime), sort_date (date, else internal_date, else created_at), from_name, from_addr (lower-cased), to_json, cc_json ([{name,address}]), subject, snippet (first 200 runes of the body text), has_attachments (any non-inline attachment), attachments_json ([{partId,fileName,contentType,size,inline,contentId}]), from_search, rcpt_search (lower-cased names and addresses for LIKE filters), parse_error, created_at, UNIQUE(user_id, sha256))`, indexes `(user_id, sort_date DESC, id DESC)`, `(user_id, message_id)`, `(sha256)` (`0003_archive.sql`)
- `messages_fts` (FTS5, `unicode61 remove_diacritics 2`): `subject`, `addresses` (from/to/cc names and addresses), `body` (`mailparse.IndexText`, ≤ 1 MiB), `attachments` (file names). Written explicitly in the ingest transaction (no triggers); deleted with the message.
- `locations(id, message_id → messages ON DELETE CASCADE, account_id → accounts ON DELETE CASCADE, folder, uid_validity, uid (both 0 for imports), file_name ('' for IMAP), first_seen_at, UNIQUE(account_id, folder, uid_validity, uid, file_name))`

**Server timeouts** (`newHTTPServer`): `ReadHeaderTimeout` 10 s, `ReadTimeout` 5 min, `IdleTimeout` 2 min, no `WriteTimeout` (large downloads).

**Startup:** `buildServices` creates the blob store (fails when `DATA_DIR` is unusable), removes staging files older than 24 h, and builds the metrics registry.

**Shutdown:** `app.background` is the `*sync.WaitGroup` of everything that may still write after a request ended. `Server.serve` stops on SIGINT/SIGTERM with `srv.Shutdown` (10 s) or on a serve error, then cancels the background context and waits up to 15 s (`waitTimeout`).

## Ingest and dedup

- **Identity:** the SHA-256 of the raw bytes. `messages` is unique per `(user_id, sha256)`: a message is stored once per user however many folders, runs or accounts it shows up in. Files are shared between users with the same content.
- **Ingest** (`archive.Ingester.Ingest`): the caller stages the bytes (`blobstore.Stage`). A message already known by hash skips parsing; otherwise the staged file is parsed with `mailparse.IndexLimits`. Then one immediate transaction (it holds the SQLite write lock): known hash → `Duplicate`, only `INSERT OR IGNORE` of the location; else, with `ImportRule`, a stored message with the same non-empty `message_id`, the same `date` (unix seconds) and the same lower-cased `from_addr` → `Duplicate` with a location; else `blobstore.Commit` (rename into place), insert message (`ON CONFLICT DO NOTHING`), FTS row and location → `Stored`. `IngestOptions.InTx` runs the caller's writes (backup watermark, run counters) in the same transaction. The staged file is always consumed. A crash or a failed transaction after the rename leaves only a file without a row, which is harmless (the next identical ingest reuses it).
- **Import-only rule:** `ImportRule` is set only by `import-eml`. IMAP backups dedup by hash only.
- **Account delete** (`accounts.Store.Delete`): one transaction runs `archive.Store.DeleteAccountMessages` (deletes FTS rows and messages whose locations are all in this account) and deletes the account (its locations cascade); after the commit `RemoveUnreferencedBlobs` removes each file no message row of any user refers to, checking and removing under the write lock so a concurrent ingest of the same content cannot lose its file. `accounts` gets this through the `MessageCleaner` interface (no import of `archive`). Nothing else deletes archived messages.

## Import

`importer.Run(ctx, db, blobs, Options{UserEmail, Label, Dir, MaxSize, Out})`: looks up the user (`ErrUnknownUser`) and checks the directory (`ErrBadDir`) before writing anything, then `accounts.Store.FindOrCreateImport(user, label)` (kind `import`, reused by label), and walks `os.OpenRoot(dir).FS()` with `fs.WalkDir` (symlinks and non-regular files skipped, so nothing outside the directory is read). Every `*.eml` (case-insensitive) is staged (over `MaxSize`, 100 MiB by default → skipped) and ingested with `ImportRule` and the file mtime as internal date, at location `(account, relative directory or "/", file name)`. Unreadable files and subdirectories are counted as failed and their relative path printed; the import goes on. Output: `progress:` every 500 files and `summary: files= stored= duplicates= skipped= failed=`. It runs next to the server safely: separate `*sql.DB` on the same file, immediate transactions with a 30 s busy timeout, and per-message transactions; startup only removes staging files older than 24 h.

## Metrics

The server builds its own `prometheus.Registry` (Go and process collectors, `middleware.NewHTTPMetrics`, Postfach metrics), served by `/metrics`; tests can build many apps. `postfach_archive_messages` is a gauge function over `archive.Store.Count`. Labels never carry account names, hosts or addresses.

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
