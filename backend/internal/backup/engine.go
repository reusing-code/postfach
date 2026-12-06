package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

const (
	metaChunk  = 500
	fetchBatch = 50
	// maxAttempts is how often a refused message is tried before it is
	// given up (the first run plus two retries).
	maxAttempts = 3
)

type EngineConfig struct {
	DB       *sql.DB
	Dialer   imapx.Dialer
	Accounts *accounts.Store
	Blobs    *blobstore.Store
	Runs     *RunStore
	MaxSize  int64
	Logger   *slog.Logger
	Metrics  *Metrics
}

// Engine runs one backup of one account. It only reads from the mailbox:
// EXAMINE, UID SEARCH and UID FETCH with BODY.PEEK[].
type Engine struct {
	EngineConfig
	ingester *archive.Ingester
}

func NewEngine(cfg EngineConfig) *Engine {
	return &Engine{EngineConfig: cfg, ingester: archive.NewIngester(cfg.DB, cfg.Blobs)}
}

// Run executes the run and stores its final state; it never panics out.
// Logs carry IDs, folder positions, counts and codes only.
func (e *Engine) Run(ctx context.Context, run *Run) {
	start := time.Now()
	defer func() {
		if p := recover(); p != nil {
			e.Logger.Error("backup run panicked", "run_id", run.ID, "account_id", run.AccountID, "panic", fmt.Sprint(p))
			run.State, run.ErrorCode = StateFailed, CodeInternal
		}
		now := time.Now().UTC()
		run.FinishedAt = &now
		bg := context.WithoutCancel(ctx)
		// Metrics and pruning come first: once the stored state is final,
		// readers may rely on everything else being done.
		e.Metrics.observe(run)
		if err := e.Runs.Prune(bg, run.AccountID, KeepRuns); err != nil {
			e.Logger.Warn("pruning runs failed", "account_id", run.AccountID, "error", err)
		}
		if err := e.Runs.Finish(bg, run); err != nil {
			e.Logger.Error("storing run result failed", "run_id", run.ID, "error", err)
		}
		e.Logger.Info("backup run finished", "run_id", run.ID, "account_id", run.AccountID, "state", run.State, "code", run.ErrorCode,
			"seen", run.Seen, "fetched", run.Fetched, "stored", run.Stored, "duplicates", run.Duplicates,
			"skipped", run.Skipped, "failed", run.Failed, "bytes", run.Bytes, "duration", time.Since(start).String())
	}()
	e.execute(ctx, run)
}

func (e *Engine) fail(run *Run, code string) {
	run.State, run.ErrorCode = StateFailed, code
}

func credentialCode(err error) string {
	switch {
	case errors.Is(err, accounts.ErrNotIMAP):
		return "not_imap"
	case errors.Is(err, accounts.ErrUndecryptable):
		return "credentials_unreadable"
	case errors.Is(err, db.ErrNotFound):
		return "not_found"
	}
	return CodeInternal
}

func (e *Engine) execute(ctx context.Context, run *Run) {
	creds, err := e.Accounts.Credentials(ctx, run.UserID, run.AccountID)
	if err != nil {
		e.fail(run, credentialCode(err))
		return
	}
	acc, err := e.Accounts.Get(ctx, run.UserID, run.AccountID)
	if err != nil {
		e.fail(run, credentialCode(err))
		return
	}
	if len(acc.Folders) == 0 {
		e.fail(run, CodeNoFolders)
		return
	}
	conn := connKey{host: creds.Host, port: creds.Port, username: creds.Username}
	sess, err := e.Dialer.Connect(ctx, creds)
	if err != nil {
		e.fail(run, imapx.Code(err))
		return
	}
	defer func() {
		if sess != nil {
			sess.Close()
		}
	}()
	folders, err := sess.Folders()
	if err != nil {
		e.fail(run, imapx.Code(err))
		return
	}
	if imapx.Truncated(folders) {
		e.Logger.Warn("folder list truncated; selected folders may be reported missing", "run_id", run.ID, "account_id", run.AccountID, "limit", imapx.MaxFolders)
	}
	names, missing := imapx.Resolve(folders, acc.Folders)
	bg := context.WithoutCancel(ctx)

	problems, completed, firstCode := 0, 0, ""
	note := func(code string) {
		problems++
		if firstCode == "" {
			firstCode = code
		}
	}
	for i, name := range missing {
		if err := e.Runs.StartFolder(bg, run.ID, name, i, FolderMissing, imapx.CodeFolderMissing); err != nil {
			e.fail(run, CodeInternal)
			return
		}
		note(imapx.CodeFolderMissing)
	}

	for i, name := range names {
		if ctx.Err() != nil {
			break
		}
		position := len(missing) + i
		if err := e.Runs.StartFolder(bg, run.ID, name, position, FolderRunning, ""); err != nil {
			e.fail(run, CodeInternal)
			return
		}
		if sess == nil {
			sess, err = e.Dialer.Connect(ctx, creds)
			if err != nil {
				code := imapx.Code(err)
				e.Runs.SetFolderState(bg, run.ID, name, FolderFailed, code)
				note(code)
				if code == imapx.CodeAuthFailed {
					break
				}
				continue
			}
		}
		e.Runs.SetCurrentFolder(bg, run.ID, name)
		state, err := e.syncFolder(ctx, sess, run, conn, name)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			code := errorCode(err)
			folderState := FolderFailed
			if code == imapx.CodeFolderMissing {
				folderState = FolderMissing
			}
			if code == CodeInternal {
				e.Logger.Error("backup folder failed", "run_id", run.ID, "folder_index", position, "error", err)
			} else {
				e.Logger.Warn("backup folder failed", "run_id", run.ID, "folder_index", position, "code", code)
			}
			e.Runs.SetFolderState(bg, run.ID, name, folderState, code)
			note(code)
			if imapx.IsConnError(err) {
				sess.Close()
				sess = nil
			}
			continue
		}
		e.Runs.SetFolderState(bg, run.ID, name, state, "")
		completed++
	}

	switch {
	case ctx.Err() != nil:
		run.State = StateInterrupted
	case len(names) == 0 && len(missing) == 0:
		run.State = StateSucceeded
	case completed == 0:
		e.fail(run, firstCode)
	case problems > 0 || run.Failed > 0:
		run.State, run.ErrorCode = StatePartial, firstCode
	default:
		run.State = StateSucceeded
	}
}

func errorCode(err error) string {
	if e, ok := errors.AsType[*imapx.Error](err); ok {
		return e.Code
	}
	var ce *imapx.CommandError
	if errors.As(err, &ce) {
		return imapx.CodeProtocolError
	}
	return CodeInternal
}

// folderSync is the state of one folder of a run.
// connKey is the connection a run talks to. Sync state (watermarks, retry
// rows) is only written while the account still has this connection: an
// edit that points the account elsewhere resets the state, and a run still
// on the old server must not write it back.
type connKey struct {
	host     string
	port     int
	username string
}

// connGuard is the SQL condition "the account still has the run's
// connection"; its arguments come from connArgs. The host is compared
// ASCII-case-insensitively like accounts.sameHost (SQLite's lower() is
// ASCII-only), so a case-only edit of the host does not silence the writes.
const connGuard = "EXISTS (SELECT 1 FROM accounts WHERE id = ? AND lower(host) = lower(?) AND port = ? AND username = ?)"

func (f *folderSync) connArgs() []any {
	return []any{f.run.AccountID, f.conn.host, f.conn.port, f.conn.username}
}

// retry is a UID an earlier run could not finish: refused by the server, or
// skipped as too large and now eligible because MaxSize was raised.
type retry struct {
	attempts int
	tooLarge bool // recorded as too_large by an earlier run (already reported)
}

type folderSync struct {
	e        *Engine
	ctx      context.Context
	sess     *imapx.Session
	run      *Run
	conn     connKey
	folder   string
	validity uint32
	// above are the new UIDs in order; next indexes the first one not done.
	above   []uint32
	next    int
	done    map[uint32]bool
	wm      uint32
	retries map[uint32]retry
	meta    map[uint32]imapx.MessageMeta
}

func (e *Engine) syncFolder(ctx context.Context, sess *imapx.Session, run *Run, conn connKey, folder string) (string, error) {
	st, err := sess.Examine(folder)
	if err != nil {
		return "", err
	}
	f := &folderSync{e: e, ctx: ctx, sess: sess, run: run, conn: conn, folder: folder, validity: st.UIDValidity,
		done: map[uint32]bool{}, meta: map[uint32]imapx.MessageMeta{}}
	if f.wm, err = f.loadState(); err != nil {
		return "", err
	}
	if f.retries, err = f.loadRetries(); err != nil {
		return "", err
	}
	if st.UIDNext > 0 && st.UIDNext-1 <= f.wm && len(f.retries) == 0 {
		return FolderUnchanged, nil
	}
	if f.above, err = sess.UIDsAbove(f.wm); err != nil {
		return "", err
	}
	uids := slices.Clone(f.above)
	for uid := range f.retries {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	uids = slices.Compact(uids)
	if err := f.count(Counters{Seen: int64(len(uids))}); err != nil {
		return "", err
	}

	for start := 0; start < len(uids); start += metaChunk {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := f.chunk(uids[start:min(start+metaChunk, len(uids))]); err != nil {
			return "", err
		}
	}
	if err := f.saveWatermark(e.DB); err != nil {
		return "", err
	}
	return FolderDone, nil
}

// loadState returns the folder's watermark; a new folder or a changed
// UIDVALIDITY starts from 0 (dedup keeps the rescan free of duplicates).
func (f *folderSync) loadState() (uint32, error) {
	var validity, last uint32
	err := f.e.DB.QueryRowContext(f.ctx, "SELECT uid_validity, last_uid FROM folder_state WHERE account_id = ? AND folder = ?",
		f.run.AccountID, f.folder).Scan(&validity, &last)
	if err == nil && validity == f.validity {
		return last, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = db.InTx(f.ctx, f.e.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(f.ctx, "DELETE FROM sync_failures WHERE account_id = ? AND folder = ? AND uid_validity <> ?",
			f.run.AccountID, f.folder, f.validity); err != nil {
			return err
		}
		_, err := tx.ExecContext(f.ctx, `INSERT INTO folder_state (account_id, folder, uid_validity, last_uid, updated_at) SELECT ?, ?, ?, 0, ? WHERE `+connGuard+`
			ON CONFLICT (account_id, folder) DO UPDATE SET uid_validity = excluded.uid_validity, last_uid = 0, updated_at = excluded.updated_at`,
			append([]any{f.run.AccountID, f.folder, f.validity, time.Now().Unix()}, f.connArgs()...)...)
		return err
	})
	return 0, err
}

// loadRetries returns the refused messages and the too_large records that
// fit under the current limit; a record still over it is not a retry, so the
// folder can stay skipped_unchanged.
func (f *folderSync) loadRetries() (map[uint32]retry, error) {
	rows, err := f.e.DB.QueryContext(f.ctx, `SELECT uid, attempts, code FROM sync_failures
		WHERE account_id = ? AND folder = ? AND uid_validity = ? AND given_up = 0 AND (code <> ? OR size <= ?)`,
		f.run.AccountID, f.folder, f.validity, IssueTooLarge, f.e.MaxSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]retry{}
	for rows.Next() {
		var uid uint32
		var attempts int
		var code string
		if err := rows.Scan(&uid, &attempts, &code); err != nil {
			return nil, err
		}
		out[uid] = retry{attempts: attempts, tooLarge: code == IssueTooLarge}
	}
	return out, rows.Err()
}

// markDone records that uid needs no more work in this run and advances the
// watermark over the leading run of done UIDs. Call it only after the
// work for uid is committed.
func (f *folderSync) markDone(uid uint32) {
	f.done[uid] = true
	for f.next < len(f.above) && f.done[f.above[f.next]] {
		f.wm = f.above[f.next]
		f.next++
	}
}

// watermarkWith is the watermark once uid is done, without changing f, so
// a transaction can write it before the commit decides.
func (f *folderSync) watermarkWith(uid uint32) uint32 {
	wm := f.wm
	for i := f.next; i < len(f.above); i++ {
		u := f.above[i]
		if u != uid && !f.done[u] {
			break
		}
		wm = u
	}
	return wm
}

func (f *folderSync) saveWatermark(x execer) error {
	return f.saveWatermarkAt(x, f.wm)
}

func (f *folderSync) saveWatermarkAt(x execer, wm uint32) error {
	_, err := x.ExecContext(f.ctx, `INSERT INTO folder_state (account_id, folder, uid_validity, last_uid, updated_at) SELECT ?, ?, ?, ?, ? WHERE `+connGuard+`
		ON CONFLICT (account_id, folder) DO UPDATE SET last_uid = max(last_uid, excluded.last_uid), updated_at = excluded.updated_at
		WHERE uid_validity = excluded.uid_validity`,
		append([]any{f.run.AccountID, f.folder, f.validity, wm, time.Now().Unix()}, f.connArgs()...)...)
	if err != nil {
		return fmt.Errorf("saving watermark: %w", err)
	}
	return nil
}

// count adds counters in the database and in memory.
func (f *folderSync) count(d Counters) error {
	if err := addCounters(f.ctx, f.e.DB, f.run.ID, f.folder, d); err != nil {
		return err
	}
	f.run.Counters.add(d)
	return nil
}

func (f *folderSync) clearFailure(x execer, uid uint32) error {
	if _, ok := f.retries[uid]; !ok {
		return nil
	}
	_, err := x.ExecContext(f.ctx, "DELETE FROM sync_failures WHERE account_id = ? AND folder = ? AND uid_validity = ? AND uid = ?",
		f.run.AccountID, f.folder, f.validity, uid)
	return err
}

func (f *folderSync) chunk(uids []uint32) error {
	metas, err := f.sess.Meta(uids)
	if err != nil {
		return err
	}
	for _, m := range metas {
		f.meta[m.UID] = m
	}
	var fetch []uint32
	for _, uid := range uids {
		m, ok := f.meta[uid]
		switch {
		case !ok:
			// Gone from the server (also a refused message that was
			// deleted meanwhile): nothing to retry any more.
			if err := f.clearFailure(f.e.DB, uid); err != nil {
				return err
			}
			f.markDone(uid)
		case m.Size > f.e.MaxSize:
			if err := f.tooLarge(uid, m.Size); err != nil {
				return err
			}
		default:
			fetch = append(fetch, uid)
		}
	}
	for start := 0; start < len(fetch); start += fetchBatch {
		if err := f.fetch(fetch[start:min(start+fetchBatch, len(fetch))]); err != nil {
			return err
		}
	}
	return nil
}

// fetch downloads a batch. Messages the batch did not deliver (a refused
// FETCH, or a FETCH that silently left them out) are fetched one by one; one
// still missing is either gone from the server or handled like a refused
// message: counted as failed, reported, retried by the next runs, and the
// watermark moves past it so later messages are not downloaded again.
func (f *folderSync) fetch(batch []uint32) error {
	err := f.sess.FetchBodies(batch, f.stage)
	var ce *imapx.CommandError
	if err != nil && !errors.As(err, &ce) {
		return err
	}
	for _, uid := range batch {
		if f.done[uid] {
			continue
		}
		err := f.sess.FetchBodies([]uint32{uid}, f.stage)
		if err != nil && !errors.As(err, &ce) {
			return err
		}
		if f.done[uid] {
			continue
		}
		if err == nil {
			gone, err := f.gone(uid)
			if err != nil {
				return err
			}
			if gone {
				if err := f.clearFailure(f.e.DB, uid); err != nil {
					return err
				}
				f.markDone(uid)
				continue
			}
		}
		if err := f.refused(uid); err != nil {
			return err
		}
	}
	return nil
}

// gone reports whether uid no longer exists in the folder.
func (f *folderSync) gone(uid uint32) (bool, error) {
	metas, err := f.sess.Meta([]uint32{uid})
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(metas, func(m imapx.MessageMeta) bool { return m.UID == uid }), nil
}

func (f *folderSync) stage(body io.Reader) (func(uint32) error, error) {
	if err := f.ctx.Err(); err != nil {
		return nil, err
	}
	st, err := f.e.Blobs.Stage(body, f.e.MaxSize)
	if errors.Is(err, blobstore.ErrTooLarge) {
		io.Copy(io.Discard, body)
		return func(uid uint32) error {
			if uid == 0 || f.done[uid] {
				return nil
			}
			return f.tooLarge(uid, f.meta[uid].Size)
		}, nil
	}
	if err != nil {
		return nil, err
	}
	// commit(0) means "no UID came": the staged body is discarded.
	return func(uid uint32) error {
		if uid == 0 || f.done[uid] {
			f.e.Blobs.Discard(st)
			return nil
		}
		return f.ingest(st, uid)
	}, nil
}

func (f *folderSync) ingest(st *blobstore.Staged, uid uint32) error {
	var d Counters
	loc := archive.Location{AccountID: f.run.AccountID, Folder: f.folder, UIDValidity: f.validity, UID: uid}
	_, err := f.e.ingester.Ingest(f.ctx, f.run.UserID, st, loc, archive.IngestOptions{
		InternalDate: f.meta[uid].InternalDate,
		InTx: func(tx *sql.Tx, o archive.Outcome) error {
			d = Counters{Fetched: 1, Bytes: st.Size}
			if o == archive.Stored {
				d.Stored = 1
			} else {
				d.Duplicates = 1
			}
			if err := addCounters(f.ctx, tx, f.run.ID, f.folder, d); err != nil {
				return err
			}
			if err := f.clearFailure(tx, uid); err != nil {
				return err
			}
			return f.saveWatermarkAt(tx, f.watermarkWith(uid))
		},
	})
	if err != nil {
		return err
	}
	f.markDone(uid)
	f.run.Counters.add(d)
	return nil
}

// tooLarge records uid as skipped for its size. The size kept is at least
// MaxSize+1, so a lying RFC822.SIZE does not make every run download up to
// MaxSize bytes. A message an earlier run already reported (any size) is
// updated quietly.
func (f *folderSync) tooLarge(uid uint32, announced int64) error {
	// A record over the limit is not loaded as a retry, but the UID can
	// still come back through above (an interrupted run), so ask the row.
	var known bool
	if err := f.e.DB.QueryRowContext(f.ctx, `SELECT EXISTS (SELECT 1 FROM sync_failures
		WHERE account_id = ? AND folder = ? AND uid_validity = ? AND uid = ? AND code = ?)`,
		f.run.AccountID, f.folder, f.validity, uid, IssueTooLarge).Scan(&known); err != nil {
		return err
	}
	size := max(announced, f.e.MaxSize+1)
	_, err := f.e.DB.ExecContext(f.ctx, `INSERT INTO sync_failures (account_id, folder, uid_validity, uid, attempts, code, given_up, size)
		SELECT ?, ?, ?, ?, 0, ?, 0, ? WHERE `+connGuard+`
		ON CONFLICT (account_id, folder, uid_validity, uid) DO UPDATE SET attempts = 0, code = excluded.code, given_up = 0, size = excluded.size`,
		append([]any{f.run.AccountID, f.folder, f.validity, uid, IssueTooLarge, size}, f.connArgs()...)...)
	if err != nil {
		return err
	}
	if !known {
		if err := f.count(Counters{Skipped: 1}); err != nil {
			return err
		}
		if err := f.e.Runs.addIssue(f.ctx, f.run.ID, Issue{Folder: f.folder, UID: uid, Code: IssueTooLarge}); err != nil {
			return err
		}
	}
	if err := f.saveWatermarkAt(f.e.DB, f.watermarkWith(uid)); err != nil {
		return err
	}
	f.markDone(uid)
	return nil
}

// refused records a message the server would not deliver; it is retried by
// the next runs until maxAttempts, then given up (and stays reported).
func (f *folderSync) refused(uid uint32) error {
	attempts := f.retries[uid].attempts + 1
	givenUp := attempts >= maxAttempts
	_, err := f.e.DB.ExecContext(f.ctx, `INSERT INTO sync_failures (account_id, folder, uid_validity, uid, attempts, code, given_up)
		SELECT ?, ?, ?, ?, ?, ?, ? WHERE `+connGuard+`
		ON CONFLICT (account_id, folder, uid_validity, uid) DO UPDATE SET attempts = excluded.attempts, code = excluded.code, given_up = excluded.given_up, size = 0`,
		append([]any{f.run.AccountID, f.folder, f.validity, uid, attempts, IssueFetchRefused, givenUp}, f.connArgs()...)...)
	if err != nil {
		return err
	}
	if err := f.count(Counters{Failed: 1}); err != nil {
		return err
	}
	code := IssueFetchRefused
	if givenUp {
		code = IssueGivenUp
	}
	if err := f.e.Runs.addIssue(f.ctx, f.run.ID, Issue{Folder: f.folder, UID: uid, Code: code}); err != nil {
		return err
	}
	if err := f.saveWatermarkAt(f.e.DB, f.watermarkWith(uid)); err != nil {
		return err
	}
	f.markDone(uid)
	return nil
}
