# AGENTS.md

This file provides guidance to AI coding agents when working with code in this repository.

## Documentation maintenance

Follow the [repository documentation guidance](../AGENTS.md#documentation-maintenance). Keep the routes table in the root `AGENTS.md` up to date.

## Stack

React 19, TypeScript ~7.0, Vite 8, TanStack Router (code-based, flat routes) and TanStack Query, shadcn/ui (new-york, Tailwind 4, `lucide-react`), sonner toasts, i18next (English and German), Vitest + jsdom + Testing Library, oxlint (`--type-aware`), Bun as package manager and script runner.

## Commands

- `bun install` — Install dependencies (CI uses `--frozen-lockfile`; commit `bun.lock`)
- `bun run dev` — Vite dev server on port 5173, proxying `/api`, `/healthz`, `/readyz`, `/metrics` to `http://localhost:8080`
- `bun run lint` — oxlint
- `bun run test` — Vitest (`bun run test -- <file>` for one file)
- `bun run build` — Type check (`tsc -b`) and production build to `dist/`

## Layout

- `src/main.tsx`, `src/App.tsx` — entry, providers (Query client, router, toaster)
- `src/routes/` — `__root.tsx` (layout), `router.ts` (route tree), one file per page; all routes use `rootRoute` as parent with full paths
- `src/components/ui/` — shadcn/ui components (generated, keep edits minimal)
- `src/lib/` — utilities (`cn`)
- `src/i18n/` — i18next setup, `locales/en.json` and `locales/de.json`, `locales.test.ts`
- `src/test/` — test setup (`setup.ts`: jsdom stubs, English locale, cleanup) and helpers (`render.tsx`)

## Conventions

- **i18n:** every user-visible string goes through `t("…")`. `locales.test.ts` checks that English and German have the same keys, no empty texts, and every literal key used in the code exists.
- **Tests** sit next to the code as `*.test.ts(x)`.
- **Mobile:** every page must be usable at 375 px width without page-level horizontal scrolling.
- **Accessibility:** icon-only buttons have an `aria-label`; oxlint's `jsx-a11y` rules are on.
