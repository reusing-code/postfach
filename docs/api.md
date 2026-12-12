# REST API reference

Paths in the tables are relative to `/api/v1` unless they start with `/api/version` or a root path. Requests and responses are JSON (downloads excepted); times are RFC 3339 in UTC, IDs of users, mailboxes and runs are UUIDs, message IDs are integers.

Protected routes need `Authorization: Bearer <token>` (a login JWT). Every `/api/v1/*` route except `/auth/register`, `/auth/login`, `/auth/config` and `/export/download` (which takes a single-use ticket instead) is protected; without a valid token it answers `401 {"error":"unauthorized"}`. A token is refused when it is expired, signed with another secret, belongs to a deleted user, or was issued before the user's last password change. Another user's objects are always `404 not_found`, never `403`.

## Errors

Errors have the shape `{"error": "<message>", "code": "<code>"}`. `code` is stable and meant for programs (the web UI translates it); `error` is an English message that never contains credentials, mail content or IMAP server text. A few errors have no `code`: `401 {"error":"unauthorized"}`, `400 {"error":"invalid request body"}` (malformed JSON, unknown fields, wrong types) and `400` for a malformed UUID in the path (`invalid account id`, `invalid run id`) or in the export ticket body (`invalid account id`).

| Code | Status | Where |
|------|--------|-------|
| `invalid_input` | 400 | A field violates a rule (the message names it); a malformed message or part ID |
| `invalid_query` | 400 | `GET /messages` with a malformed parameter |
| `password_required` | 400 | Connection test, folder list or update that would reuse the stored password for another `host`, `port`, `security` or `username` |
| `invalid_copy_account` | 400 | Create or update with a `triage.copyAccountId` that is not another IMAP mailbox of the user |
| `query_too_long` | 400 | `GET /messages` with `q`, `from`, `to` or `folder` over 512 bytes |
| `invalid_credentials` | 401 | Login with an unknown email or a wrong password |
| `registration_closed` | 403 | Sign-up while registration is closed |
| `wrong_password` | 403 | Password change with a wrong current password |
| `not_found` | 404 | Unknown or another user's mailbox, run, message or part |
| `email_taken` | 409 | Sign-up with a registered email |
| `not_imap` | 409 | Connection change, connection test, folder list or backup of an import mailbox |
| `backup_running` | 409 | Starting a backup or deleting a mailbox while its backup is queued or running; a triage while the mailbox is busy |
| `account_disabled` | 409 | Starting a backup or a triage of a disabled mailbox |
| `export_running` | 409 | An export ticket or download while an export of the user is still running |
| `conflict` | 409 | Another conflicting write |
| `ticket_invalid` | 410 | Export download with an unknown, used or expired ticket |
| `body_too_large` | 413 | JSON body over 1 MiB |
| `auth_failed`, `connect_failed`, `tls_failed`, `tls_required`, `timeout`, `protocol_error`, `credentials_unreadable` | 422 | Connection test and folder list, see [Mailbox accounts](#mailbox-accounts) |
| `unknown_target` | 400 | A triage rule names a copy target the mailbox does not have |
| `rule_exists` | 409 | A triage rule with the same match exists |
| `rule_limit` | 409 | The mailbox has 500 triage rules |
| `apply_unsupported` | 409 | Triage apply on a server with neither `MOVE` nor `UIDPLUS` |
| `rate_limited` | 429 | Login or sign-up over the per-IP budget (with `Retry-After`) |
| `internal_error` | 500 | An error on the server (logged without private data) |
| `blob_corrupt`, `blob_missing` | 500 | The stored file of a message is damaged or gone |
| `shutting_down` | 503 | Starting a backup or a triage apply while the server stops |

Backup runs carry their own `errorCode` (see [Backups](#backups)).

## Service

| Method | Path | Description |
|--------|------|-------------|
| GET | `/healthz` | Liveness: `{"status":"ok"}` |
| GET | `/readyz` | Readiness: `200 {"status":"ok"}` when the database answers and the data directory is writable, else `503` |
| GET | `/metrics` | Prometheus metrics (HTTP, Go runtime, archive and backup metrics; see [self-hosting](self-hosting.md#health-metrics-and-logs)) |
| GET | `/api/version` | `{"version", "commit"?, "buildDate"?}` |
| GET | `/capabilities` | Protected. `{"llm": bool}`: whether an LLM endpoint is configured (`LLM_BASE_URL`), so triage sends mails no rule matches to it; without one, triage runs on rules only |

## Authentication

| Method | Path | Description |
|--------|------|-------------|
| GET | `/auth/config` | Public. `{"registrationOpen": bool}` for the login page (`Cache-Control: no-store`) |
| POST | `/auth/register` | Public, rate-limited. `{email, password}` → `201 {token, user}` |
| POST | `/auth/login` | Public, rate-limited. `{email, password}` → `200 {token, user}` |
| GET | `/auth/me` | `{user}` of the token |
| PUT | `/settings/password` | `{currentPassword, newPassword}` → `200 {token}`; ends every other session |

`user` is `{id, email, createdAt}`. The token is an HS256 JWT valid for 7 days.

Rules and errors:

- Registration is open while no user exists, unless `REGISTRATION_ENABLED` says otherwise (`true`: always open, `false`: always closed). Closed: `403 registration_closed`.
- Email: trimmed, 3..254 bytes, one `@`, no spaces; compared case-insensitively. Taken: `409 email_taken`.
- Password: 8 to 72 bytes. Violations: `400 invalid_input` with a message naming the rule.
- Login with an unknown email or a wrong password: `401 invalid_credentials` (the same answer for both).
- Password change with a wrong current password: `403 wrong_password` (not 401, so the client keeps its session). The response's token replaces the old one, which stops working, as do the tokens of all other sessions.
- `/auth/login` and `/auth/register` share a per-IP budget (`AUTH_RATE_LIMIT` per `AUTH_RATE_WINDOW`); over it: `429 rate_limited` with `Retry-After`.

## Mailbox accounts

| Method | Path | Description |
|--------|------|-------------|
| GET | `/accounts` | `{items: [Account]}`, sorted by name |
| POST | `/accounts` | Create an IMAP account → `201 Account` |
| GET | `/accounts/{id}` | `Account` |
| PUT | `/accounts/{id}` | Update → `200 Account` |
| DELETE | `/accounts/{id}` | Delete → `204`; see below for what happens to its messages |
| POST | `/accounts/test` | Log in with the entered connection → `200 {"ok": true}` or `422` with a connection code |
| POST | `/accounts/folders` | List the folders of the entered connection → `200 {folders: [Folder]}` or `422` with a connection code |

`Account`:

```json
{
  "id": "uuid", "kind": "imap", "name": "Private", "enabled": true,
  "host": "imap.example.com", "port": 993, "security": "tls", "username": "max@example.com",
  "hasPassword": true,
  "folders": [{"name": "archive", "includeSubfolders": true}, {"name": "Sent", "includeSubfolders": false}],
  "triage": {
    "paperlessFolder": "Paperless", "kontorFolders": [{"id": "0a1b2c3d", "label": "Kontor", "folder": "Kontor/Inbox"}],
    "archivePattern": "archive/{year}", "trashFolder": "", "copyAccountId": ""
  },
  "createdAt": "2026-12-05T10:00:00Z", "updatedAt": "2026-12-05T10:00:00Z"
}
```

`backup` is `{state: "idle" | "queued" | "running", runId?}` (what the mailbox is doing now; `queued` is a mailbox waiting in "back up all") and `lastRun` is the newest `Run` (without folders and issues) or `null`. Both are filled in by `GET /accounts` and `GET /accounts/{id}`.

`kind` is `imap`, or `import` for archives created by the `import-eml` command (no connection fields: `host` and `username` are empty, `port` is 0, `security` is `""`). The password is never returned; `hasPassword` says whether one is stored. Folder names are UTF-8 (IMAP modified UTF-7 is handled on the wire).

`triage` holds the per-mailbox settings of inbox triage and is present for IMAP accounts only (absent for imports). A mailbox without settings reports empty folders and the default `archivePattern`.

Create/update body (IMAP accounts): `{name, enabled?, host, port?, security?, username, password?, folders?, triage?}`.

- `name` 1..100 characters (trimmed); `host` a host name or IP address without scheme, path or spaces (≤ 253 bytes); `port` 1..65535, default 993; `security` `tls` (default, implicit TLS), `starttls` or `none` (unencrypted); `username` 1..320 bytes.
- `password` is required on create (≤ 1024 bytes, no line breaks). On update, a missing or empty `password` keeps the stored one.
- The stored password is reused only while `host` (compared case-insensitively), `port`, `security` and `username` stay as stored. An update that changes any of them without a `password` is `400 password_required` and changes nothing; this keeps a stolen session token from sending the stored password to another server or over a weaker connection.
- `folders`: at most 200 selections, names 1..1024 bytes without control characters; duplicates are merged. `includeSubfolders` also selects every folder below it, by the server's hierarchy delimiter.
- `triage`: `{paperlessFolder, kontorFolders: [{id?, label, folder}], archivePattern, trashFolder, copyAccountId?}`. `copyAccountId` (empty = this mailbox) names another IMAP mailbox of the user that holds the paperless and Kontor folders: triage then copies into that mailbox (see [Inbox triage](#inbox-triage)); it may be disabled. A new or changed value that is not another IMAP mailbox of the user is `400 invalid_copy_account`; an unchanged one is not checked again, so a copy mailbox deleted later stays in the settings and its targets count as removed. Folders are 0..1024 bytes without control characters and never `INBOX`; an empty folder means "not configured". At most 10 Kontor targets with unique labels (1..50 characters, compared case-insensitively); no two targets share a folder. `id` is assigned by the server (8 hex characters); send the ID back to keep it, leave it out for a new target. `archivePattern` (≤ 255 bytes, empty = `archive/{year}`) may use `{year}` as its only placeholder and must give a valid folder name. `trashFolder` overrides the Trash folder detected by its special-use attribute. A missing `triage` on update keeps the stored settings, unless host, port or username change: then the settings are reset to the defaults (the folders belong to another server). A missing `triage` on create means the defaults.
- `enabled` defaults to `true` on create and keeps its value on update when missing.
- PUT replaces the connection fields and the folder list (and the triage settings when `triage` is given).
- Violations: `400 invalid_input` with a message naming the rule.
- An import account takes only `{name, enabled?}`; any other field is `409 not_imap`.
- Another user's account, or an unknown ID, is `404 not_found`.
- `DELETE` of a mailbox whose backup is queued or running is `409 backup_running`, and so is one whose backup is just being started; a start during a delete is `409 backup_running` too, and after the delete `404 not_found`. Otherwise it removes the account, its stored password and every location of its messages. Messages that no other account (IMAP or import) of the user still holds are deleted with their index rows and files; a file stays while any other message row (of any user) has the same content. Nothing else ever deletes archived mail.

Connection body of `/accounts/test` and `/accounts/folders`: `{accountId?, host, port?, security?, username, password?}`. With `accountId` and no `password`, the stored password of that account is used, but only when `host`, `port`, `security` and `username` equal the stored ones; otherwise the answer is `400 password_required` and no connection is made (`404` for another user's account, `409 not_imap` for an import account). Without `accountId`, `password` is required. Each call has a 30 s overall timeout. TLS certificates are always verified.

Connection errors are `422 {"error", "code"}` with a fixed message; the server's own text is never returned:

| Code | Meaning |
|------|---------|
| `auth_failed` | The server refused the username or password |
| `connect_failed` | The host could not be resolved or the port refused the connection |
| `tls_failed` | TLS handshake or certificate verification failed, or the server refused STARTTLS |
| `tls_required` | The port only speaks TLS while the mailbox is set to `none` or `starttls`; detected in about a second instead of after the 15 s greeting timeout |
| `timeout` | No greeting, login or answer in time (dial 15 s, greeting and login 15 s) |
| `protocol_error` | The server answered something unexpected |
| `credentials_unreadable` | The stored password cannot be decrypted with the current `ENCRYPTION_KEY` |

`Folder`: `{name, delimiter, specialUse, selectable, messages?}`. `delimiter` is the server's hierarchy delimiter (`/` or `.`, `""` for a flat folder); `specialUse` holds `all`, `archive`, `drafts`, `flagged`, `junk`, `sent`, `trash` or `important`; `selectable` is false for `\Noselect` folders (containers); `messages` is present when the server supports `LIST-STATUS`.

## Backups

| Method | Path | Description |
|--------|------|-------------|
| POST | `/accounts/{id}/backup` | Start a backup of one mailbox in the background → `202 {runId}` |
| POST | `/backup` | Back up all enabled IMAP mailboxes of the user that have at least one selected folder, one after the other → `202 {queued: [accountId]}` (mailboxes already queued or running, and mailboxes without a selected folder, are left out) |
| GET | `/accounts/{id}/runs` | `{items: [Run]}`, the newest 50 runs first (without folders and issues); an import account has none |
| GET | `/runs/{runId}` | `Run` with `folders` and `issues` |

Start errors: `404 not_found` (unknown or another user's mailbox), `409 backup_running` (a run of this mailbox is queued or running), `409 account_disabled`, `409 not_imap` (import account), `503 shutting_down`.

`Run`:

```json
{
  "id": "uuid", "accountId": "uuid", "trigger": "manual", "state": "partial", "errorCode": "folder_missing",
  "currentFolder": "", "startedAt": "2026-12-05T10:00:00Z", "finishedAt": "2026-12-05T10:03:12Z",
  "seen": 120, "fetched": 118, "stored": 100, "duplicates": 18, "skipped": 1, "failed": 1, "bytes": 52428800,
  "folders": [{"folder": "archive/2025", "state": "done", "errorCode": "", "seen": 120, "fetched": 118, "stored": 100, "duplicates": 18, "skipped": 1, "failed": 1},
              {"folder": "old", "state": "missing", "errorCode": "folder_missing", "seen": 0, "fetched": 0, "stored": 0, "duplicates": 0, "skipped": 0, "failed": 0}],
  "issues": [{"folder": "archive/2025", "uid": 4711, "code": "too_large"}]
}
```

- `trigger`: `manual`, `all` ("back up all") or `schedule` (`BACKUP_INTERVAL`).
- `state`: `running`; `succeeded` (every folder done, nothing failed; skipped `too_large` messages do not count as problems); `partial` (at least one folder done, but a folder failed or is missing, or a message failed); `failed` (no folder could be backed up, or the login failed; `errorCode` says why); `interrupted` (the server stopped during the run; the next run continues where it stopped).
- `errorCode`: the first problem of the run: a connection code (`auth_failed`, `connect_failed`, `tls_failed`, `tls_required`, `timeout`, `protocol_error`), `folder_missing`, `no_folders` (no folder is selected; only a manual start can produce it, "back up all" and the schedule skip such mailboxes; the run fails without connecting), `credentials_unreadable`, `not_found`/`not_imap` (the mailbox was deleted or is no IMAP mailbox), or `internal_error` (database or disk on the Postfach side); empty for a clean run. Folders failed by a server stop have `interrupted`.
- Counters: `seen` new messages (UIDs above the folder's watermark, plus retries), `fetched` bodies downloaded, `stored` new in the archive, `duplicates` downloaded but already archived (same bytes, e.g. moved between folders), `skipped` larger than `MAX_MESSAGE_SIZE` (reported once; a later run fetches the message after the limit was raised, and then it shows up in `fetched`/`stored` or `duplicates`; one still over the limit is not reported again), `failed` refused by the server, `bytes` downloaded.
- Folder `state`: `running`, `done`, `skipped_unchanged` (nothing new since the last run), `failed` (with a connection code, or `interrupted`), `missing` (`folder_missing`: the selected folder does not exist).
- `issues` (at most 200 per run): `too_large` (skipped; reported once and fetched by a later run after `MAX_MESSAGE_SIZE` was raised), `fetch_refused` (the server refused to deliver the message or left it out of its answer although it still exists; it is tried again by the next two runs), `given_up` (refused on the third try; not tried again).
- `currentFolder` is set while a run is running. Poll `GET /runs/{runId}` (the UI polls every 2 s) for progress.
- The history keeps the newest 100 runs per mailbox. Only run records are pruned, never mail.

## Inbox triage

Available on every server. Mails no [rule](#triage-rules) matches go to the LLM when one is configured (see [self-hosting](self-hosting.md#llm-endpoint-and-the-data-sent-to-it)); without one they are proposed as `keep` (reason `no_rule`).

| Method | Path | Description |
|--------|------|-------------|
| POST | `/accounts/{id}/triage` | Read the next mails of the mailbox's inbox and propose an action per mail → `200 Proposal` |

Body (optional; an empty body means `{}`): `{afterUid?}`, the cursor `nextAfterUid` of the previous answer (default 0).

Proposing is read-only: the inbox is opened with `EXAMINE` and read with `BODY.PEEK`, so no flag changes, and the IMAP connection is closed before the LLM is asked. The mailbox's enabled [rules](#triage-rules) are applied first: a mail a rule matches gets the rule's proposal, its body is not read and it is not sent to the LLM. Nothing about the mails is stored; only the matched rules' `hits` and `lastUsedAt` are updated. The mailbox is reserved for the duration (a backup cannot start, and a second triage is refused). The request takes the time of the LLM calls, at most 5 minutes.

`Proposal`:

```json
{
  "uidValidity": 1, "canApply": true, "gmail": false, "llmError": "llm_failed",
  "copyAccount": null, "copyAccountMissing": false,
  "targets": [{"key": "paperless", "label": "Paperless", "folder": "Paperless"}, {"key": "0a1b2c3d", "label": "Kontor", "folder": "Kontor/Inbox"}],
  "trashFolder": "Trash", "trashInBackup": false,
  "destinations": [{"folder": "Paperless", "exists": true, "remote": false}, {"folder": "archive/2025", "exists": false, "remote": false}],
  "items": [{
    "uid": 12, "from": {"name": "Bob", "address": "bob@example.com"}, "subject": "Invoice 42", "date": "2025-06-02T10:00:00Z",
    "hasAttachments": true, "attachments": [{"name": "invoice.pdf", "contentType": "application/pdf"}],
    "copyTo": ["paperless"], "copiedBefore": false, "copiedInMailbox": false, "disposition": "archive", "archiveFolder": "archive/2025", "reason": "invoice", "source": "llm"
  }],
  "hasMore": true, "nextAfterUid": 211
}
```

- `items` are the mails of the inbox above `afterUid` in UID order, at most 200 per call; mails flagged `\Deleted` by someone else are left out. `hasMore` says more mail remains, `nextAfterUid` is the cursor for the next call (0 when `hasMore` is false). `uidValidity` is the inbox's; a cursor from another `UIDVALIDITY` is meaningless.
- `date` is the date the archive sorts by: the `Date` header, else the internal date, in UTC. `archiveFolder` is the archive pattern for that date's year with the server's hierarchy delimiter, set for every mail (also a kept one, so the user can switch it to archive) unless it cannot be resolved; `destinations` lists the archive folder of every mail.
- `disposition` is `keep`, `archive` or `trash`. `copyTo` holds target keys (`paperless` or the ID of a Kontor target); copies happen first, the disposition afterwards. `trash` is only proposed when a Trash folder is known; `trashFolder` is `null` otherwise.
- `copiedBefore` is `true` when an earlier apply already copied the mail to a target; those targets are left out of `copyTo`. `copiedInMailbox` is `true` when one of those copies is in this mailbox rather than the copy mailbox (on Gmail it blocks Trash).
- `source` is `rule` (a rule made the proposal; `ruleId` names it), `llm`, or `none` (no rule matched and no LLM is configured).
- `reason` is one of `spam`, `advertising`, `notification`, `login_code`, `document`, `invoice`, `personal`, `other`, or set by the server: `rule` (the rule's action), `no_rule` (no rule matched and no LLM is configured), `llm_failed` (the LLM did not answer, see `llmError`), `llm_unusable` (the answer for this mail was unusable after a retry), `archive_unavailable` (the archive folder could not be resolved), `trash_unavailable` (a rule said trash, but no Trash folder is known), `gmail_copy_trash` (on Gmail, a rule or the LLM said trash for a mail with copies, now or from an earlier apply; proposed as `archive` with the copies instead, `keep` when the archive folder cannot be resolved). `llm_failed`, `llm_unusable`, `archive_unavailable` and `trash_unavailable` are `keep`; the LLM ones without copies, the rule ones with the rule's copies. A rule's copy keys whose target was removed are left out.
- `llmError` (`llm_failed` or `llm_timeout`) is present when the LLM call failed; the answer is still `200` with every mail not yet proposed as `keep`. Nothing is ever applied by a proposal.
- `canApply` is `false` when the server has neither `MOVE` nor `UIDPLUS`; proposals are suggestions only then.
- `gmail` is `true` when the server advertises `X-GM-EXT-1`. On Gmail a copy is a label of the same message and moving to Trash removes every label, so a mail with copies in the same mailbox (in `copyTo`, or made by an earlier apply) is never proposed for Trash and an apply refuses that combination. Copies into a copy mailbox are independent mails and may go with Trash.
- `copyAccount` (`{id, name}`) is set when the targets are folders of the mailbox's copy mailbox (`triage.copyAccountId`), `null` when they are folders of this mailbox. `copyAccountMissing` is `true` when the configured copy mailbox no longer exists: `targets` is then empty and rules' copy keys count as removed targets. The proposal does not connect to the copy mailbox.
- `destinations` lists the folders an apply would use (target folders, Trash, the archive folders of the items) and whether each exists; missing ones would be created. `remote` marks a target folder of the copy mailbox: its `exists` is always `false` (not checked), the apply creates it there when missing. `trashInBackup` is `true` when the Trash folder is selected for backup, directly or through a parent with `includeSubfolders`: trashed mail would then reach the archive.

Errors: `404 not_found`, `409 not_imap`, `409 account_disabled`, `409 backup_running` (a backup or another triage holds the mailbox), `422` with a connection code (`auth_failed`, `connect_failed`, `tls_failed`, `tls_required`, `timeout`, `protocol_error`, `folder_missing` for an inbox that cannot be opened) or `credentials_unreadable`, `400 invalid input` for a malformed body.

### Applying a proposal

| Method | Path | Description |
|--------|------|-------------|
| POST | `/accounts/{id}/triage/apply` | Apply the confirmed mails → `200 ApplyResult` |
| GET | `/accounts/{id}/triage/runs` | `{items: [TriageRun]}`, the newest 50 applies first |

Body of apply: `{items: [{uid, uidValidity, copyTo: [key], disposition: "keep" | "archive" | "trash"}]}`: the explicit list of mails the user confirmed, not "the last proposal". 1..1000 items, each UID once, `copyTo` keys are the target keys of the proposal (at most 11), `keep` needs at least one key (it only copies). Violations: `400 invalid_input`. The server re-validates every item against the live inbox and derives the archive folder from the mail's own date; nothing the client says about folders is used.

For each mail the copies are made first, then the disposition (`UID MOVE`, or `UID COPY` + `UID STORE +FLAGS.SILENT (\Deleted)` + `UID EXPUNGE` of exactly the moved UIDs on a server without `MOVE`). Missing folders are created first. A mail whose copy failed is neither moved nor flagged. The mailbox is reserved like for a proposal.

With a copy mailbox (`triage.copyAccountId`) the copies go there instead of `UID COPY`: the apply opens a second connection to it (only when a mail needs a copy; it may be disabled and is not reserved), creates the missing target folders, and copies mail by mail: the body is fetched read-only (`BODY.PEEK[]`, at most `MAX_MESSAGE_SIZE`), staged in `DATA_DIR/tmp` and `APPEND`ed to each target folder with its original internal date and no flags (it arrives unread). Every append is logged before the next, so a repeat does not append twice. That connection only sends `CREATE` and `APPEND`.

`ApplyResult`:

```json
{
  "runId": "uuid", "state": "partial",
  "items": [{"uid": 12, "result": "applied"}, {"uid": 13, "result": "stale", "code": "uid_gone"}],
  "counts": {"archive": 1, "trash": 0, "keep": 0, "copies": 1, "stale": 1, "failed": 0, "notApplied": 0}
}
```

- A batch in which nothing is left to do after the check (every mail stale, or failed at the check, e.g. a repeat of an applied batch) changes nothing on the mailbox and is not logged: `runId` is then missing (the `state` is still computed from the results: `succeeded` when all are stale, `failed` when mails failed). So repeats do not push real runs out of the newest-100 window.
- The answer is `200` also when mails failed; only a problem before anything was written is an error: `404 not_found`, `409 not_imap`, `409 account_disabled`, `409 backup_running`, `409 apply_unsupported` (the server has neither `MOVE` nor `UIDPLUS`; nothing was changed), `503 shutting_down`, `422` with a connection code, `400 invalid_input`.
- `result` is `applied`, `stale`, `failed` or `not_applied`; `code` says why: stale: `uidvalidity_changed`, `uid_gone`, `flagged_deleted`, `already_applied` (a kept mail whose copies already exist); failed: `unknown_target` (a key is no longer configured, or the copy mailbox no longer exists), `trash_unknown`, `gmail_copy_trash` (on Gmail, trash for a mail with copies in the same mailbox, in this item or from an earlier apply; nothing was done to the mail), `archive_unavailable`, `folder_create_failed`, `copy_failed`, `copy_account_unavailable` (the copy mailbox could not be reached or logged into, or its credentials cannot be decrypted; the mail was not changed, mails without copies were applied), `too_large` (the mail is over `MAX_MESSAGE_SIZE` and cannot be copied into the copy mailbox), `fetch_failed` (the server refused to send the mail for the copy), `move_failed`, `expunge_failed` (only on a server without `MOVE`: the copy in the destination exists, but the original could not be flagged or expunged, or the connection dropped at that step; the original may still be in the inbox, flagged `\Deleted` or not; it is not retried and a repeat does not copy it again, so tidy it up in the mail client); not applied: `connection_lost` (including a timeout of the apply), `shutting_down`. A mail not applied was not changed by the steps that are known to have finished; when the connection dropped during the very command that copies it, the server may still have executed it, so look in the target folder before applying again. The run log has what was done.
- `state` of the run: `succeeded` (nothing failed or not applied), `partial`, `failed` (nothing applied), `interrupted` (the server stopped; runs left running by a crash are marked interrupted at startup).
- `counts`: `archive`, `trash`, `keep` are applied mails by disposition, `copies` the copies made, the rest are mails by result.

`TriageRun` (history): `{id, state, errorCode, startedAt, finishedAt, counts}` with the same `counts`; `errorCode` is `connection_lost` when the connection was lost, `timeout` when the apply ran out of time, empty otherwise. The log holds identifiers, enums and counts only; the newest 100 runs per mailbox are kept and the log is deleted with the mailbox. `GET /accounts/{id}/triage/runs` answers `404 not_found` for another user's mailbox.

### Triage rules

Per mailbox, a rule maps a sender and an optional subject to a proposal. Rules hold sender addresses and subject patterns; they never appear in logs, metrics or error texts and are deleted with the mailbox.

| Method | Path | Description |
|--------|------|-------------|
| GET | `/accounts/{id}/triage/rules` | `{items: [Rule]}`, the most specific first |
| POST | `/accounts/{id}/triage/rules` | Create a rule → `201 Rule` |
| PUT | `/accounts/{id}/triage/rules/{ruleId}` | Replace the match, the action and (when given) `enabled` → `200 Rule`; `hits` and `lastUsedAt` stay |
| DELETE | `/accounts/{id}/triage/rules/{ruleId}` | `204` |

Body of create and update: `{senderKind: "address" | "domain", sender, subject?, copyTo?: [key], disposition: "keep" | "archive" | "trash", enabled?}`.

- `sender` is trimmed and lower-cased. An `address` is a mail address; a `domain` (a leading `@` is dropped) has at least two labels and also matches its subdomains.
- `subject` (at most 200 characters, empty = any) matches when the subject contains it, ignoring case. With both set, both must match.
- `copyTo` holds target keys of the mailbox's triage settings (at most 11), checked on write (`400 unknown_target`). A rule may be `keep` without copies: matching mails then stay in the inbox and are not sent to the LLM.
- `enabled` defaults to `true` on create; omitted on update it keeps the current state.

`Rule`: `{id, senderKind, sender, subject, copyTo, disposition, enabled, hits, lastUsedAt, createdAt, updatedAt}`; `lastUsedAt` is `null` until a proposal used the rule. `copyTo` may contain keys of targets removed since; they are ignored.

When several rules match a mail, the most specific wins: an address before a domain, a longer domain before a shorter one, a longer subject before a shorter or no subject, then the newest rule.

Errors: `400 invalid_input` (the message names the field), `400 unknown_target`, `404 not_found` (another user's mailbox or rule), `409 not_imap`, `409 rule_exists` (a rule with the same kind, sender and subject, ignoring case), `409 rule_limit` (500 rules per mailbox).

## Search

| Method | Path | Description |
|--------|------|-------------|
| GET | `/messages` | Search the user's archive → `{items: [Hit], total, page, pageSize}` |
| GET | `/archive/folders` | The archived folders → `{items: [{accountId, accountName, folder, messages}]}` (for the folder filter) |

Query parameters of `/messages` (all optional):

| Parameter | Meaning |
|-----------|---------|
| `q` | Full-text query (≤ 512 bytes), see below |
| `accountId` | Only messages seen in this mailbox (UUID) |
| `folder` | Only messages seen in this folder (with `accountId`: of that mailbox) |
| `from` | Substring of the sender's name or address (case-insensitive; `%` and `_` are literal) |
| `to` | Substring of a To or Cc name or address |
| `dateFrom`, `dateTo` | `YYYY-MM-DD`, inclusive, UTC; the message date (`Date` header, else the IMAP internal date or the file time) |
| `hasAttachments` | `true` or `false` (inline images do not count) |
| `sort` | `relevance` (default with `q`) or `date` (newest first; always used without `q`) |
| `page`, `pageSize` | 1-based page (default 1) and size 1..200 (default 50) |

Errors: `400 invalid_query` for a malformed parameter, `400 query_too_long` for `q`, `from`, `to` or `folder` over 512 bytes. Any text in `q` is safe: it never causes a server error.

`Hit`: `{id, date, from: {name, address}, to: [{name, address}], subject, snippet, hasAttachments, size, locations: [{accountId, accountName, folder}]}`. `id` is the message ID of `/messages/{id}`. `snippet` is plain text: with `q` the matching passage of the body, otherwise its beginning. All text is plain text and must be rendered as such.

**Query syntax:** words are matched in the subject, the sender and recipient names and addresses, the body text (HTML converted to text when there is no plain part) and the attachment file names. Several words must all match (AND). `"quoted words"` match as a phrase (an unclosed quote runs to the end). A word ending in `*` matches as a prefix (`rechn*` finds `Rechnung`). Matching is case-insensitive and ignores diacritics (`muller` finds `Müller` and the other way round); `ß` is not `ss` and `ä` is not `ae`. Operators such as `AND`, `OR`, `NOT`, `NEAR`, parentheses, `^`, `:` and `-` are searched as plain text. At most 32 terms are used; a query without letters or digits lists everything. Attachment contents are not searched.

## Messages

| Method | Path | Description |
|--------|------|-------------|
| GET | `/messages/{id}` | A message with its sanitised HTML body; `?remote=1` keeps `https` images |
| GET | `/messages/{id}/attachments/{partId}` | Download one part (decoded) |
| GET | `/messages/{id}/raw` | Download the original `.eml` |

`/messages/{id}`:

```json
{
  "id": 42, "messageId": "abc@example.com", "date": "2025-11-03T10:00:00Z",
  "from": {"name": "Max Müller", "address": "max@example.com"}, "to": [], "cc": [], "replyTo": [],
  "subject": "Rechnung", "size": 12345, "broken": false,
  "locations": [{"accountId": "uuid", "accountName": "Private", "kind": "imap", "folder": "archive/2025", "uidValidity": 1, "uid": 7, "firstSeenAt": "…"},
                {"accountId": "uuid", "accountName": "Mailstore", "kind": "import", "folder": "Inbox", "fileName": "a.eml", "firstSeenAt": "…"}],
  "attachments": [{"partId": "2", "fileName": "rechnung.pdf", "contentType": "application/pdf", "size": 2048, "inline": false}],
  "text": "plain text body", "textTruncated": false,
  "html": "<p>sanitised</p>", "remoteContentBlocked": 2
}
```

- `date` is the `Date` header, else the date used for sorting. `broken` marks a message whose MIME structure could not be read; its raw text is in `text`.
- `text` is the plain-text body (at most 2 MiB, `textTruncated` when cut). `html` is the HTML body after sanitising (empty when there is none). Clients must show `html` only in a sandboxed frame without scripts (see the web UI) and `text` as text.
- Sanitising: an allowlist keeps text formatting, tables, lists, links and images; scripts, event handlers, `javascript:` and other non-http(s)/mailto URLs, frames, objects, embeds, forms, `meta`, `base`, `link`, `style` elements, SVG and CSS with `url()`, `expression`, `@import` or escapes are removed. Links get `target="_blank" rel="noopener noreferrer"`. Inline images (`cid:`) become `data:` URIs (image types except SVG, at most 2 MiB each and 10 MiB per message). Remote images are removed and counted in `remoteContentBlocked`; with `?remote=1` `https` images stay (plain `http` never does).
- `attachments` lists every part that is not the body, including inline images (`inline: true`) and attached messages (`message/rfc822`, named after their subject). `partId` follows IMAP part numbering (`2`, `1.2`, `2.1`).
- `Cache-Control: private, no-store`.

Downloads (`/attachments/{partId}`, `/raw`) are always `Content-Disposition: attachment` with a sanitised file name (no path, quotes or control characters, at most 150 bytes; `attachment-<partId>` or `message-<id>.eml` as fallback), `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox; default-src 'none'` and `Cache-Control: private, no-store`. The content type is the part's own, except types a browser could render or run (HTML, XHTML, SVG and other XML, JavaScript, `message/rfc822`, unparseable types), which are sent as `application/octet-stream`. `/raw` is `message/rfc822`. Both need the bearer token like every route; clients fetch them and save the response, they never put a token into a URL.

Errors: `400 invalid_input` (malformed ID or part ID), `404 not_found` (unknown or another user's message, unknown part), `500 blob_corrupt` (the stored file does not match its hash) or `500 blob_missing`; error bodies never contain message content.

## Export

| Method | Path | Description |
|--------|------|-------------|
| POST | `/export/tickets` | `{accountId?}` → `201 {ticket, expiresAt}`: a download ticket for the whole archive, or for one mailbox |
| GET | `/export/download?ticket=…` | Public (the ticket is the credential). The archive as a streamed `.tar.gz` |

The ticket lets the browser download with an ordinary link, through its own download manager, without a bearer token in the URL. It is 32 random bytes (base64url), single-use, valid for 60 s, bound to the user and the scope, and held in memory only (a restart invalidates it). A user has at most one open ticket; a new one replaces the previous. The access log records the path without the query string, so tickets never reach the logs.

Ticket errors: `400 {"error":"invalid account id"}` (malformed `accountId`), `404 not_found` (unknown or another user's mailbox), `409 export_running` (an export of this user is still downloading; one at a time). Download errors, before any byte of the archive: `410 ticket_invalid` (unknown, used or expired ticket), `409 export_running`, `404 not_found` (the mailbox was deleted since the ticket was issued).

The download is `200` with `Content-Type: application/gzip`, `Content-Disposition: attachment; filename=postfach-<date>.tar.gz` (`postfach-<mailbox>-<date>.tar.gz` for one mailbox), `Cache-Control: private, no-store`, `X-Content-Type-Options: nosniff`, `X-Accel-Buffering: no` and no `Content-Length`. Every entry is a regular file below one root directory named like the file:

- `manifest.json`, the first entry: `{format: "postfach-export", version: 1, createdAt, scope: "all" | "mailbox", mailboxes: [{id, name, kind, directory}], messages: [{path, sha256, size, date, locations: [{mailboxId, folder, uidValidity?, uid?, fileName?}]}]}`, one mailbox and one message per line. `path` is relative to the root directory; `locations` are all places the message was seen in the scope, oldest first.
- `<directory>/<folder…>/<file>.eml` per message, once, at its first location in the scope: the folder split on `/` into directories; the file named `<YYYY-MM-DD>_<id>.eml` (message date, message ID) for IMAP locations or after the imported file. Every path element has control characters removed, `<>:"/\|?*` replaced by `_`, no trailing dots or spaces, no Windows device names (`CON`, `NUL`, …), is never empty, `.` or `..`, and directories never end in `.eml`. Paths are unique ignoring case; a clash gets `_<id>` before `.eml` (or `_mailbox` for a mailbox directory). The tar modification time is the message date.
- `ERRORS.txt`, the last entry, only when a message file was missing (`missing`), did not match its hash (`corrupt`) or could not be read (`unreadable`): one line `code<TAB>sha256<TAB>path` per message left out. The manifest still lists these messages.

The message list is read once when the download starts. An error after the first byte (disk or database) ends the stream, which leaves a truncated archive that `tar` and `gzip` report as damaged.
