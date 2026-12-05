# Self-hosting

Postfach runs as one container. Build the image with `task build` (tag `postfach`) and start it with `docker compose up -d` (or `task up`). Data lives in the named volume mounted on `/app/data`.

## Configuration

All settings are environment variables, validated at startup. An invalid value stops the server with a message naming the variable (never its value).

| Variable | Default | Meaning |
|----------|---------|---------|
| `PORT` | `8080` | HTTP port (1..65535) |
| `DATA_DIR` | `./data` (`/app/data` in the image) | Database and message files |
| `LOG_FORMAT` | `text` (`json` in the image) | `text` or `json` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ENVIRONMENT` | `development` (`production` in the image) | Free-form label for the startup log |
| `CORS_ORIGIN` | unset | Allowed origin for cross-origin requests (only for development) |
| `STATIC_DIR` | unset (`/app/static` in the image) | Directory of the built frontend; unset serves the API only |
| `JWT_SECRET` | required | Secret for signing login tokens, at least 32 bytes. Generate with `openssl rand -hex 32`. Changing it signs everyone out |
| `ENCRYPTION_KEY` | required | Key for the stored mailbox passwords (AES-256-GCM): 32 bytes, or base64 of 32 bytes. Generate with `openssl rand -base64 32` |
| `MAX_MESSAGE_SIZE` | `104857600` (100 MiB) | Largest message a backup or import stores, in bytes (1 MiB to 1 GiB); larger ones are skipped and reported |
| `BACKUP_INTERVAL` | `0` (off) | Run "back up all" for every user at this interval (Go duration, `0` or at least `5m`, e.g. `24h`); mailboxes still running are skipped |
| `REGISTRATION_ENABLED` | unset | Unset: sign-up is open until the first user exists. `true`: always open. `false`: always closed |
| `AUTH_RATE_LIMIT` | `10` | Login and sign-up requests per client IP and window; `0` disables the limit |
| `AUTH_RATE_WINDOW` | `1m` | Window of the rate limit (Go duration, positive) |
| `TRUST_PROXY` | `false` | Take the client IP from `X-Real-IP` / `X-Forwarded-For`. Only enable behind a reverse proxy that sets these headers |

## Backups

A backup copies every new message of the selected folders into the archive:

- **Read-only:** Postfach opens folders with `EXAMINE` and downloads with `BODY.PEEK[]`, so it never changes the mailbox, not even the read flag. It never moves, copies, deletes or flags anything.
- **Incremental:** per folder it remembers the `UIDVALIDITY` and the highest message UID it has finished, and next time asks only for newer UIDs. A folder without new mail is not even searched. When the server changes a folder's `UIDVALIDITY` (e.g. after a server migration), the folder is read again from the start; messages already in the archive are recognised by content and not stored twice.
- **Deduplicated:** a message is stored once however many folders, runs or mailboxes it appears in (Gmail labels included). Each place it was seen is recorded.
- **Resumable:** each message is committed on its own, and the folder's position only advances after the commit. A dropped connection or a stopped server loses at most the message in transfer; the next run continues there. Runs that were running when the server stopped are shown as `interrupted`.
- **Problems:** a message larger than `MAX_MESSAGE_SIZE` is skipped and listed in the run. A message the server refuses to deliver is tried again by the next two runs and then given up. A missing folder is reported; the other folders still run. Logs contain IDs, counts and error codes only.
- **Retention:** mail deleted or moved on the server stays in Postfach. Only deleting a mailbox in Postfach removes mail (and only messages no other mailbox holds).
- Backups start by hand ("Back up now" per mailbox, "Back up all") or every `BACKUP_INTERVAL`. One mailbox never has two runs at once. On shutdown, running backups stop at a message boundary (the server waits up to 15 s).

## Data directory

Everything Postfach keeps lives in `DATA_DIR` (`/app/data` in the container):

- `postfach.db` (with `postfach.db-wal` and `postfach.db-shm`): SQLite database with users, mailboxes, message metadata, locations and the full-text index.
- `messages/ab/cd/<sha256>.eml`: every stored message once, as its original bytes, named by the SHA-256 of its content.
- `tmp/`: staging files of messages being written. Files older than 24 hours are removed at startup.

The server refuses to start when `DATA_DIR` cannot be created or written.

## Importing a Mailstore Home archive

Postfach can take over the archive of Mailstore Home through its EML export:

1. In Mailstore Home choose **Export Email to → Directory in the File System (EML format)** and export the archive (keep the folder structure).
2. Mount the export directory read-only into the container, e.g. in `compose.yml`: `- ./mailstore-export:/import:ro`, and recreate the container.
3. Run the import as the user who should own the mail (the account you sign in with):

   ```sh
   docker exec postfach /app/postfach import-eml --user you@example.com --account-label "Mailstore" /import
   ```

What it does:

- It reads the same configuration as the server and can run while the server is running.
- It walks the directory recursively and imports every `*.eml` file (any case); other files and symbolic links are ignored. Files larger than 100 MiB are skipped.
- The messages go into a mailbox of kind "Import" named after `--account-label`; a later run with the same label adds to it. The directory structure becomes the folders (files directly in the directory are in folder `/`).
- A message whose bytes are already archived (from IMAP or an earlier import) is not stored again. In addition, for imports only, a file whose `Message-ID`, `Date` and `From` address all equal a stored message counts as a duplicate, because exports may re-encode a message. A re-encoded copy whose `Message-ID`, `Date` or `From` differ from its IMAP copy is kept as a separate message.
- Running it again with the same directory stores nothing new.
- It prints progress every 500 files and a summary (`files`, `stored`, `duplicates`, `skipped`, `failed`); only the paths of failed files are printed, never message headers or contents. Exit code: `0` when the import ran (even with failed files), `1` when it could not start (unknown user, missing or unreadable directory) or was interrupted, `2` for wrong arguments.

## Health and metrics

- `GET /healthz` — the process is up.
- `GET /readyz` — the database answers and the data directory is writable.
- `GET /metrics` — Prometheus metrics: HTTP requests (`http_requests_total`, `http_request_duration_seconds`, `http_active_requests`, labelled by method, route pattern and status), Go and process metrics, `postfach_archive_messages` (stored messages of all users), `postfach_backup_runs_total{outcome="succeeded|partial|failed|interrupted"}`, `postfach_backup_messages_total{result="stored|duplicate|skipped|failed"}`, `postfach_backup_bytes_total` and `postfach_backup_run_duration_seconds`. No label contains a mailbox name, host or address.

## Secrets

Create the two required secrets once and keep them in `.env` next to `compose.yml` (readable only by you):

```sh
umask 077
printf 'JWT_SECRET=%s\nENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -base64 32)" > .env
```

`ENCRYPTION_KEY` encrypts the mailbox passwords in the database. Keep it with your backups: without it the stored passwords cannot be decrypted, and every mailbox has to get its password entered again (the API answers `credentials_unreadable`). Mail itself is not encrypted by Postfach; use disk encryption for that.

## Mailboxes

Mailboxes are added in the web UI under "Mailboxes". Postfach only reads from them.

- **Security:** `TLS` (implicit TLS, usually port 993) is the default and recommended. `STARTTLS` (usually port 143) upgrades a plain connection. `None` sends the password and all mail unencrypted and is only for a trusted network. Certificates are always verified; self-signed server certificates are not supported.
- **Gmail:** use `imap.gmail.com`, port 993, TLS, and an [app password](https://myaccount.google.com/apppasswords) (needs 2-step verification and IMAP enabled in the Gmail settings).
- "Test connection" and "Load folders" make the server open a connection to the host and port entered by a signed-in user. With registration closed after the first user, that is only you.
