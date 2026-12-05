CREATE TABLE messages (
  id INTEGER PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  sha256 TEXT NOT NULL,
  size INTEGER NOT NULL,
  message_id TEXT NOT NULL DEFAULT '',
  date INTEGER,
  internal_date INTEGER,
  sort_date INTEGER NOT NULL,
  from_name TEXT NOT NULL DEFAULT '',
  from_addr TEXT NOT NULL DEFAULT '',
  to_json TEXT NOT NULL DEFAULT '[]',
  cc_json TEXT NOT NULL DEFAULT '[]',
  subject TEXT NOT NULL DEFAULT '',
  snippet TEXT NOT NULL DEFAULT '',
  has_attachments INTEGER NOT NULL DEFAULT 0,
  attachments_json TEXT NOT NULL DEFAULT '[]',
  from_search TEXT NOT NULL DEFAULT '',
  rcpt_search TEXT NOT NULL DEFAULT '',
  parse_error INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, sha256)
) STRICT;
CREATE INDEX messages_user_date ON messages(user_id, sort_date DESC, id DESC);
CREATE INDEX messages_user_mid ON messages(user_id, message_id);
CREATE INDEX messages_sha ON messages(sha256);

CREATE VIRTUAL TABLE messages_fts USING fts5(
  subject, addresses, body, attachments,
  tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TABLE locations (
  id INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  folder TEXT NOT NULL,
  uid_validity INTEGER NOT NULL DEFAULT 0,
  uid INTEGER NOT NULL DEFAULT 0,
  file_name TEXT NOT NULL DEFAULT '',
  first_seen_at INTEGER NOT NULL,
  UNIQUE (account_id, folder, uid_validity, uid, file_name)
) STRICT;
CREATE INDEX locations_message ON locations(message_id);
CREATE INDEX locations_account_folder ON locations(account_id, folder);
