-- Per-mailbox settings of inbox triage (target folders, archive pattern,
-- Trash override) as JSON; '{}' means defaults.
ALTER TABLE accounts ADD COLUMN triage_json TEXT NOT NULL DEFAULT '{}';
