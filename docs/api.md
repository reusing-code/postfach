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
