# AGENTS.md

This file provides guidance to AI coding agents when working with code in this repository.

## Documentation maintenance

Keep the root `README.md` a short product overview and quick start. Document endpoint changes in `docs/api.md`, operator settings in `docs/self-hosting.md`, development setup in `docs/development.md`, and CI publication and releases in `docs/releases.md`. Check the root, `backend/` and `frontend/` `AGENTS.md` files for changes to architecture, routes, the storage schema or dependencies. Docs for a feature ship in the same commit as the feature.

## Prerequisites

- **Go 1.27+** — https://go.dev/dl/. The version is pinned by the `go` line in `backend/go.mod`; CI and the Docker build read it from there
- **Bun 1.4.5** — https://bun.sh. Pinned in `frontend/package.json` (`engines.bun`, an exact `X.Y.Z` since it is also the Docker tag); CI and the Docker build read it from there
- **Task** — Task runner (taskfile.dev): `go install github.com/go-task/task/v3/cmd/task@latest` or `pacman -S go-task`
- **Air** — Live reload for Go: `go install github.com/air-verse/air@latest`
- **golangci-lint** — the version in `.tool-versions` (`task lint` warns on a mismatch)
- **Docker + Docker Compose** (optional) — For the container build and deployment

Alternatively, `nix develop` (or direnv with `.envrc`) provides Go, Bun, Task, Air and golangci-lint from the nixpkgs revision in `flake.lock`; these can be a patch release off the pins above, which stay the source of truth for CI (see `docs/development.md`).

## Commands (from repo root)

- `task dev` — Start backend (Air) + frontend (Vite) concurrently
- `task dev:clean-db` — Delete the local dev data directory (`backend/data`)
- `task ci` — Run the local backend + frontend checks that must pass before committing
- `task ci:backend` — Backend tests + lint
- `task ci:frontend` — Frontend lint + tests + build
- `task build` — Build the Docker image `postfach` (passes `BUN_VERSION` from `frontend/package.json` and `GO_VERSION` from `backend/go.mod`; a plain `docker build` needs both as `--build-arg`)
- `task up` / `task down` — Start / stop the published image with Docker Compose

See `frontend/AGENTS.md` and `backend/AGENTS.md` for per-project commands.

## Project structure

- `frontend/` — React 19 + TypeScript SPA (Vite, TanStack Router/Query, shadcn/ui, i18next)
- `backend/` — Go API server and CLI (`cmd/postfach`: stdlib `net/http`, slog, Prometheus)
- `Dockerfile` — Multi-stage build: frontend (Bun) → backend (Go, `CGO_ENABLED=0`) → Alpine runtime, non-root, entrypoint `/app/postfach`
- `compose.yml` — Single-service deployment of the published image `ghcr.io/reusing-code/postfach` with a named volume on `/app/data`
- `.forgejo/workflows/ci.yml` — CI (Forgejo Actions), see below
- `ci/` — CI image (`ci/Dockerfile`) and helper scripts (`ci/versions`, `ci/retry`, `ci/base-images`, `ci/release-notes`, `ci/publish-release`)
- `.tool-versions` — golangci-lint version pin
- `flake.nix` / `flake.lock` / `.envrc` — Nix dev shell for local development (not used by CI or the Docker build)
- `docs/` — `api.md`, `self-hosting.md`, `development.md`, `releases.md`

## CI

Tool versions have one source each: Go in `backend/go.mod`, Bun in `engines.bun` (`frontend/package.json`), golangci-lint in `.tool-versions`. `ci/versions` reads them and derives the CI image tag (`go<go>-bun<bun>-lint<lint>-<sha256 of ci/Dockerfile, 7 chars>`). The workflow runs on pushes to `main`, on `v*` tags and on PRs to `main`. Setup (secrets, push mirror, ghcr.io visibility, package cleanup) is in [docs/releases.md](docs/releases.md).

- `ci-image` runs in `docker:<ver>-cli` and pushes `forgejo.reusing.dev/tobi/postfach-ci:<tag>` only if the tag is missing (needs the `PACKAGES_TOKEN` secret, a token with `write:package`; the automatic job token cannot push packages). The image has Go, Bun, golangci-lint, the docker CLI with buildx, and jq.
- `frontend` and `backend` run inside that image with no `uses:` steps: a shallow `git fetch` of `$GITHUB_SHA` with the job token, `GOTOOLCHAIN=local`, dependency downloads wrapped in `ci/retry`. No cache volumes (they would need `postfach-*` in the runner's `container.valid_volumes`). The frontend job runs lint, the tests (Bun runs Vitest; the image has no Node) and the build.
- `docker` (pushes to `main` and `v*` tags only) builds with `docker buildx build` on the dind's default builder and pushes to `forgejo.reusing.dev/tobi/postfach` (`PACKAGES_TOKEN`). It first pulls the base images listed by `ci/base-images` (the Dockerfile's `FROM` lines with the version build args substituted), each with a warning and fallback to the cached image if the pull fails. Tags: `sha-<7>`, the branch name, and for `vX.Y.Z` tags `X.Y.Z`, `X.Y`, `latest` (pre-release tags only get their version).
- `mirror-ghcr` copies that digest unchanged to `ghcr.io/reusing-code/postfach` with the same tags and checks the digest (`GHCR_TOKEN`, user `reusing-code`). `compose.yml` pulls from ghcr.io; if ghcr.io is down, re-run only this job.
- `release` (`v*` tags only, after `mirror-ghcr`, so a release only appears once its image is pullable) runs `ci/publish-release`: it creates the Forgejo release if there is none (title = tag, text = message of an annotated tag) and appends `ci/release-notes` (commits since the previous `v*` tag, image, compare link) after the marker `<!-- postfach:changes -->`; then it waits up to 10 minutes for the push mirror to bring the tag to GitHub and creates the same release on `reusing-code/postfach` (`GH_RELEASE_TOKEN`). A re-run adds nothing; drafts are left alone.

To bump a tool, change its source; the next run builds a new CI image. Change `ci/Dockerfile` (e.g. the `DOCKER_VERSION` default) for anything else in the image.

## Architecture overview

Postfach is a self-hosted personal email archive (a Mailstore Home replacement). One Go binary (`postfach`) serves the API and the SPA (`serve`) and imports Mailstore EML exports (`import-eml`); data lives in `DATA_DIR`. The main flows:

- **Accounts and auth:** JWT login; sign-up only for the first user by default; every row belongs to one user. Mailbox passwords are stored AES-GCM-encrypted with `ENCRYPTION_KEY`.
- **Backup:** strictly read-only IMAP (`EXAMINE`, `UID SEARCH`, `UID FETCH BODY.PEEK[]`), incremental per folder by `UIDVALIDITY`/UID watermark, bodies streamed to staged files, one transaction per message; runs are started by hand, by "back up all" or by `BACKUP_INTERVAL`, and kept as history.
- **Import:** `postfach import-eml` walks an EML export into an import mailbox through the same ingest and dedup, plus the import-only duplicate rule.
- **Search:** SQLite FTS5 over subject, addresses, body text and attachment names; user input is always translated into quoted terms.
- **Triage:** `POST /accounts/{id}/triage` reads the live inbox read-only (`EXAMINE`, `BODY.PEEK`) and proposes per mail copies to the paperless/Kontor folders and keep, `archive/<year>` or Trash: from the mailbox's rules (`triage_rules`: sender address or domain plus an optional subject substring, the most specific wins) where one matches, else chosen by the LLM from closed options, or `keep` (`no_rule`) without an LLM; nothing about the mails is stored (only rule hit counts). The mailbox is reserved while it runs.
- **Triage run log:** every apply writes a run (`triage_runs`, `triage_items`) with identifiers, enums, counts and result codes only, which also keeps a repeated apply from copying a mail to the same target twice (also into a copy mailbox, where each `APPEND` is logged before the next).
- **LLM (optional):** `LLM_BASE_URL`/`LLM_MODEL`/`LLM_API_KEY`/`LLM_TIMEOUT` configure an OpenAI-compatible endpoint (`internal/llm`); unset, triage runs on rules only and `GET /api/v1/capabilities` reports `{"llm": false}`. Prompts and answers are private data and never logged.
- **Export:** a user downloads the whole archive or one mailbox as a `.tar.gz` (each message once as `.eml`, a `manifest.json` with every location, `ERRORS.txt` for unreadable files), streamed from the blob store without temp files; the browser follows a link with a single-use ticket instead of the session token.
- **Message view:** the server sanitises HTML (bluemonday + a post-pass for images and links), the SPA shows it in a sandboxed `srcdoc` iframe with its own CSP, remote images are blocked until a per-message opt-in, attachments are always downloads.

Mailboxes are written by exactly one path: confirmed triage (`POST /accounts/{id}/triage/apply`). The backup path stays strictly read-only; triage reads with `EXAMINE`/`BODY.PEEK` when proposing and writes only on a separate `imapx.WriteSession`: `CREATE` of missing folders, `UID COPY`, and `UID MOVE` (or `UID COPY` + `UID STORE +FLAGS.SILENT (\Deleted)` + `UID EXPUNGE` of exactly the triaged UIDs on servers with `UIDPLUS` but no `MOVE`; with neither, apply is refused). Delete means a move to the Trash folder; a plain `EXPUNGE`, `DELETE`, `RENAME` or `CLOSE` is never sent. When the mailbox's copy targets live in another mailbox (`copyAccountId`), that mailbox gets a second connection, `imapx.AppendSession`, which only sends `CREATE` of missing target folders and `APPEND` (original INTERNALDATE, no flags) of mails fetched read-only from the triaged inbox; the triaged mailbox never gets an `APPEND`. See `backend/AGENTS.md` and `frontend/AGENTS.md` for the designs.

### Storage schema

One SQLite database `DATA_DIR/postfach.db` (pure-Go driver, migrations at startup) plus content-addressed message files under `DATA_DIR/messages/ab/cd/<sha256>.eml` (staged in `DATA_DIR/tmp/`). Tables, the dedup rules and the ingest design are documented in `backend/AGENTS.md`.

Binding rules: a message's identity is the SHA-256 of its raw bytes, stored once per user however often it is seen; the `Message-ID` + `Date` + `From` duplicate rule applies only to `import-eml`; the archive only grows (only deleting a mailbox removes messages, and only those no other mailbox of the user holds).

### Frontend routes

| Route | Purpose |
|-------|---------|
| `/` | Search (the home page): search box (debounced 300 ms), filters (mailbox incl. imports, folder of that mailbox, date range, attachments; collapsed behind "Filters" below `md`), sort when searching, result list (sender, date, subject, snippet, paperclip, mailbox/folder badges; plain text only) with pager; "No mailbox yet" empty state. The search state lives in the URL (`?q=&accountId=&folder=&dateFrom=&dateTo=&attachments=&sortDate=&page=`) |
| `/messages/$messageId` | A message: back link to the search (the search state rides along in the URL), subject, from/to/cc/date, locations, attachments (downloaded through the API client), "Download .eml", banner "remote images blocked" with "Show remote content" (per message, not stored), body: sanitised HTML in a sandboxed `srcdoc` iframe with its own CSP, else plain text with linked URLs, else "no content" |
| `/login` | Sign in; sign-up only while `GET /api/v1/auth/config` reports `registrationOpen` |
| `/accounts` | Mailboxes: list (cards below `md`, table from `md`; enabled IMAP mailboxes first, then disabled and import ones), add/edit dialog (connection, "Test connection", "Load folders" with the folder picker; for IMAP mailboxes the triage settings: "Copy targets in" (this mailbox or another IMAP mailbox of the user, with "Load folders of …" for its folders and a warning when it no longer exists), paperless folder, Kontor targets, archive pattern, Trash override), enable/disable, delete with confirmation; import accounts carry an "Import" badge and edit only name and enabled; per mailbox a download button that exports it (`.tar.gz`); per IMAP mailbox "Back up now", the progress of a running backup (current folder and counters, polled every 2 s) or the last run's result, and a link to the history; per IMAP mailbox with triage settings a link to its triage rules; "Back up all"; a toast when a backup ends |
| `/accounts/$accountId/runs` | Backup history of a mailbox: runs with state, times, trigger, counters and error code; "Folders and issues" loads the run's folders and issues |
| `/accounts/$accountId/triage` | Inbox triage of an IMAP mailbox (the link on `/accounts` exists for enabled mailboxes with triage settings; with `GET /capabilities` reporting `llm: false` the texts describe rules-only triage): explanation, links to its rules and the history, "Analyze inbox" (explicit, the AI costs money), notices (AI did not answer, apply unavailable without MOVE/UIDPLUS, Trash folder part of the backup, copies go to the copy mailbox, the copy mailbox no longer exists, Gmail mailbox (copies are labels, so no Trash for mails with copies; not shown with a copy mailbox), no Trash folder known), proposal as cards below `md` and a table from `md` (checkbox, sender, date, subject as text with paperclip and attachment names, copy-target checkboxes, action select keep / archive folder / Trash (on Gmail, Trash is disabled for a mail with copies in the same mailbox and the copy checkboxes while Trash is chosen; copies into a copy mailbox do not count), a "Rule"/"AI" badge and the reason, "Make this a rule" per mail opening a prefilled rule dialog), select all/none, "Review and apply" → confirmation dialog with the counts per action, the folders that will be created (and, with a copy mailbox, its target folders, created there if missing) and the sentence that the mailbox will be changed; only its confirmation sends the apply; result with counts and the mails that failed or were skipped (translated codes); "Load next 200" for the next batch; "Analyze again"; the history of applied triage (`#history`) |
| `/accounts/$accountId/triage/rules` | Triage rules of an IMAP mailbox (linked from the triage page and, per IMAP mailbox with triage settings, from `/accounts`, also when disabled): intro with the precedence, "New rule", the rules (most specific first) as cards below `md` and a table from `md` (sender with an address/domain badge, the subject text or "any subject", copy targets and action, a badge for copy targets that no longer exist (all of them when the copy mailbox was deleted), hits and last use, an enabled switch, edit and delete with confirmation); the rule dialog is shared with the triage page; toggling or saving drops keys of removed targets |
| `/settings` | "Download archive" (the whole archive as `.tar.gz`) and change password |

All routes use `rootRoute` as parent with full paths (flat structure). Every route except `/login` redirects to `/login` without a session.

## Privacy rules

Postfach stores private mail. Logs may contain IDs (user, account, run, message row), counts, durations, error codes and folder *indexes*. Logs must never contain passwords, tokens, mail addresses, usernames, hosts, folder names, subjects, bodies, file names, search queries or IMAP server text. The HTTP access log records the path without the query string. Metric labels never contain account names, hosts or addresses. Error messages returned to clients use fixed codes and never echo credentials or server text. LLM prompts, answers and endpoint error text are private too and never logged or returned to clients. Triage logs only IDs, counts, codes and durations: never subjects, senders, excerpts, attachment names or folder names, and the LLM input holds only sender, subject, date, attachment names and types and a 2000-character excerpt. Triage rules hold sender addresses and subject patterns: they never appear in logs, metrics or error texts and are deleted with the mailbox. Tests that touch private data use canary strings and assert their absence from captured logs.

## Git workflow

All development must be done on feature branches. Never commit directly to `main`. Create a descriptive branch (e.g. `feat/add-export`, `fix/renewal-date-calc`) before making changes.

Commit messages and PR descriptions must not contain AI attribution of any kind: no `Co-Authored-By: Claude` (or similar) trailers, no "Generated with Claude Code" lines, and especially no links to AI assistant sessions.

## Dev workflow

`task dev` from root starts both services. The Vite dev server (port 5173) proxies `/api/*`, `/healthz`, `/readyz`, `/metrics` to the Go backend (port 8080). Open http://localhost:5173 in the browser.

Before committing, run `task ci` from the repo root. While iterating you may run the narrower `task ci:backend` or `task ci:frontend`, but the full root `task ci` is the required pre-commit check.
