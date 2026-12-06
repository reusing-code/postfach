-- Messages skipped as too_large are remembered here with their size, so a
-- later run can fetch them once MAX_MESSAGE_SIZE has been raised.
ALTER TABLE sync_failures ADD COLUMN size INTEGER NOT NULL DEFAULT 0;
