# Self-hosting

Postfach runs as one container: the Go server serves the web UI and the API on port 8080 and keeps all data in `/app/data`. The image runs as an unprivileged user (`postfach`) and has `/app/postfach` as its entrypoint (`serve` is the default command).

## Installation

1. Get [compose.yml](../compose.yml). It runs the published image `ghcr.io/reusing-code/postfach` (tags in [Publishing a release](releases.md); `X.Y` follows the patch releases of a minor version). To build the image yourself instead, run `task build` (needs Docker, [Task](https://taskfile.dev) and Bun, which reads the pinned versions) and set `image: postfach:latest`.

2. Create the secrets in `.env` next to `compose.yml`, readable only by you:

   ```sh
   umask 077
   printf 'JWT_SECRET=%s\nENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -base64 32)" > .env
   ```

3. Start it:

   ```sh
   docker compose up -d
   ```

   `compose.yml` publishes port 8080 and keeps the data in the named volume `app-data` on `/app/data`. Optional settings are listed there as comments.

4. Open the web UI and create your account. Sign-up is open only until the first user exists (see `REGISTRATION_ENABLED`).

**Upgrades:** `docker compose pull && docker compose up -d` (for a new minor version, change the tag in `compose.yml` first). Database migrations run at startup; back up the data directory first (see below).

## Configuration

All settings are environment variables, validated at startup. An invalid value stops the server with a message that names the variable, never its value.

| Variable | Default | Meaning |
|----------|---------|---------|
| `JWT_SECRET` | required | Secret for signing login tokens, at least 32 bytes (`openssl rand -hex 32`). Changing it signs everyone out |
| `ENCRYPTION_KEY` | required | Key for the stored mailbox passwords (AES-256-GCM): 32 bytes, or base64 of 32 bytes (`openssl rand -base64 32`) |
| `PORT` | `8080` | HTTP port, 1..65535 |
| `DATA_DIR` | `./data` (`/app/data` in the image) | Database and message files; must be writable |
| `STATIC_DIR` | unset (`/app/static` in the image) | Directory of the built web UI; unset serves the API only |
| `LOG_FORMAT` | `text` (`json` in the image) | `text` or `json` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ENVIRONMENT` | `development` (`production` in the image) | Free-form label in the startup log |
| `CORS_ORIGIN` | unset | Allowed origin for cross-origin requests; only needed for development |
| `REGISTRATION_ENABLED` | unset | Unset: sign-up is open until the first user exists. `true`: always open. `false`: always closed |
| `AUTH_RATE_LIMIT` | `10` | Login and sign-up requests per client IP and window, ≥ 0; `0` disables the limit |
| `AUTH_RATE_WINDOW` | `1m` | Window of the rate limit (Go duration, > 0) |
| `TRUST_PROXY` | `false` | Take the client IP from `X-Real-IP` / `X-Forwarded-For` (for the rate limit). Enable only behind a reverse proxy that sets these headers |
| `MAX_MESSAGE_SIZE` | `104857600` (100 MiB) | Largest message a backup or import stores, in bytes, 1048576 (1 MiB) to 1073741824 (1 GiB); larger ones are skipped and listed. The skip is remembered: after you raise the limit, the next backup fetches those messages once, and a message still over the limit is not looked at again. Skips recorded by Postfach 0.3.0 or earlier are not remembered, see [Backups](#backups) |
| `BACKUP_INTERVAL` | `0` (off) | Run "back up all" for every user at this interval (Go duration: `0`, or at least `5m`, e.g. `24h`); mailboxes whose backup is still running are skipped |
| `LLM_BASE_URL` | unset (rules only) | Base URL of an OpenAI-compatible endpoint (absolute http(s) URL, e.g. `https://api.openai.com/v1`); Postfach calls `POST {LLM_BASE_URL}/chat/completions` with a strict JSON schema. Unset, inbox triage works with the mailbox's triage rules only and sends nothing anywhere |
| `LLM_MODEL` | unset | Model name; required with `LLM_BASE_URL` |
| `LLM_API_KEY` | unset | Bearer key for the endpoint; optional (a local server may not need one) |
| `LLM_TIMEOUT` | `60s` | Timeout of one LLM call (Go duration, > 0) |

**`ENCRYPTION_KEY`** encrypts the mailbox passwords in the database. Keep it together with your backups of the data directory: without it the stored passwords cannot be decrypted, and every mailbox needs its password entered again (connection tests and backups report `credentials_unreadable`). Postfach does not encrypt the mail itself; use disk encryption for that.

### LLM endpoint and the data sent to it

The LLM settings are for inbox triage and are off by default; with `LLM_BASE_URL` unset nothing is ever sent anywhere and triage applies only your rules. `LLM_MODEL` or `LLM_API_KEY` without `LLM_BASE_URL`, a `LLM_BASE_URL` without `LLM_MODEL`, a base URL that is not an absolute http(s) URL and a non-positive `LLM_TIMEOUT` stop the server at startup. The startup log says `llm enabled` or `llm disabled` and never shows the URL, model or key.

When the feature is used, the endpoint receives, for each inbox mail being triaged that none of the mailbox's triage rules matches: the sender's name and address, the subject, the date, the file names and content types of the attachments, and a plain-text excerpt of at most 2000 characters of the body. It does not receive recipients (To, Cc, Bcc), other headers, mail HTML, folder names or attachment content. Use an endpoint you trust with this data. Prompts and answers are never logged, and error messages returned to the web UI never contain text of the endpoint.

## Reverse proxy

Postfach speaks plain HTTP; put a TLS-terminating reverse proxy in front of it when it is reachable from other machines, and set `TRUST_PROXY=true` so the login rate limit sees the real client IP. Downloads of large messages are streamed, so do not limit response time too strictly.

Caddy:

```caddyfile
mail.example.com {
	reverse_proxy postfach:8080
}
```

nginx:

```nginx
server {
    listen 443 ssl;
    server_name mail.example.com;
    # ssl_certificate ...

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_read_timeout 300s;
    }
}
```

The server sends its own security headers (a Content Security Policy for the web UI, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`); the proxy does not need to add any.

## Mailboxes

Add mailboxes in the web UI under **Mailboxes → Add mailbox**: name, IMAP server, port, security, username and password. **Test connection** checks the login; **Load folders** lists the server's folders to pick from. A folder with **Include subfolders** also backs up every folder below it, now and later (e.g. `archive` with `archive/2024`, `archive/2025`, …). Folders that disappear are reported as missing; the others still run.

- **Security:** `TLS` (implicit TLS, usually port 993) is the default and recommended. `STARTTLS` (usually port 143) upgrades a plain connection. `None` sends the password and all mail unencrypted and is only for a trusted network. If the port expects TLS but the mailbox is set to `None` or `STARTTLS`, the connection test says so after about a second (`tls_required`). Certificates are always verified; servers with self-signed certificates are not supported.
- The password is stored encrypted and never shown again; leave the field empty when editing to keep it. The stored password is only used for the stored server, port, security and username: change any of them and you must enter the password again (so a stolen session cannot send it elsewhere).
- Changing the server, port or username makes the next backup read every folder from the start, as for a new mailbox; messages already archived are recognised and not stored twice.
- **Test connection** and **Load folders** make the server connect to the host and port a signed-in user enters. With sign-up closed after the first user, that is only you.
- A mailbox without a selected folder is skipped by **Back up all** and the schedule (the mailboxes list says so); **Back up now** reports `no_folders`.
- A disabled mailbox is skipped by "Back up all" and the schedule. Deleting a mailbox removes its settings, its backup history and the messages no other mailbox holds.

### Gmail

Gmail is an ordinary IMAP mailbox with an app password:

1. Turn on 2-Step Verification for the Google account.
2. Create an app password at <https://myaccount.google.com/apppasswords> (the name is free, e.g. "Postfach"). Google shows 16 letters once; copy them.
3. Make sure IMAP access is enabled in Gmail (**Settings → See all settings → Forwarding and POP/IMAP**, if your account still shows the option).
4. In Postfach: server `imap.gmail.com`, port `993`, security `TLS`, username = your Gmail address, password = the app password (spaces do not matter to Google, but enter it without them to be safe).

Gmail shows labels as folders. System folders sit under `[Gmail]` and are named in the account's language, e.g. `[Gmail]/Sent Mail` or `[Gmail]/Gesendet`, `[Gmail]/All Mail` or `[Gmail]/Alle Nachrichten`; **Load folders** shows the real names. A message with several labels appears in several folders, and `[Gmail]/All Mail` contains every message: Postfach stores each message once anyway and records every label it was seen under, so selecting `All Mail` together with labels costs only download time. Gmail limits how much a client may download per day; a very large first backup may stop with errors and simply continues with the next run.

Inbox triage works on Gmail with a few differences; see [Triage on Gmail](#triage-on-gmail).

If Google ever stops accepting app passwords, Postfach would need OAuth sign-in, which it does not have yet.

## Backups

A backup copies every new message of the selected folders into the archive:

- **Read-only:** folders are opened with `EXAMINE` and messages downloaded with `BODY.PEEK[]`, so a backup never changes the mailbox, not even the read flag. Nothing is moved, copied, deleted or flagged. (Only [inbox triage](#inbox-triage), which you start and confirm yourself, ever changes a mailbox.)
- **Incremental:** per folder Postfach remembers the `UIDVALIDITY` and the highest UID it has finished, and next time asks only for newer UIDs; a folder without new mail is not even searched. When the server changes a folder's `UIDVALIDITY` (e.g. after a server migration), the folder is read again from the start, and messages already in the archive are recognised by content and not stored twice.
- **Deduplicated:** a message (identified by the SHA-256 of its bytes) is stored once however many folders, runs or mailboxes it appears in; every place it was seen is recorded and shown.
- **Resumable:** each message is committed on its own, and the folder's position only advances after the commit. A dropped connection or a stopped server loses at most the message in transfer; the next run continues there. Runs that were running when the server stopped are shown as `interrupted`.
- **Problems are reported, not fatal:** messages larger than `MAX_MESSAGE_SIZE` are skipped and listed once; the skip is remembered, so after you raise the limit the next backup fetches them, and while they are over the limit they are neither downloaded nor reported again; a message the server refuses to deliver, or leaves out of its answer, is counted as failed, tried again by the next two runs and then given up (the messages after it are not downloaded again); a missing folder is reported; a connection error fails that folder and the next folder reconnects. The run history (newest 100 runs per mailbox) shows the counters and every issue.
- **Messages skipped by an earlier version:** versions up to 0.3.0 did not remember messages skipped as too large, so raising `MAX_MESSAGE_SIZE` does not fetch them. To get them, make Postfach read the mailbox again from the start (messages already archived are recognised by content and not stored twice): the folder's `UIDVALIDITY` changes on the server, or you change the host, port or username of the mailbox, or you delete the mailbox and add it again (this removes the messages no other mailbox holds, so everything is downloaded again).
- **Retention:** mail deleted or moved on the server stays in Postfach. Only deleting a mailbox in Postfach removes mail, and only messages no other mailbox (or import) holds.
- Backups start by hand (**Back up now** per mailbox, **Back up all**) or every `BACKUP_INTERVAL`. A mailbox never has two runs at once. "Back up all" and the schedule skip a mailbox without any selected folder; **Back up now** on it fails with `no_folders`. On shutdown, running backups stop at a message boundary; the server waits up to 15 s for them.

## Inbox triage

For a mailbox, **Triage** reads the next 200 mails of the live inbox and shows a proposed action for each: copy to the paperless folder and to your Kontor folders, and then keep, move to `archive/<year>` or move to Trash. The proposal comes from your triage rules and, for the mails no rule matches, from the LLM when `LLM_BASE_URL` is set (see [LLM endpoint](#llm-endpoint-and-the-data-sent-to-it)); without an LLM those mails are proposed as keep. You configure the target folders, the archive pattern (default `archive/{year}`, the year of the mail's date in UTC) and an optional Trash folder in the mailbox settings. The LLM only chooses from these options; it never sees a folder name or can name one.

- **In the web UI:** a **Triage** button appears next to **Back up now** for each enabled IMAP mailbox (with or without an LLM). **Analyze inbox** shows the proposal; you tick the mails, adjust copies and actions, press **Review and apply**, read the summary (counts, folders that will be created, a warning when the Trash folder is part of the backup) and confirm. Each mail shows whether a rule or the AI proposed it; **Make this a rule** on a mail creates a rule from its sender (or its domain) and your current choice for it. **Rules** (on the triage page, and the rules button of the mailbox) lists a mailbox's rules with how often they matched; there you add, edit, switch off and delete them. Applied triage is listed on the same page as the triage.
- **Proposing is read-only:** the inbox is opened with `EXAMINE` and read with `BODY.PEEK` (sender, subject, date, attachment names, the start of the text), so nothing about the mailbox changes, not even the read flag. Nothing about the mails is stored by Postfach; the proposal exists only in the answer to your request. The LLM may be slow: a proposal takes up to a few minutes for 200 mails (batches of 40 per LLM call).
- **No backup needed:** triage works on the live mailbox, independent of the archive. Run it before the backup, so what you trash never reaches the archive. Mail an earlier backup already archived stays archived.
- **Keep Trash and Junk out of the backup:** do not select the Trash or Junk folder, or a parent folder with "Include subfolders" that contains them, for backup; otherwise trashed mail would still be archived. The triage page warns when the Trash folder is covered by the backup selection.
- **Trash folder:** the folder with the `\Trash` special-use attribute, or the Trash folder set in the mailbox settings (which wins). Without either, "move to Trash" is not offered.
- **Applying is confirmed per batch** and the only thing in Postfach that writes to a mailbox. Nothing changes before you confirm; the confirmation lists how many mails are copied, moved and trashed and which folders will be created. Postfach then, for every mail in this order: copies it to each chosen target folder, then moves it. Missing folders (targets, Trash, `archive/<year>`) are created first. Mail is moved with `MOVE`; on a server with `UIDPLUS` but without `MOVE` Postfach copies the mail, marks the original `\Deleted` and expunges exactly those UIDs (`UID EXPUNGE`), so mail that someone else flagged `\Deleted` is never removed. A server with neither `MOVE` nor `UIDPLUS` gets suggestions only: apply is refused, because a plain `EXPUNGE` could remove other mail. Postfach never sends a plain `EXPUNGE`, never deletes or renames a folder and never changes mail in another way.
- **Delete means Trash:** a mail you delete is moved to the Trash folder, not removed. Emptying Trash is up to you. On a server without `MOVE`, if the flag or expunge step of the fallback fails (or the connection drops there), the mail sits in the destination folder and the original may still be in the inbox, flagged `\Deleted` or not: Postfach reports it as failed (`expunge_failed`), remembers it, and a repeat neither copies it again nor removes anything; remove or restore the original in your mail client. Nothing is lost.
- **Per mail, independent:** a mail that changed since the proposal (the inbox was renumbered, the mail was moved or deleted, or someone flagged it `\Deleted`) is skipped as stale; a refused copy leaves that mail where it is; a dropped connection stops the apply and reports the remaining mails as not applied. Applying the same batch twice copies nothing twice (neither to the target folders nor to archive or Trash), with one exception: if the connection drops during the very command that copies a mail, the server may have executed it without Postfach knowing, so check the folder before repeating. The copy bookkeeping is per target, not per folder: changing the folder of an existing target does not re-copy mail already copied to it, and a changed target keeps its old record (remove the target and add a new one to start over). Large batches run in chunks of 100 mails; when the server stops, an apply ends at a chunk boundary and the run log shows exactly what was done.
- **Run log:** every apply is recorded (newest 100 per mailbox) with counts per action and result: identifiers and codes only, never subjects, addresses, folder names or content.
- **Copy targets in another mailbox:** in the triage settings, **Copy targets in** can name another IMAP mailbox of yours (it may be disabled; for example a plain IMAP account whose paperless and Kontor folders your consumers read). The paperless and Kontor folders are then folders of that mailbox, and **Load folders** lists its folders. IMAP cannot copy between accounts, so the apply fetches each such mail read-only (`BODY.PEEK[]`, so not even the read flag changes), stages it in `DATA_DIR/tmp` (mails over `MAX_MESSAGE_SIZE` fail with `too_large` and stay in the inbox) and uploads it with `APPEND` over a second connection, with its original date and unread, so consumers that look for new mail pick it up. Only then is the mail moved as usual. Missing target folders are created in that mailbox; the connection there sends nothing but `CREATE` and `APPEND`. If that mailbox cannot be reached, the mails that need copies fail (`copy_account_unavailable`) and the others are applied. The bookkeeping works as for normal copies, so a repeat does not upload a mail twice; switching the copy mailbox keeps the record of copies already made. If the copy mailbox is deleted, its targets count as removed until you choose another one.
- **Gmail:** works, but copies are labels there; see [Triage on Gmail](#triage-on-gmail).
- **The archive is never touched:** triage does not read or change Postfach's archive. Mail an earlier backup already stored stays archived.
- **While it runs,** the mailbox is reserved: a backup cannot start and the mailbox cannot be deleted, and the mailbox shows as queued in the list.
- **Rules:** per mailbox, a rule maps a sender address or domain (subdomains included), optionally with a text the subject must contain, to copies and an action. A mail a rule matches gets the rule's proposal; its body is not read and it is not sent to the LLM. When several rules match, the most specific wins (address before domain, longer domain before shorter, with subject before without, then the newest). Rules store sender addresses and subject texts in the database; they never appear in logs or metrics and are deleted with the mailbox.
- If the LLM does not answer, the mails are shown unchanged (keep) with a notice; nothing is applied.

### Triage on Gmail

Gmail shows labels as folders, so the same triage actions mean something slightly different there. Postfach recognises Gmail by its `X-GM-EXT-1` capability and says so on the triage page. What each action does was checked against a real Gmail account (`imapx/gmail_probe_test.go`, see [development](development.md#tests)):

- **Copy = label:** copying a mail to the paperless or a Kontor folder adds that label to the same mail; it stays in the inbox and in `All Mail`.
- **Archive = Gmail's archive plus a label:** moving to `archive/<year>` takes the mail out of the inbox and labels it `archive/<year>`; the copy labels stay, and the mail stays in `All Mail`. For Gmail's plain archive without a year label, set the archive pattern to the `All Mail` folder as **Load folders** shows it (e.g. `[Gmail]/All Mail` or `[Gmail]/Alle Nachrichten`).
- **Trash removes every label:** the Trash folder is found by its special use (named in the account's language, e.g. `[Gmail]/Trash` or `[Gmail]/Bin`). Moving a mail there removes all its labels, the copies included, and Gmail deletes mail in Trash after 30 days. So on Gmail a mail with copies is never moved to Trash: the triage page does not offer Trash for a mail with a ticked copy, or with a copy from an earlier triage, and no copies while Trash is chosen; a rule or AI proposal of copies plus Trash is shown as archive (keep if no archive folder resolves) with the reason; an apply refuses the combination for that mail (`gmail_copy_trash`) and does nothing to it.
- **No expunge settings involved:** Gmail supports `MOVE`, so Postfach never flags and expunges there; Gmail's IMAP settings "Auto-Expunge" and "When a message is marked as deleted and expunged" do not affect triage.
- **`All Mail` and the backup:** Trash and Spam are not part of `All Mail`, so a backup of `All Mail` does not reach mail triage moved to Trash. Archived mail stays in `All Mail` (and in its archive label), so it is backed up either way. The warning about the Trash folder in the backup still applies, e.g. when `[Gmail]` is selected with "Include subfolders".
- **Paperless and Kontor reading the copy label:** their copy is the same mail as the archived one. When they are done with a mail, they should remove it from their folder by flagging it `\Deleted` and expunging it (Gmail then only removes that label; the archived mail stays) or leave it there. A consumer that moves the mail from its folder to Trash trashes the archived mail too.
- **Copy targets in another mailbox avoid all of this:** with [copy targets in another mailbox](#inbox-triage) (e.g. a plain IMAP account), a copy is an independent mail there. Such mails may be copied and moved to Trash in the same apply, consumers may trash their copy without touching the Gmail mail, and the triage page shows no Gmail restrictions. Copies made into the Gmail mailbox itself before the switch are still labels: Trash stays blocked for those mails.

## Importing a Mailstore Home archive

Postfach takes over an existing Mailstore Home archive through its EML export.

1. **Export in Mailstore Home:** choose **Export Email to → Directory in the File System (EML format)**, select the archive folders (or the whole archive) and a target directory, and keep the folder structure. Copy the export to the Docker host, e.g. to `./mailstore-export` next to `compose.yml`.
2. **Mount it read-only** by enabling the commented line in `compose.yml`:

   ```yaml
       volumes:
         - app-data:/app/data
         - ./mailstore-export:/import:ro
   ```

   and recreate the container: `docker compose up -d`. The files must be readable by the container's user (world-readable is enough: `chmod -R a+rX mailstore-export`).
3. **Run the import** for the Postfach user who should own the mail (the email you sign in with):

   ```sh
   docker compose exec postfach /app/postfach import-eml --user you@example.com --account-label "Mailstore" /import
   ```

   (With plain Docker: `docker exec <container> /app/postfach import-eml …`.) The server keeps running; the import uses the same configuration and data directory.

What the import does:

- It walks `/import` recursively and imports every `*.eml` file (any case). Other files and symbolic links are ignored. Files larger than `MAX_MESSAGE_SIZE` and empty files are skipped.
- The messages go into a mailbox of kind **Import** named after `--account-label`; a later run with the same label adds to it. The directory structure becomes the folders (files directly in `/import` are in folder `/`), so the search's folder filter works as in Mailstore. Messages without a `Date` header are sorted by the file's time.
- A message whose bytes are already archived (from IMAP or an earlier import) is not stored again; it only gets the import location.
- **Import-only duplicate rule:** exports may re-encode a message, so for imports a file also counts as a duplicate when its non-empty `Message-ID`, its `Date` and its `From` address all equal those of a stored message. IMAP backups never use this rule. A consequence: a re-encoded export copy whose `Message-ID`, `Date` or `From` differs from its IMAP copy is kept as a separate message, and both show up in the search.
- Running it again with the same directory stores nothing new (everything counts as `duplicates`), so an interrupted import can simply be started again.
- Output: progress every 500 files and a summary line `summary: files=… stored=… duplicates=… skipped=… failed=…`. Only the relative paths of failed files are printed, never headers or contents.
- Exit code: `0` when the import ran (also with failed files), `1` when it could not start (unknown user, missing or unreadable directory, invalid label) or was interrupted (Ctrl-C), `2` for wrong arguments.

The import mailbox appears under **Mailboxes** with an "Import" badge. It has no connection and no backups; you can rename, disable or delete it like any mailbox. Remove the mount again once the import is done.

## Data directory and backing up Postfach

Everything lives in `DATA_DIR` (`/app/data`, the `app-data` volume):

- `postfach.db` with `postfach.db-wal` and `postfach.db-shm`: the SQLite database (users, mailboxes with encrypted passwords, message metadata, where each message was seen, the full-text index, backup state and history).
- `messages/ab/cd/<sha256>.eml`: each message once, as its original bytes, named by the SHA-256 of its content. Files are checked against their name before they are served.
- `tmp/`: staging files of messages being written; files older than 24 hours are removed at startup.

The server refuses to start when `DATA_DIR` cannot be created or written; `/readyz` reports when it stops being writable.

To back up Postfach, copy the whole data directory together with `.env` (for `ENCRYPTION_KEY`). For a consistent copy stop the container first, e.g.:

```sh
docker compose stop
docker run --rm -v <project>_app-data:/data:ro -v "$PWD":/backup alpine tar czf /backup/postfach-data.tgz -C /data .
docker compose start
```

(`docker volume ls` shows the volume's real name.) Without stopping, take the database with SQLite's online backup (`sqlite3 postfach.db ".backup /backup/postfach.db"`) and then copy `messages/`; copying `messages/` after the database is safe because message files are only added, and a file without a database row is harmless. Postfach has no built-in backup of its data directory; the export below is a copy of the mail only.

### Exporting the archive

**Settings → Download archive** downloads all mail of the signed-in user as one `.tar.gz`; the download button of a mailbox under **Mailboxes** exports only that mailbox. It is a second, self-contained copy of the mail that needs neither Postfach nor its database to read:

```
postfach-2026-12-06/
  manifest.json
  Private/INBOX/2025-11-03_42.eml
  Private/[Gmail]/All Mail/2025-11-04_43.eml
  Mailstore/Archiv/2020/a.eml
  ERRORS.txt                       (only when files could not be read)
```

- **Each message once**, as its original bytes, under the mailbox and folder where it was seen first (`/` in folder names makes subdirectories). IMAP messages are named `<date>_<id>.eml`, imported ones keep their file name. Names are made safe for Linux, macOS and Windows (no `..`, control or reserved characters, unique ignoring case), so a name may differ from the folder's real one.
- **`manifest.json`** (the first file) lists the mailboxes (`id`, `name`, `kind`, `directory`) and, one per line, every message with its `path`, `sha256`, `size`, `date` and all its `locations` (mailbox, folder, UID or file name), including the ones that are not reflected in the directory tree. A single-mailbox export lists only that mailbox's locations.
- **Checked:** every file is verified against its SHA-256 before it is added. A missing or damaged file is left out and listed in `ERRORS.txt` (code, SHA-256, path); the export goes on.
- **Streamed:** the archive is built while it downloads, straight from `messages/`. Nothing is written to disk and nothing needs cleaning up, but the size is unknown in advance and an interrupted download starts again from the beginning. Messages stored by a backup after the download started are not in it. Each user can run one export at a time.
- **Restore:** unpack it and import a mailbox directory with `import-eml` (see above), e.g. `import-eml --user you@example.com --account-label "Private" postfach-2026-12-06/Private`. The folders come back from the directory tree; extra locations from the manifest are not restored.

The browser starts the download with a link that holds a single-use ticket (valid 60 s, never the session token; tickets are lost on a restart). Behind nginx the response is not buffered (`X-Accel-Buffering: no`); a long download needs no special timeout because data keeps flowing.

Database writes are committed with SQLite's `synchronous=NORMAL` in WAL mode: a crash of the process loses nothing committed, a power loss may roll back the last few messages, which the next backup run fetches again.

## Health, metrics and logs

- `GET /healthz`: the process is up.
- `GET /readyz`: the database answers and the data directory is writable (`503` otherwise).
- `GET /metrics`: Prometheus metrics:
  - HTTP: `http_requests_total{method,route,code}`, `http_request_duration_seconds{method,route}`, `http_active_requests` (`route` is the route pattern, never a concrete ID or query);
  - Go runtime and process metrics;
  - `postfach_archive_messages`: stored messages of all users;
  - `postfach_backup_runs_total{outcome="succeeded|partial|failed|interrupted"}`, `postfach_backup_messages_total{result="stored|duplicate|skipped|failed"}`, `postfach_backup_bytes_total`, `postfach_backup_run_duration_seconds`.

  No label contains a mailbox name, host or address. The endpoint is public; restrict it at the proxy if needed.
- `GET /api/version`: version, commit and build date.

**Logs** go to stdout (JSON in the image). They contain IDs (user, mailbox, run, message row), counts, durations, folder positions and error codes. They never contain passwords, tokens, email addresses, usernames, hosts, folder names, subjects, bodies, file names, search queries or IMAP server text, and the access log records paths without query strings.
