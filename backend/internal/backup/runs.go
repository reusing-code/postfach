// Package backup runs incremental, read-only IMAP backups: the engine syncs
// the selected folders of one account, the manager starts and tracks runs,
// the scheduler starts "back up all" at BACKUP_INTERVAL.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reusing-code/postfach/backend/internal/db"
)

type Trigger string

const (
	TriggerManual   Trigger = "manual"
	TriggerAll      Trigger = "all"
	TriggerSchedule Trigger = "schedule"
)

type State string

const (
	StateRunning     State = "running"
	StateSucceeded   State = "succeeded"
	StatePartial     State = "partial"
	StateFailed      State = "failed"
	StateInterrupted State = "interrupted"
)

// Folder states.
const (
	FolderRunning   = "running"
	FolderDone      = "done"
	FolderFailed    = "failed"
	FolderMissing   = "missing"
	FolderUnchanged = "skipped_unchanged"
)

// Issue codes.
const (
	IssueTooLarge     = "too_large"
	IssueFetchRefused = "fetch_refused"
	IssueGivenUp      = "given_up"
)

// CodeInterrupted marks a folder that was running when a run was
// interrupted; CodeInternal an error on Postfach's side (database, disk).
const (
	CodeInterrupted = "interrupted"
	CodeInternal    = "internal_error"
	// CodeNoFolders: the mailbox has no folder selected.
	CodeNoFolders = "no_folders"
)

type Counters struct {
	Seen       int64 `json:"seen"`
	Fetched    int64 `json:"fetched"`
	Stored     int64 `json:"stored"`
	Duplicates int64 `json:"duplicates"`
	Skipped    int64 `json:"skipped"`
	Failed     int64 `json:"failed"`
	Bytes      int64 `json:"bytes"`
}

func (c *Counters) add(d Counters) {
	c.Seen += d.Seen
	c.Fetched += d.Fetched
	c.Stored += d.Stored
	c.Duplicates += d.Duplicates
	c.Skipped += d.Skipped
	c.Failed += d.Failed
	c.Bytes += d.Bytes
}

type Run struct {
	ID            string     `json:"id"`
	AccountID     string     `json:"accountId"`
	UserID        string     `json:"-"`
	Trigger       Trigger    `json:"trigger"`
	State         State      `json:"state"`
	ErrorCode     string     `json:"errorCode"`
	CurrentFolder string     `json:"currentFolder"`
	StartedAt     time.Time  `json:"startedAt"`
	FinishedAt    *time.Time `json:"finishedAt"`
	Counters
	Folders []FolderResult `json:"folders,omitempty"`
	Issues  []Issue        `json:"issues,omitempty"`
}

type FolderResult struct {
	Folder    string `json:"folder"`
	State     string `json:"state"`
	ErrorCode string `json:"errorCode"`
	Counters
}

type Issue struct {
	Folder string `json:"folder"`
	UID    uint32 `json:"uid"`
	Code   string `json:"code"`
}

// MaxIssues caps the issues recorded per run.
const MaxIssues = 200

// KeepRuns is how many runs per account the history keeps. Only run
// records are pruned, never mail.
const KeepRuns = 100

type RunStore struct{ db *sql.DB }

func NewRunStore(sqlDB *sql.DB) *RunStore { return &RunStore{db: sqlDB} }

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *RunStore) Create(ctx context.Context, r *Run) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO runs (id, account_id, user_id, trigger, state, started_at) VALUES (?, ?, ?, ?, ?, ?)",
		r.ID, r.AccountID, r.UserID, r.Trigger, r.State, r.StartedAt.Unix())
	if err != nil {
		return fmt.Errorf("creating run: %w", err)
	}
	return nil
}

const runColumns = "id, account_id, user_id, trigger, state, error_code, current_folder, started_at, finished_at, seen, fetched, stored, duplicates, skipped, failed, bytes"

type scanner interface{ Scan(...any) error }

func scanRun(row scanner) (Run, error) {
	var r Run
	var started int64
	var finished sql.NullInt64
	err := row.Scan(&r.ID, &r.AccountID, &r.UserID, &r.Trigger, &r.State, &r.ErrorCode, &r.CurrentFolder, &started, &finished,
		&r.Seen, &r.Fetched, &r.Stored, &r.Duplicates, &r.Skipped, &r.Failed, &r.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, db.ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("reading run: %w", err)
	}
	r.StartedAt = time.Unix(started, 0).UTC()
	if finished.Valid {
		t := time.Unix(finished.Int64, 0).UTC()
		r.FinishedAt = &t
	}
	return r, nil
}

// Get returns a run of the user with its folders and issues.
func (s *RunStore) Get(ctx context.Context, userID, id string) (Run, error) {
	r, err := scanRun(s.db.QueryRowContext(ctx, "SELECT "+runColumns+" FROM runs WHERE user_id = ? AND id = ?", userID, id))
	if err != nil {
		return Run{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT folder, state, error_code, seen, fetched, stored, duplicates, skipped, failed
		FROM run_folders WHERE run_id = ? ORDER BY position, folder`, id)
	if err != nil {
		return Run{}, fmt.Errorf("reading run folders: %w", err)
	}
	defer rows.Close()
	r.Folders = []FolderResult{}
	for rows.Next() {
		var f FolderResult
		if err := rows.Scan(&f.Folder, &f.State, &f.ErrorCode, &f.Seen, &f.Fetched, &f.Stored, &f.Duplicates, &f.Skipped, &f.Failed); err != nil {
			return Run{}, err
		}
		r.Folders = append(r.Folders, f)
	}
	if err := rows.Err(); err != nil {
		return Run{}, err
	}
	issues, err := s.db.QueryContext(ctx, "SELECT folder, uid, code FROM run_issues WHERE run_id = ? ORDER BY rowid", id)
	if err != nil {
		return Run{}, fmt.Errorf("reading run issues: %w", err)
	}
	defer issues.Close()
	r.Issues = []Issue{}
	for issues.Next() {
		var i Issue
		if err := issues.Scan(&i.Folder, &i.UID, &i.Code); err != nil {
			return Run{}, err
		}
		r.Issues = append(r.Issues, i)
	}
	return r, issues.Err()
}

// ListByAccount returns the newest runs of an account (without folders and
// issues).
func (s *RunStore) ListByAccount(ctx context.Context, userID, accountID string, limit int) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+runColumns+" FROM runs WHERE user_id = ? AND account_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?",
		userID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastByAccount returns the newest run of each of the user's accounts.
func (s *RunStore) LastByAccount(ctx context.Context, userID string) (map[string]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs r WHERE user_id = ? AND rowid = (
		SELECT r2.rowid FROM runs r2 WHERE r2.account_id = r.account_id ORDER BY r2.started_at DESC, r2.rowid DESC LIMIT 1)`, userID)
	if err != nil {
		return nil, fmt.Errorf("reading last runs: %w", err)
	}
	defer rows.Close()
	out := map[string]Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out[r.AccountID] = r
	}
	return out, rows.Err()
}

func (s *RunStore) SetCurrentFolder(ctx context.Context, runID, folder string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE runs SET current_folder = ? WHERE id = ?", folder, runID)
	return err
}

// StartFolder records a folder with its position and state.
func (s *RunStore) StartFolder(ctx context.Context, runID, folder string, position int, state, code string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO run_folders (run_id, folder, position, state, error_code) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (run_id, folder) DO UPDATE SET state = excluded.state, error_code = excluded.error_code`,
		runID, folder, position, state, code)
	return err
}

func (s *RunStore) SetFolderState(ctx context.Context, runID, folder, state, code string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE run_folders SET state = ?, error_code = ? WHERE run_id = ? AND folder = ?", state, code, runID, folder)
	return err
}

// addCounters adds d to the run and the folder, in tx or directly.
func addCounters(ctx context.Context, x execer, runID, folder string, d Counters) error {
	_, err := x.ExecContext(ctx, `UPDATE runs SET seen = seen + ?, fetched = fetched + ?, stored = stored + ?, duplicates = duplicates + ?,
		skipped = skipped + ?, failed = failed + ?, bytes = bytes + ? WHERE id = ?`,
		d.Seen, d.Fetched, d.Stored, d.Duplicates, d.Skipped, d.Failed, d.Bytes, runID)
	if err != nil {
		return fmt.Errorf("updating run counters: %w", err)
	}
	_, err = x.ExecContext(ctx, `UPDATE run_folders SET seen = seen + ?, fetched = fetched + ?, stored = stored + ?, duplicates = duplicates + ?,
		skipped = skipped + ?, failed = failed + ? WHERE run_id = ? AND folder = ?`,
		d.Seen, d.Fetched, d.Stored, d.Duplicates, d.Skipped, d.Failed, runID, folder)
	if err != nil {
		return fmt.Errorf("updating folder counters: %w", err)
	}
	return nil
}

// addIssue records an issue unless the run already has MaxIssues.
func (s *RunStore) addIssue(ctx context.Context, runID string, i Issue) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO run_issues (run_id, folder, uid, code)
		SELECT ?, ?, ?, ? WHERE (SELECT count(*) FROM run_issues WHERE run_id = ?) < ?`,
		runID, i.Folder, i.UID, i.Code, runID, MaxIssues)
	return err
}

// Finish stores the final state.
func (s *RunStore) Finish(ctx context.Context, r *Run) error {
	_, err := s.db.ExecContext(ctx, "UPDATE runs SET state = ?, error_code = ?, current_folder = '', finished_at = ? WHERE id = ?",
		r.State, r.ErrorCode, r.FinishedAt.Unix(), r.ID)
	if err != nil {
		return fmt.Errorf("finishing run: %w", err)
	}
	_, err = s.db.ExecContext(ctx, "UPDATE run_folders SET state = ?, error_code = ? WHERE run_id = ? AND state = ?",
		FolderFailed, CodeInterrupted, r.ID, FolderRunning)
	return err
}

// MarkInterrupted turns runs left "running" (by a crash or shutdown) into
// "interrupted". Call it before any run starts.
func (s *RunStore) MarkInterrupted(ctx context.Context) (int, error) {
	var n int64
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE run_folders SET state = ?, error_code = ?
			WHERE state = ? AND run_id IN (SELECT id FROM runs WHERE state = ?)`, FolderFailed, CodeInterrupted, FolderRunning, StateRunning); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE runs SET state = ?, current_folder = '', finished_at = ? WHERE state = ?",
			StateInterrupted, time.Now().Unix(), StateRunning)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("marking interrupted runs: %w", err)
	}
	return int(n), nil
}

// Prune deletes all but the newest keep runs of an account.
func (s *RunStore) Prune(ctx context.Context, accountID string, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM runs WHERE account_id = ? AND state <> ? AND id NOT IN (
		SELECT id FROM runs WHERE account_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?)`, accountID, StateRunning, accountID, keep)
	if err != nil {
		return fmt.Errorf("pruning runs: %w", err)
	}
	return nil
}
