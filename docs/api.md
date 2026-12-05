# REST API reference

Paths in the tables are relative to `/api/v1` unless they start with `/api/version` or a root path. Requests and responses are JSON. Errors have the shape `{"error": "<message>", "code": "<code>"}`; `code` is a stable machine-readable value where the endpoint defines one, and messages never contain credentials or mail content. A JSON body over 1 MiB is refused with `413` and code `body_too_large`; unknown fields are refused with `400`.

Protected routes need `Authorization: Bearer <token>` (a login JWT).

## Service

| Method | Path | Description |
|--------|------|-------------|
| GET | `/healthz` | Liveness: `{"status":"ok"}` |
| GET | `/readyz` | Readiness: `200 {"status":"ok"}` when the data directory is writable, else `503` |
| GET | `/metrics` | Prometheus metrics (HTTP request counters and durations by route pattern) |
| GET | `/api/version` | `{"version", "commit"?, "buildDate"?}` |
