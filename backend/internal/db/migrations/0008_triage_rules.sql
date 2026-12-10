-- Per-mailbox triage rules: a sender (address or domain) and an optional
-- subject substring map to a proposal. They hold sender addresses and
-- subject patterns, which never reach logs, metrics or error texts.
CREATE TABLE triage_rules (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  sender_kind TEXT NOT NULL CHECK (sender_kind IN ('address', 'domain')),
  sender TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  copy_to TEXT NOT NULL DEFAULT '',
  disposition TEXT NOT NULL CHECK (disposition IN ('keep', 'archive', 'trash')),
  enabled INTEGER NOT NULL DEFAULT 1,
  hits INTEGER NOT NULL DEFAULT 0,
  last_used_at INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (account_id, sender_kind, sender, subject)
) STRICT;
