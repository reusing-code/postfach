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
- `src/routes/` — `__root.tsx` (layout: redirect to `/login` without a session, header), `router.ts` (route tree; every page except search and login is lazy-loaded), `index.tsx` (`/`, the search page: `SearchPage({search, onSearchChange})`, state in the URL through `validateSearch: parseSearch`), `message.tsx` (`/messages/$messageId`, lazy: `MessagePage({messageId, search})`, remote opt-in in local state), `login.tsx`, `accounts.tsx` (lazy), `account-runs.tsx` (lazy, `/accounts/$accountId/runs`; the route passes `accountId` to `AccountRunsPage`), `settings.tsx`; all routes use `rootRoute` as parent with full paths
- `src/components/` — `app-header.tsx` (brand, nav links, language switcher, logout; below `md` the links and logout collapse into a dropdown behind the "Menu" button), `language-switcher.tsx`, `delete-confirm-dialog.tsx`, `account-dialog.tsx` (react-hook-form + zod; the schema is swapped for import accounts, which edit only name and enabled; the password is sent only when typed, with the placeholder "unchanged" on edit; "Test connection" and "Load folders" send the entered connection plus `accountId` when editing and show the result inline with translated codes; warning for security `none`; Gmail hint; for IMAP mailboxes and only while `useCapabilities().llm` the triage settings (`TriageSettingsFields`), sent as `triage` on submit only when the connection is unchanged (after a change the server resets them, so the dialog omits `triage`)), `search-filters.tsx` (native `<select>`/date inputs, collapsed behind "Filters" below `md`), `result-list.tsx` (rows as plain text, links carry the search), `message-body-frame.tsx` (sandboxed `srcdoc` iframe; the document and its CSP come from `lib/message-frame.ts`), `attachment-list.tsx`, `pager.tsx` (from Kontor), `run-status-badge.tsx`, `run-counters.tsx`, `run-progress.tsx` (current folder and counters of a running backup through `useRun`), `folder-input.tsx` (a folder name `Input` with a `<datalist>` of the loaded folders, free text allowed), `triage-settings-fields.tsx` (the triage settings of the mailbox dialog: paperless folder, Kontor targets with label and folder (add/remove, at most 10, server-assigned IDs kept), archive pattern with the `{year}` hint, Trash override whose placeholder shows the detected Trash folder, and the hint to run triage before a backup and keep Trash out of the backup), `folder-picker.tsx` (checkbox per folder, indented by delimiter depth, special-use badges, an "include subfolders" switch per selected folder, selected folders missing from the loaded list marked "missing"); `ui/` for shadcn/ui (alert-dialog, badge, button, card, checkbox, dialog, dropdown-menu, form, input, label, select, separator, sonner, switch, table; generated, keep edits minimal)
- `src/hooks/` — `use-auth.tsx` (`AuthProvider`: token and user in `localStorage`, `login`, `register`, `logout`), `use-settings.ts` (`useChangePassword` stores the new token), `use-capabilities.ts` (`useCapabilities()`: `GET /capabilities`, cached for 10 minutes, `{llm: false}` while loading and on any error), `use-accounts.ts` (`useAccounts`, `useAccount`, `useCreateAccount`, `useUpdateAccount`, `useDeleteAccount` with translated error toasts; `useTestConnection`, `useLoadFolders` without toasts), `use-messages.ts` (`useMessageSearch` with `keepPreviousData`, `useArchiveFolders`, `useMessage(id, remote)`, `useDownloadAttachment`, `useDownloadRaw`), `use-export.ts` (`useExport(accountId?)`: ticket, then the browser downloads; success toast), `use-runs.ts` (`useStartBackup`, `useStartBackupAll`, `useRun` polling every `RUN_POLL_MS` = 2 s while `running`, `useAccountRuns`, `useRunFinishedToast` which toasts when an account's `backup.state` goes from busy to idle, so it also works after a reload or for scheduled runs), `use-dialog-submit.ts`, `use-page-title.ts`
- `src/lib/` — `api.ts` (the `send()` client), `query-client.ts`, `query-keys.ts`, `error-codes.ts`, repositories (`auth-repository.ts`, `settings-repository.ts`, `accounts-repository.ts`, `capabilities-repository.ts`, `runs-repository.ts`, `messages-repository.ts`, `export-repository.ts` with `startExport`), `search-params.ts` (`SearchState`, `parseSearch`, `searchQuery`), `linkify.ts` (plain text → text and `http(s)` link parts), `message-frame.ts` (`frameCSP`, `frameDocument`), `pagination.ts` (from Kontor), `format.ts` (`formatDate`, `formatDateTime`, `formatShortDate`, `formatBytes` with `Intl` and the current language), `utils.ts` (`cn`)
- `src/types/` — API types (`auth.ts`, `account.ts` with the account form schemas, `run.ts`, `message.ts`)
- `src/i18n/` — i18next setup, `locales/en.json` and `locales/de.json`, `locales.test.ts`
- `src/test/` — test setup (`setup.ts`: jsdom stubs, English locale, cleanup) and helpers (`render.tsx`: `renderWithRouter` for components with `<Link>`, `renderWithProviders` with the app's query client without retries and a toaster; `api-mock.ts`: `mockApi({"METHOD /path": body | fn | apiError(...)})` replaces `fetch` and records calls; `toasts.ts`: `errorToasts()`)

## Conventions

- **Mail content:** never use `dangerouslySetInnerHTML`. Subjects, names, snippets and text bodies are rendered as React text; the only HTML is the server-sanitised body inside `MessageBodyFrame`. Plain-text URLs are linked by `linkify` (http/https only) with `target="_blank" rel="noopener noreferrer"`.
- **API client:** every request goes through `send()` in `lib/api.ts` (`get`, `post`, `put`, `del`, `sendJson`, `download` which saves a fetched blob and reads the file name with `filenameFrom`, also `filename*=UTF-8''…`; `apiUrl` and `saveFromUrl` for downloads the browser streams itself through a `<a download>` link): it adds the bearer token, encodes JSON, throws `ApiError` (`status`, `message`, `code`, `body`) for non-2xx answers, and on a 401 clears the session and sends the browser to `/login`, unless `redirectOnUnauthorized: false` (login and sign-up, where 401 means wrong credentials). Tokens never go into URLs; the archive export, too large for a blob, puts a single-use ticket there instead.
- **Errors:** `errorMessage(error)` in `lib/error-codes.ts` translates `ApiError.code` through `errors.<code>` and falls back to the server message. Every failed mutation shows one error toast through the `MutationCache` (`lib/query-client.ts`) unless its `meta` sets `errorToast: false` (then the component shows it inline) or `errorMessage`.
- **Polling:** `useAccounts` refetches every 2 s while any account is queued or running; `useRun` while its run is running. Progress and the end of a run come from the server, never from local state.
- **Query keys:** factories in `lib/query-keys.ts` (`authKeys`, `accountKeys`, `runKeys`, `messageKeys`, `capabilityKeys`); every key starts with its resource.
- **Forms:** react-hook-form with `standardSchemaResolver` and zod schemas in `src/types/`; validation messages are i18n keys, translated when shown. Dialogs submit through `useDialogSubmit` (closes only when the promise resolves).
- **Account updates:** PUT replaces the account, so toggles send the whole account without the password (`toggleInput` in `routes/accounts.tsx`); import accounts send only `{name, enabled}`.

- **i18n:** every user-visible string goes through `t("…")`. `locales.test.ts` checks that English and German have the same keys, no empty texts, and every literal key used in the code exists.
- **Tests** sit next to the code as `*.test.ts(x)`.
- **Mobile:** every page must be usable at 375 px width without page-level horizontal scrolling.
- **Accessibility:** icon-only buttons have an `aria-label`; oxlint's `jsx-a11y` rules are on.
