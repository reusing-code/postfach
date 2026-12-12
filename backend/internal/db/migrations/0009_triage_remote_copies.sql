-- The target keys of triage_items.copies that went into the copy mailbox
-- (another mailbox of the user) instead of this one: on Gmail only copies
-- in the same mailbox are labels that Trash would remove.
ALTER TABLE triage_items ADD COLUMN remote_copies TEXT NOT NULL DEFAULT '';
