# Development

## Prerequisites

- **Go**, the version in the `go` line of `backend/go.mod`
- **Bun**, the version in `engines.bun` of `frontend/package.json`
- **Task** (`go install github.com/go-task/task/v3/cmd/task@latest`)
- **Air** for live reload (`go install github.com/air-verse/air@latest`)
- **golangci-lint**, the version in `.tool-versions` (`task lint` warns on a mismatch)
- Docker with Compose, only for the image

Each tool version has one source; CI (`.forgejo/workflows/ci.yml`) and the Docker build read the same files through `ci/versions`.

With [Nix](https://nixos.org) (flakes enabled), `nix develop` gives you a shell with all of these tools except Docker, plus `git`, `curl` and `jq` for the `ci/` scripts; with [direnv](https://direnv.net) and [nix-direnv](https://github.com/nix-community/nix-direnv), `direnv allow` loads it whenever you enter the repository. The tools come from the nixpkgs revision in [flake.lock](../flake.lock), not from the pins above, so they can be a patch release ahead of CI (`task lint` warns about golangci-lint); `nix flake update` moves to a newer nixpkgs.

## Setup

```sh
(cd frontend && bun install --frozen-lockfile)
(cd backend && go mod download)
```

## Commands (from the repository root)

- `task dev`: the backend with Air on :8080 (`serve`, data in `backend/data`, dev values for `JWT_SECRET` and `ENCRYPTION_KEY`, `CORS_ORIGIN=http://localhost:5173`) and Vite on :5173, which proxies `/api`, `/healthz`, `/readyz` and `/metrics` to the backend. Open http://localhost:5173.
- `task dev:clean-db`: delete `backend/data`.
- `task ci`: everything CI runs: `go test ./...` and `golangci-lint run ./...` in `backend/`, `bun run lint`, `bun run test` and `bun run build` in `frontend/`. Run it before every commit.
- `task ci:backend`, `task ci:frontend`: one side only, while iterating. Single packages or files: `cd backend && go test ./internal/<pkg>/...`, `cd frontend && bun run test -- <file>`.
- `task build`: the Docker image `postfach`, built locally. `task up` / `task down`: Docker Compose with the published image in [compose.yml](../compose.yml). For tags, the mirror and CI publication, see [Publishing a release](releases.md).
- Import `.eml` files into the dev data directory:

  ```sh
  cd backend
  JWT_SECRET=dev-secret-change-in-production-0123456789 ENCRYPTION_KEY=dev-encryption-key-0123456789abc \
    go run ./cmd/postfach import-eml --user <email> --account-label <label> <dir>
  ```

There is no IMAP server in the dev setup. Point a mailbox at a real test account, or use the in-process fake in tests (below).

## Layout

- `backend/cmd/postfach`: the binary: `serve` (default) and `import-eml`.
- `backend/internal/`: `config`, `server` (wiring, routes, SPA, shutdown), `middleware`, `httputil`, `db` (SQLite and migrations), `auth`, `cryptoutil`, `accounts`, `imapx` (IMAP client; read-only `Session` for backups and triage reads, a separate `WriteSession` for triage), `imapfake` (fake IMAP server for tests), `blobstore` (message files), `mailparse` (MIME), `archive` (ingest, dedup, search), `importer`, `backup` (engine, manager, scheduler, runs), `render` (HTML sanitiser), `messages` (search and message HTTP handlers), `version`. `backend/AGENTS.md` describes each package, the schema and the designs.
- `frontend/src/`: `routes/` (one file per page), `components/`, `hooks/`, `lib/`, `types/`, `i18n/`, `test/`. `frontend/AGENTS.md` describes them and the frontend conventions.
- `docs/`: this guide, [self-hosting](self-hosting.md) and the [API reference](api.md).

## Where to look

- **Backup sync:** `backend/internal/backup/engine.go` (`syncFolder`, watermark, retries) on top of `imapx/mailbox.go` (`Examine`, `UIDsAbove`, `Meta`, `FetchBodies`).
- **Ingest and dedup:** `backend/internal/archive/archive.go` (`Ingester.Ingest`, the import-only rule, account delete cleanup) and `blobstore`.
- **Search:** `backend/internal/archive/query.go` (user input → FTS5 terms) and `search.go`.
- **Rendering:** `backend/internal/render/render.go` (sanitiser) and `frontend/src/components/message-body-frame.tsx` (sandboxed frame, CSP).
- **Migrations:** `backend/internal/db/migrations/NNNN_name.sql`, applied in order at startup; add a new file, never edit a released one.

## Tests

- **Fake IMAP server** (`internal/imapfake`): `imapfake.New(t, opts...)` starts a server with TLS, STARTTLS or plain, a self-signed certificate (`RootCAs()`), folders and messages in memory (also streamed large ones), fault injection (dropped connections, refused or mis-sized messages) and the list of commands it received. It implements the writing commands triage needs (`CREATE`, `COPY`, `MOVE`, `STORE`, `EXPUNGE`, `UID EXPUNGE`) on a read-write `SELECT` and refuses every write on an `EXAMINE`d folder; `DELETE`, `RENAME`, `APPEND` and `SUBSCRIBE` are always recorded and refused. `WithCapability(cap)` advertises an extra capability such as Gmail's `X-GM-EXT-1` (not implemented, only announced). `WithSpecialUse()` advertises `SPECIAL-USE` and, like Gmail, sends special-use attributes on a LIST with `RETURN` options only when `RETURN (SPECIAL-USE)` asks for them. `WithoutMove()` and `WithoutUIDPlus()` switch the capabilities off (the fake then refuses an incoming `MOVE` or `UID EXPUNGE`, and `COPY` sends no `COPYUID`); `ENVELOPE`, `BODYSTRUCTURE` and partial `BODY.PEEK[part]<o.n>` fetches are served. `Commands()` lists the verbs, `Calls()` the arguments (folder, destination, UIDs, store operation, flags). Tests assert the backup's read-only behaviour and the safety of triage against it.
- **LLM test double** (`internal/llm/llmtest`): `llmtest.New(responses...)` answers from a queue (`llmtest.JSON(v)`, `llmtest.Error(err)`), `Fake.Func` computes the answer from the `llm.Request`, `Fake.Disabled` makes it refuse like an unconfigured endpoint, `Requests()` returns what it received (tests inspect the prompt and schema for exactly the permitted fields). It does not run `Request.Validate`, which the real client uses to retry unusable output, so tests script such answers themselves (invalid JSON, `llm.ErrInvalidOutput`, answers outside the enum). No test needs a network.
- **Server tests** (`internal/server`): `newTestApp(t, opts...)` builds the whole app on a temporary data directory and database with the backup manager running; `a.request`, `a.register`, `newIMAPApp(t, fake)`, `startBackup`/`waitRun`.
- **Privacy:** tests that touch private data use canary strings and assert they never reach the logs (`captureLogs()`); `TestFullFlowLogsNoPrivateData` covers the whole path.
- **Gmail probe** (`internal/imapx/gmail_probe_test.go`, build tag `gmailprobe`, never run by CI): runs triage's `CopyTo`/`MoveTo` against a real Gmail account and prints which folders (INBOX, a copy label, an archive label, All Mail, Trash) each probe mail ends up in, next to the expected Gmail behaviour. Use a **throwaway** account with an app password: the probe connects with its own client (a wire trace starting after `LOGIN`, shown when a step fails or hangs for 60 s), appends seven test mails to the INBOX (they stay in the INBOX, All Mail or Trash), creates labels below `postfach-probe-<time>` and deletes them at the end (a failed run may leave them; remove them by hand). Run it with `export POSTFACH_GMAIL_USER=…; read -rs POSTFACH_GMAIL_PASSWORD && export POSTFACH_GMAIL_PASSWORD` (keeps the app password out of the shell history), then `cd backend && go test -tags gmailprobe -run 'TestGmailProbe$' -v ./internal/imapx`. It fails only when the connection or its setup fails; the table is the result. `TestGmailProbeFake` (same tag) runs the probe against the fake server with plain IMAP semantics to check the probe itself.
- **Performance:** `go test -run TestSearchPerformance -v ./internal/archive` (20,000 messages), `go test -bench BenchmarkSearch ./internal/archive`.
- **Frontend:** Vitest with jsdom; `renderWithProviders`/`renderWithRouter` and `mockApi` in `src/test/`. Every string goes through i18n; `locales.test.ts` checks that English and German have the same keys.

## Conventions

- Feature branches only; commit messages in conventional-commit style, without AI attribution of any kind.
- Docs ship with the feature: endpoints in `docs/api.md`, settings in `docs/self-hosting.md`, architecture, schema and routes in the `AGENTS.md` files.
- Privacy: never log or return credentials, tokens, addresses, hosts, folder names, subjects, bodies, file names, search queries or IMAP server text (see the root `AGENTS.md`).
