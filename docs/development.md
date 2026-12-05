# Development

## Prerequisites

Go (version in `backend/go.mod`), Bun (version in `frontend/package.json` `engines.bun`), Task, Air, golangci-lint (version in `.tool-versions`), and optionally Docker. See the root `AGENTS.md` for install hints.

## Setup

```sh
(cd frontend && bun install --frozen-lockfile)
(cd backend && go mod download)
```

## Commands

- `task dev` — backend with live reload on :8080 and Vite on :5173 (proxying `/api`, `/healthz`, `/readyz`, `/metrics`)
- `task ci` — everything CI runs: `go test ./...`, `golangci-lint run ./...`, `bun run lint`, `bun run test`, `bun run build`
- `task build` — the Docker image `postfach`
- `cd backend && go run ./cmd/postfach import-eml --user <email> --account-label <label> <dir>` — import a directory of `.eml` files into the dev data dir (needs `JWT_SECRET` and `ENCRYPTION_KEY` like `task dev`)

## Layout

- `backend/cmd/postfach` — the binary (`serve` is the default command)
- `backend/internal/` — packages, described in `backend/AGENTS.md`
- `frontend/src/` — the SPA, described in `frontend/AGENTS.md`
