# REST API reference

Paths in the tables are relative to `/api/v1` unless they start with `/api/version` or a root path. Requests and responses are JSON. Errors have the shape `{"error": "<message>", "code": "<code>"}`; `code` is a stable machine-readable value where the endpoint defines one, and messages never contain credentials or mail content. A JSON body over 1 MiB is refused with `413` and code `body_too_large`; unknown fields are refused with `400`.

Protected routes need `Authorization: Bearer <token>` (a login JWT). Every `/api/v1/*` route except `/auth/register`, `/auth/login` and `/auth/config` is protected; without a valid token it answers `401 {"error":"unauthorized"}`. A token is refused when it is expired, signed with another secret, belongs to a deleted user, or was issued before the user's last password change.

## Service

| Method | Path | Description |
|--------|------|-------------|
| GET | `/healthz` | Liveness: `{"status":"ok"}` |
| GET | `/readyz` | Readiness: `200 {"status":"ok"}` when the database answers and the data directory is writable, else `503` |
| GET | `/metrics` | Prometheus metrics (HTTP request counters and durations by route pattern) |
| GET | `/api/version` | `{"version", "commit"?, "buildDate"?}` |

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
  "createdAt": "2026-12-05T10:00:00Z", "updatedAt": "2026-12-05T10:00:00Z"
}
```

`kind` is `imap`, or `import` for archives created by the `import-eml` command (no connection fields: `host` and `username` are empty, `port` is 0, `security` is `""`). The password is never returned; `hasPassword` says whether one is stored. Folder names are UTF-8 (IMAP modified UTF-7 is handled on the wire).

Create/update body (IMAP accounts): `{name, enabled?, host, port?, security?, username, password?, folders?}`.

- `name` 1..100 characters (trimmed); `host` a host name or IP address without scheme, path or spaces (≤ 253 bytes); `port` 1..65535, default 993; `security` `tls` (default, implicit TLS), `starttls` or `none` (unencrypted); `username` 1..320 bytes.
- `password` is required on create (≤ 1024 bytes, no line breaks). On update, a missing or empty `password` keeps the stored one.
- The stored password is reused only while `host` (compared case-insensitively), `port`, `security` and `username` stay as stored. An update that changes any of them without a `password` is `400 password_required` and changes nothing; this keeps a stolen session token from sending the stored password to another server or over a weaker connection.
- `folders`: at most 200 selections, names 1..1024 bytes without control characters; duplicates are merged. `includeSubfolders` also selects every folder below it, by the server's hierarchy delimiter.
- `enabled` defaults to `true` on create and keeps its value on update when missing.
- PUT replaces the connection fields and the folder list.
- Violations: `400 invalid_input` with a message naming the rule.
- An import account takes only `{name, enabled?}`; any other field is `409 not_imap`.
- Another user's account, or an unknown ID, is `404 not_found`.
- `DELETE` removes the account, its stored password and every location of its messages. Messages that no other account (IMAP or import) of the user still holds are deleted with their index rows and files; a file stays while any other message row (of any user) has the same content. Nothing else ever deletes archived mail.

Connection body of `/accounts/test` and `/accounts/folders`: `{accountId?, host, port?, security?, username, password?}`. With `accountId` and no `password`, the stored password of that account is used, but only when `host`, `port`, `security` and `username` equal the stored ones; otherwise the answer is `400 password_required` and no connection is made (`404` for another user's account, `409 not_imap` for an import account). Without `accountId`, `password` is required. Each call has a 30 s overall timeout. TLS certificates are always verified.

Connection errors are `422 {"error", "code"}` with a fixed message; the server's own text is never returned:

| Code | Meaning |
|------|---------|
| `auth_failed` | The server refused the username or password |
| `connect_failed` | The host could not be resolved or the port refused the connection |
| `tls_failed` | TLS handshake or certificate verification failed, or the server refused STARTTLS |
| `timeout` | No greeting, login or answer in time (dial 15 s, greeting and login 15 s) |
| `protocol_error` | The server answered something unexpected |
| `credentials_unreadable` | The stored password cannot be decrypted with the current `ENCRYPTION_KEY` |

`Folder`: `{name, delimiter, specialUse, selectable, messages?}`. `delimiter` is the server's hierarchy delimiter (`/` or `.`, `""` for a flat folder); `specialUse` holds `all`, `archive`, `drafts`, `flagged`, `junk`, `sent`, `trash` or `important`; `selectable` is false for `\Noselect` folders (containers); `messages` is present when the server supports `LIST-STATUS`.
