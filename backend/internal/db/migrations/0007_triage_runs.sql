-- The log of applied inbox triage: one row per run and per mail. It holds
-- identifiers, enums and counts only: no subjects, addresses, folder names,
-- labels or content. Target keys are "paperless" or random hex IDs.
CREATE TABLE triage_runs (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK (state IN ('running', 'succeeded', 'partial', 'failed', 'interrupted')),
  error_code TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  finished_at INTEGER
) STRICT;
CREATE INDEX triage_runs_account ON triage_runs(account_id, started_at DESC);

CREATE TABLE triage_items (
  run_id TEXT NOT NULL REFERENCES triage_runs(id) ON DELETE CASCADE,
  uid_validity INTEGER NOT NULL,
  uid INTEGER NOT NULL,
  disposition TEXT NOT NULL CHECK (disposition IN ('archive', 'trash', 'keep')),
  copies TEXT NOT NULL DEFAULT '',
  moved INTEGER NOT NULL DEFAULT 0,
  result TEXT NOT NULL CHECK (result IN ('applied', 'stale', 'failed', 'not_applied')),
  code TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (run_id, uid_validity, uid)
) STRICT;
CREATE INDEX triage_items_uid ON triage_items(uid_validity, uid);
