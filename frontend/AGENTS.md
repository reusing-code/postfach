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
- `src/routes/` — `__root.tsx` (layout: redirect to `/login` without a session, header), `router.ts` (route tree; `/settings` is lazy-loaded), `index.tsx`, `login.tsx`, `settings.tsx`; all routes use `rootRoute` as parent with full paths
- `src/components/` — `app-header.tsx` (brand, nav links, language switcher, logout; below `md` the links and logout collapse into a dropdown behind the "Menu" button), `language-switcher.tsx`; `ui/` for shadcn/ui (button, card, dropdown-menu, input, label, separator, sonner; generated, keep edits minimal)
- `src/hooks/` — `use-auth.tsx` (`AuthProvider`: token and user in `localStorage`, `login`, `register`, `logout`), `use-settings.ts` (`useChangePassword` stores the new token), `use-page-title.ts`
- `src/lib/` — `api.ts` (the `send()` client), `query-client.ts`, `query-keys.ts`, `error-codes.ts`, repositories (`auth-repository.ts`, `settings-repository.ts`), `utils.ts` (`cn`)
- `src/types/` — API types (`auth.ts`)
- `src/i18n/` — i18next setup, `locales/en.json` and `locales/de.json`, `locales.test.ts`
- `src/test/` — test setup (`setup.ts`: jsdom stubs, English locale, cleanup) and helpers (`render.tsx`: `renderWithProviders` with the app's query client without retries and a toaster; `api-mock.ts`: `mockApi({"METHOD /path": body | fn | apiError(...)})` replaces `fetch` and records calls; `toasts.ts`: `errorToasts()`)

## Conventions

- **API client:** every request goes through `send()` in `lib/api.ts` (`get`, `post`, `put`, `del`, `sendJson`, `download`): it adds the bearer token, encodes JSON, throws `ApiError` (`status`, `message`, `code`, `body`) for non-2xx answers, and on a 401 clears the session and sends the browser to `/login`, unless `redirectOnUnauthorized: false` (login and sign-up, where 401 means wrong credentials). Tokens never go into URLs.
- **Errors:** `errorMessage(error)` in `lib/error-codes.ts` translates `ApiError.code` through `errors.<code>` and falls back to the server message. Every failed mutation shows one error toast through the `MutationCache` (`lib/query-client.ts`) unless its `meta` sets `errorToast: false` (then the component shows it inline) or `errorMessage`.
- **Query keys:** factories in `lib/query-keys.ts`; every key starts with its resource.

- **i18n:** every user-visible string goes through `t("…")`. `locales.test.ts` checks that English and German have the same keys, no empty texts, and every literal key used in the code exists.
- **Tests** sit next to the code as `*.test.ts(x)`.
- **Mobile:** every page must be usable at 375 px width without page-level horizontal scrolling.
- **Accessibility:** icon-only buttons have an `aria-label`; oxlint's `jsx-a11y` rules are on.
