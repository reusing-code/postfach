package triage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/db"
)

// Run states.
const (
	RunRunning     = "running"
	RunSucceeded   = "succeeded"
	RunPartial     = "partial"
	RunFailed      = "failed"
	RunInterrupted = "interrupted"
)

// Item results.
const (
	ResultApplied    = "applied"
	ResultStale      = "stale"
	ResultFailed     = "failed"
	ResultNotApplied = "not_applied"
)

// HistoryLimit is how many runs the list returns; KeepRuns how many a
// mailbox keeps.
const (
	HistoryLimit = 50
	KeepRuns     = 100
)

// RunStore keeps the log of applied triage. Rows hold identifiers, enums
// and counts only.
type RunStore struct{ db *sql.DB }

func NewRunStore(sqlDB *sql.DB) *RunStore { return &RunStore{db: sqlDB} }

// itemRow is one mail of a run: the copies actually made are what makes
// repeated applies idempotent.
type itemRow struct {
	UIDValidity uint32
	UID         uint32
	Disposition string
	Copies      []string
	// RemoteCopies are the keys of Copies that went into the copy mailbox.
	RemoteCopies []string
	// Moved: the copy in the disposition folder exists but the original is
	// still in the inbox (the flag or expunge step of the fallback failed).
	Moved  bool
	Result string
	Code   string
}

// CopiedTargets are the target keys an earlier run copied a mail to. The
// value is true for a copy into the copy mailbox, false for one in the
// triaged mailbox itself.
type CopiedTargets map[string]bool

// Has reports whether the target was copied.
func (c CopiedTargets) Has(key string) bool {
	_, ok := c[key]
	return ok
}

// InMailbox reports whether any copy is in the triaged mailbox itself (on
// Gmail a label of the very message).
func (c CopiedTargets) InMailbox() bool {
	for _, remote := range c {
		if !remote {
			return true
		}
	}
	return false
}

// add records a copy; one in the mailbox itself wins over a remote one.
func (c CopiedTargets) add(key string, remote bool) {
	if prev, ok := c[key]; ok {
		remote = remote && prev
	}
	c[key] = remote
}

// Counts summarise a run: applied mails by disposition, copies made, and the
// other results.
type Counts struct {
	Archive    int `json:"archive"`
	Trash      int `json:"trash"`
	Keep       int `json:"keep"`
	Copies     int `json:"copies"`
	Stale      int `json:"stale"`
	Failed     int `json:"failed"`
	NotApplied int `json:"notApplied"`
}

// RunInfo is a run as the history shows it.
type RunInfo struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	ErrorCode  string     `json:"errorCode"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Counts     Counts     `json:"counts"`
}

func (s *RunStore) Create(ctx context.Context, userID, accountID string, now time.Time) (string, error) {
	id := uuid.NewString()
	_, err := s.db.ExecContext(ctx, "INSERT INTO triage_runs (id, account_id, user_id, state, started_at) VALUES (?, ?, ?, ?, ?)",
		id, accountID, userID, RunRunning, now.Unix())
	if err != nil {
		return "", fmt.Errorf("creating triage run: %w", err)
	}
	return id, nil
}

// AddItems upserts the rows in one transaction.
func (s *RunStore) AddItems(ctx context.Context, runID string, rows []itemRow) error {
	if len(rows) == 0 {
		return nil
	}
	return db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		for _, r := range rows {
			moved := 0
			if r.Moved {
				moved = 1
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO triage_items (run_id, uid_validity, uid, disposition, copies, remote_copies, moved, result, code)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (run_id, uid_validity, uid) DO UPDATE SET disposition = excluded.disposition,
				copies = excluded.copies, remote_copies = excluded.remote_copies, moved = excluded.moved, result = excluded.result, code = excluded.code`,
				runID, r.UIDValidity, r.UID, r.Disposition, strings.Join(r.Copies, ","), strings.Join(r.RemoteCopies, ","), moved, r.Result, r.Code)
			if err != nil {
				return fmt.Errorf("storing triage items: %w", err)
			}
		}
		return nil
	})
}

func (s *RunStore) Finish(ctx context.Context, runID, state, errorCode string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE triage_runs SET state = ?, error_code = ?, finished_at = ? WHERE id = ?", state, errorCode, now.Unix(), runID)
	if err != nil {
		return fmt.Errorf("finishing triage run: %w", err)
	}
	return nil
}

// MarkInterrupted ends the runs a previous process left running.
func (s *RunStore) MarkInterrupted(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE triage_runs SET state = ?, finished_at = ? WHERE state = ?", RunInterrupted, time.Now().Unix(), RunRunning)
	if err != nil {
		return 0, fmt.Errorf("marking interrupted triage runs: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// Prune deletes all but the newest keep runs of an account.
func (s *RunStore) Prune(ctx context.Context, accountID string, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM triage_runs WHERE account_id = ? AND state <> ? AND id NOT IN (
		SELECT id FROM triage_runs WHERE account_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?)`, accountID, RunRunning, accountID, keep)
	if err != nil {
		return fmt.Errorf("pruning triage runs: %w", err)
	}
	return nil
}

// ListByAccount returns the newest runs, newest first, with their counts.
func (s *RunStore) ListByAccount(ctx context.Context, userID, accountID string, limit int) ([]RunInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, state, error_code, started_at, finished_at FROM triage_runs
		WHERE user_id = ? AND account_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?`, userID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing triage runs: %w", err)
	}
	defer rows.Close()
	out := []RunInfo{}
	index := map[string]int{}
	for rows.Next() {
		var r RunInfo
		var started int64
		var finished sql.NullInt64
		if err := rows.Scan(&r.ID, &r.State, &r.ErrorCode, &started, &finished); err != nil {
			return nil, fmt.Errorf("reading triage run: %w", err)
		}
		r.StartedAt = time.Unix(started, 0).UTC()
		if finished.Valid {
			t := time.Unix(finished.Int64, 0).UTC()
			r.FinishedAt = &t
		}
		index[r.ID] = len(out)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	counts, err := s.db.QueryContext(ctx, `SELECT run_id, disposition, result, count(*),
		COALESCE(SUM(CASE WHEN copies = '' THEN 0 ELSE length(copies) - length(replace(copies, ',', '')) + 1 END), 0)
		FROM triage_items WHERE run_id IN (SELECT id FROM triage_runs WHERE user_id = ? AND account_id = ?
		ORDER BY started_at DESC, rowid DESC LIMIT ?) GROUP BY run_id, disposition, result`, userID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("counting triage items: %w", err)
	}
	defer counts.Close()
	for counts.Next() {
		var runID, disposition, result string
		var n, copies int
		if err := counts.Scan(&runID, &disposition, &result, &n, &copies); err != nil {
			return nil, fmt.Errorf("reading triage counts: %w", err)
		}
		i, ok := index[runID]
		if !ok {
			continue
		}
		c := &out[i].Counts
		c.Copies += copies
		switch result {
		case ResultApplied:
			switch disposition {
			case DispArchive:
				c.Archive += n
			case DispTrash:
				c.Trash += n
			default:
				c.Keep += n
			}
		case ResultStale:
			c.Stale += n
		case ResultFailed:
			c.Failed += n
		case ResultNotApplied:
			c.NotApplied += n
		}
	}
	return out, counts.Err()
}

// Moved returns the UIDs whose disposition copy already exists in an earlier
// run while the original is still in the inbox, so a repeat must not copy
// them again.
func (s *RunStore) Moved(ctx context.Context, accountID string, uidValidity uint32, uids []uint32) (map[uint32]bool, error) {
	out := map[uint32]bool{}
	for chunk := range slices.Chunk(uids, 500) {
		args := []any{accountID, uidValidity}
		marks := make([]string, len(chunk))
		for i, u := range chunk {
			marks[i] = "?"
			args = append(args, u)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT i.uid FROM triage_items i JOIN triage_runs r ON r.id = i.run_id
			WHERE r.account_id = ? AND i.uid_validity = ? AND i.moved = 1 AND i.uid IN (`+strings.Join(marks, ",")+")", args...)
		if err != nil {
			return nil, fmt.Errorf("reading moved mails: %w", err)
		}
		for rows.Next() {
			var uid uint32
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return nil, fmt.Errorf("reading moved mails: %w", err)
			}
			out[uid] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Copied returns, per UID, the target keys already copied in an earlier run
// of the mailbox (the newest KeepRuns are known), and whether each copy went
// into the copy mailbox.
func (s *RunStore) Copied(ctx context.Context, accountID string, uidValidity uint32, uids []uint32) (map[uint32]CopiedTargets, error) {
	out := map[uint32]CopiedTargets{}
	for chunk := range slices.Chunk(uids, 500) {
		args := []any{accountID, uidValidity}
		marks := make([]string, len(chunk))
		for i, u := range chunk {
			marks[i] = "?"
			args = append(args, u)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT i.uid, i.copies, i.remote_copies FROM triage_items i JOIN triage_runs r ON r.id = i.run_id
			WHERE r.account_id = ? AND i.uid_validity = ? AND i.copies <> '' AND i.uid IN (`+strings.Join(marks, ",")+")", args...)
		if err != nil {
			return nil, fmt.Errorf("reading copied targets: %w", err)
		}
		for rows.Next() {
			var uid uint32
			var copies, remote string
			if err := rows.Scan(&uid, &copies, &remote); err != nil {
				rows.Close()
				return nil, fmt.Errorf("reading copied targets: %w", err)
			}
			if out[uid] == nil {
				out[uid] = CopiedTargets{}
			}
			remoteKeys := strings.Split(remote, ",")
			for _, k := range strings.Split(copies, ",") {
				out[uid].add(k, slices.Contains(remoteKeys, k))
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
