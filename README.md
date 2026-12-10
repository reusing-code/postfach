# Postfach

Postfach is a self-hosted, web-based archive for your personal email. It backs up the folders you choose from your IMAP mailboxes (Gmail included) into its own archive, keeps every message once however often it turns up, and lets you search and read the whole archive in the browser, on a laptop or a phone. It replaces Mailstore Home.

## Features

- **Backups of chosen folders** from any IMAP mailbox (TLS, STARTTLS), e.g. `archive/` with all its year subfolders and `Sent`. Gmail works with an app password.
- **Backups are read-only:** a backup never changes your mailbox, not even the read flag. Inbox triage (below) is the only feature that writes to a mailbox; it is opt-in and confirmed per batch.
- **Incremental and resumable:** each run fetches only new messages; an interrupted run continues where it stopped.
- **No duplicates:** a message is stored once, whether it shows up again in a later run, in another folder (or Gmail label) or in another mailbox. Mail deleted on the server stays in the archive.
- **Full-text search** over subject, people, body text and attachment names, with filters for mailbox, folder, date and attachments. Accents are ignored (`muller` finds `Müller`).
- **Safe message view:** HTML mail is sanitised and shown in a sandbox, remote images are blocked until you allow them per message, attachments are always downloads, and the original `.eml` is one click away.
- **Mailstore Home import** of an EML export, with the same deduplication.
- **Export** of the whole archive or one mailbox as a `.tar.gz` of `.eml` files with a manifest, as a second copy that needs no Postfach to read.
- **Inbox triage with rules and optional AI:** Postfach proposes for each mail of a live inbox copies to your paperless and Kontor folders and keep, move to `archive/<year>` or move to Trash, from your per-mailbox rules (sender and subject) and, for the rest, from an OpenAI-compatible LLM endpoint if you configure one; you review the whole batch and confirm it before anything changes. Delete always means Trash, never a permanent delete, and nothing happens without `MOVE` or `UIDPLUS` on the server. Run it before a backup so trashed mail never reaches the archive.
- **Backups on demand** ("Back up now", "Back up all") or on a schedule, with a run history.
- English and German UI. Logs contain IDs, counts and error codes, never mail content or credentials.

Postfach is a Go server with an embedded SQLite database (full-text search with FTS5) and a React frontend, shipped as one container. Messages are kept as their original `.eml` files.

## Quick start

You need Docker with Compose. The image is published as `ghcr.io/reusing-code/postfach`.

```sh
curl -fsSLO https://raw.githubusercontent.com/reusing-code/postfach/main/compose.yml
umask 077
printf 'JWT_SECRET=%s\nENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -base64 32)" > .env
docker compose up -d
```

Open http://localhost:8080, create your account (sign-up closes after the first user), add a mailbox under **Mailboxes**, pick its folders and press **Back up now**. Keep `.env` safe: `ENCRYPTION_KEY` is needed to read the stored mailbox passwords.

## Documentation

- [Self-hosting](docs/self-hosting.md): configuration, reverse proxy, Gmail, importing from Mailstore Home, backing up and exporting, metrics
- [REST API](docs/api.md)
- [Development](docs/development.md)
- [Publishing a release](docs/releases.md)

## Planned

- Gmail sign-in with OAuth, only if app passwords stop working.
- Searching inside attachments (PDF and office documents).

## License

MIT, see [LICENSE](LICENSE).
