package triage

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

const (
	// ApplyTimeout bounds the IMAP work of one apply; shutdown does not cut
	// it, only the chunk boundaries notice a shutdown.
	ApplyTimeout = 10 * time.Minute
	// DBTimeout bounds each write of the run log. It is separate from the
	// IMAP timeout, so the log is still written when the IMAP work timed out.
	DBTimeout = 30 * time.Second
	// MaxApplyItems is the most mails one apply takes.
	MaxApplyItems = 1000
	maxCopyKeys   = 11
	chunkSize     = 100
)

var (
	// ErrApplyUnsupported: the server has neither MOVE nor UIDPLUS.
	ErrApplyUnsupported = errors.New("the server supports neither MOVE nor UIDPLUS")
	// ErrShuttingDown: the server is stopping.
	ErrShuttingDown = errors.New("the server is shutting down")
	// ErrNotStarted: Bind was not called.
	ErrNotStarted = errors.New("triage is not started")
)

// Bind gives the service the server's background context and wait group: an
// apply is counted in wg, is refused once ctx ended, and stops at the next
// chunk boundary when ctx ends.
func (s *Service) Bind(ctx context.Context, wg *sync.WaitGroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx, s.wg = ctx, wg
}

func (s *Service) begin() (bg context.Context, done func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return nil, nil, ErrNotStarted
	}
	if err := s.ctx.Err(); err != nil {
		return nil, nil, ErrShuttingDown
	}
	s.wg.Add(1)
	return s.ctx, s.wg.Done, nil
}

// ApplyItem is one mail the user confirmed.
type ApplyItem struct {
	UID         uint32   `json:"uid"`
	UIDValidity uint32   `json:"uidValidity"`
	CopyTo      []string `json:"copyTo"`
	Disposition string   `json:"disposition"`
}

type ApplyRequest struct {
	Items []ApplyItem `json:"items"`
}

// Validate checks the list; the message names the rule, never a value.
func (r *ApplyRequest) Validate() error {
	if len(r.Items) == 0 || len(r.Items) > MaxApplyItems {
		return errors.New("items must hold 1 to 1000 mails")
	}
	seen := map[uint32]bool{}
	for i := range r.Items {
		it := &r.Items[i]
		switch it.Disposition {
		case DispKeep, DispArchive, DispTrash:
		default:
			return errors.New("disposition must be keep, archive or trash")
		}
		if it.UID == 0 || it.UIDValidity == 0 || seen[it.UID] {
			return errors.New("uid and uidValidity are required and each uid may appear once")
		}
		seen[it.UID] = true
		if len(it.CopyTo) > maxCopyKeys {
			return errors.New("at most 11 copy targets per mail")
		}
		if it.Disposition == DispKeep && len(it.CopyTo) == 0 {
			return errors.New("a mail that is kept needs at least one copy target")
		}
		if it.CopyTo == nil {
			it.CopyTo = []string{}
		}
	}
	return nil
}

type ItemResult struct {
	UID    uint32 `json:"uid"`
	Result string `json:"result"`
	Code   string `json:"code,omitempty"`
}

type ApplyResult struct {
	// RunID is empty when nothing was attempted (no run is logged).
	RunID  string       `json:"runId,omitempty"`
	State  string       `json:"state"`
	Items  []ItemResult `json:"items"`
	Counts Counts       `json:"counts"`
}

// itemState is a mail during an apply. res stays empty while the mail is
// still to be processed.
type itemState struct {
	item   ApplyItem
	need   []string // target keys to copy in this run
	copied []string // target keys copied in this run
	remote []string // the keys of copied that went into the copy mailbox
	dest   string   // folder of the disposition; "" for keep
	moved  bool     // the disposition copy exists but the original is still in the inbox
	date   time.Time
	res    string
	code   string
}

func (st *itemState) finish(res, code string) {
	if st.res == "" {
		st.res, st.code = res, code
	}
}

func (st *itemState) row() itemRow {
	res := st.res
	if res == "" {
		res = ResultNotApplied
	}
	return itemRow{UIDValidity: st.item.UIDValidity, UID: st.item.UID, Disposition: st.item.Disposition, Copies: st.copied, RemoteCopies: st.remote, Moved: st.moved, Result: res, Code: st.code}
}

// applier carries one apply.
type applier struct {
	s         *Service
	bg        context.Context
	sess      *imapx.WriteSession
	imapCtx   context.Context
	dbCtx     func() (context.Context, context.CancelFunc)
	userID    string
	accountID string
	runID     string
	states    []*itemState
	targets   map[string]accounts.Target
	copyBox   copyMailbox
	// target is the connection to the copy mailbox, opened when a mail
	// needs a copy there.
	target  *imapx.AppendSession
	gmail   bool
	copies  int
	lost    string // imapx code of a lost connection
	stopped bool
}

// Apply carries out the confirmed items on the live mailbox. Every item gets
// its own result; only problems before anything was written (account,
// connection, a server without MOVE and UIDPLUS) are errors.
func (s *Service) Apply(ctx context.Context, userID, accountID string, items []ApplyItem) (ApplyResult, error) {
	start := time.Now()
	if _, _, err := s.loadAccount(ctx, userID, accountID); err != nil {
		return ApplyResult{}, err
	}
	release, ok := s.Reserve(accountID)
	if !ok {
		return ApplyResult{}, ErrBusy
	}
	defer release()
	// A delete that committed since the first look must answer not found,
	// not fail on the run's foreign key.
	acc, params, err := s.loadAccount(ctx, userID, accountID)
	if err != nil {
		return ApplyResult{}, err
	}
	bg, done, err := s.begin()
	if err != nil {
		return ApplyResult{}, err
	}
	defer done()
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(base, ApplyTimeout)
	defer cancel()
	if s.onIMAPContext != nil {
		s.onIMAPContext(cancel)
	}
	// Every write of the run log gets its own fresh timeout: when the IMAP
	// context ran out, the log must still be written.
	dbCtx := func() (context.Context, context.CancelFunc) { return context.WithTimeout(base, DBTimeout) }

	sess, err := s.Dialer.ConnectWrite(ctx, params)
	if err != nil {
		s.Logger.Info("triage apply connect failed", "user_id", userID, "account_id", accountID, "code", imapx.Code(err))
		return ApplyResult{}, err
	}
	defer sess.Close()
	folders, err := sess.Folders()
	if err != nil {
		return ApplyResult{}, err
	}
	caps := sess.Caps()
	if !caps.Move && !caps.UIDPlus {
		return ApplyResult{}, ErrApplyUnsupported
	}
	st, err := sess.Select("INBOX")
	if err != nil {
		return ApplyResult{}, err
	}
	uids := make([]uint32, len(items))
	for i, it := range items {
		uids[i] = it.UID
	}
	meta, err := sess.InboxMeta(uids)
	if err != nil {
		return ApplyResult{}, err
	}
	byUID := make(map[uint32]imapx.InboxMessage, len(meta))
	for _, m := range meta {
		byUID[m.UID] = m
	}
	gctx, gcancel := dbCtx()
	done2, err := s.guard().Copied(gctx, accountID, st.UIDValidity, uids)
	var movedBefore map[uint32]bool
	if err == nil {
		movedBefore, err = s.Runs.Moved(gctx, accountID, st.UIDValidity, uids)
	}
	gcancel()
	if err != nil {
		s.Logger.Error("reading the triage run log failed", "user_id", userID, "account_id", accountID, "error", err)
		return ApplyResult{}, err
	}

	cfg := *acc.Triage
	cctx, ccancel := dbCtx()
	cm, err := s.copyMailboxOf(cctx, userID, accountID, cfg)
	ccancel()
	if err != nil {
		s.Logger.Error("reading the copy mailbox failed", "user_id", userID, "account_id", accountID, "error", err)
		return ApplyResult{}, err
	}
	a := &applier{s: s, bg: bg, sess: sess, imapCtx: ctx, dbCtx: dbCtx, userID: userID, accountID: accountID,
		targets: map[string]accounts.Target{}, copyBox: cm, gmail: caps.Gmail}
	defer a.closeTarget()
	for _, t := range cm.targets {
		a.targets[t.Key] = t
	}
	delimiter := delimiterOf(folders)
	trash := resolveTrash(cfg.TrashFolder, folders)
	for _, it := range items {
		a.states = append(a.states, a.evaluate(it, st.UIDValidity, byUID, done2[it.UID], movedBefore[it.UID], cfg, delimiter, trash))
	}

	// A batch in which nothing is left to do (every mail stale or failed at
	// the check) changes nothing on the mailbox: it gets no run, so such
	// repeats cannot push real runs out of the log.
	runID, errorCode := "", ""
	if len(a.active()) > 0 {
		cctx, ccancel := dbCtx()
		runID, err = s.Runs.Create(cctx, userID, accountID, s.now())
		ccancel()
		if err != nil {
			s.Logger.Error("creating the triage run failed", "user_id", userID, "account_id", accountID, "error", err)
			return ApplyResult{}, err
		}
		a.runID = runID
		a.persist(a.states)

		a.createFolders(folders)
		a.openCopyMailbox()
		a.copyPhase()
		a.movePhase()

		for _, st := range a.states {
			if st.res == "" && st.item.Disposition == DispKeep {
				st.finish(ResultApplied, "")
			}
		}
		for _, st := range a.states {
			if st.res == "" {
				st.finish(ResultNotApplied, "connection_lost")
			}
		}
		a.persist(a.states)
	}

	res := a.result()
	if a.lost != "" {
		// The run says what happened, not which wire error it was.
		errorCode = "connection_lost"
		if a.lost == imapx.CodeTimeout {
			errorCode = imapx.CodeTimeout
		}
	}
	if runID != "" {
		fctx, fcancel := dbCtx()
		defer fcancel()
		if err := s.Runs.Finish(fctx, runID, res.State, errorCode, s.now()); err != nil {
			s.Logger.Error("finishing the triage run failed", "run_id", runID, "error", err)
		}
		if err := s.Runs.Prune(fctx, accountID, KeepRuns); err != nil {
			s.Logger.Error("pruning triage runs failed", "run_id", runID, "error", err)
		}
	}
	s.recordMetrics(a)
	s.Logger.Info("triage applied", "user_id", userID, "account_id", accountID, "copy_account_id", cfg.CopyAccountID, "run_id", runID, "state", res.State,
		"archive", res.Counts.Archive, "trash", res.Counts.Trash, "keep", res.Counts.Keep, "copies", res.Counts.Copies,
		"stale", res.Counts.Stale, "failed", res.Counts.Failed, "not_applied", res.Counts.NotApplied, "code", errorCode,
		"duration", time.Since(start).String())
	return res, nil
}

// evaluate re-validates one item against the live mailbox; the client's
// word is never trusted for the archive folder, nor for trash with copies on
// Gmail.
func (a *applier) evaluate(it ApplyItem, validity uint32, byUID map[uint32]imapx.InboxMessage, done CopiedTargets, moved bool, cfg accounts.TriageConfig, delimiter, trash string) *itemState {
	st := &itemState{item: it}
	m, present := byUID[it.UID]
	st.date = m.InternalDate
	switch {
	case it.UIDValidity != validity:
		st.finish(ResultStale, "uidvalidity_changed")
		return st
	case !present:
		st.finish(ResultStale, "uid_gone")
		return st
	case m.Deleted:
		st.finish(ResultStale, "flagged_deleted")
		return st
	case moved && it.Disposition != DispKeep:
		// An earlier run copied the mail to its destination but could not
		// remove the original; copying again would duplicate it there.
		st.moved = true
		st.finish(ResultFailed, "expunge_failed")
		return st
	}
	seen := map[string]bool{}
	for _, k := range it.CopyTo {
		if _, ok := a.targets[k]; !ok {
			st.finish(ResultFailed, "unknown_target")
			return st
		}
		if !seen[k] && !done.Has(k) {
			st.need = append(st.need, k)
		}
		seen[k] = true
	}
	switch it.Disposition {
	case DispKeep:
		if len(st.need) == 0 {
			st.finish(ResultStale, "already_applied")
		}
	case DispTrash:
		if trash == "" {
			st.finish(ResultFailed, "trash_unknown")
			return st
		}
		// On Gmail a copy in the same mailbox is a label of this very
		// message, and Trash removes every label: the copy would be gone.
		if trashLosesCopies(a.gmail, a.copyBox.remote(), it.CopyTo, done) {
			st.finish(ResultFailed, "gmail_copy_trash")
			return st
		}
		st.dest = trash
	case DispArchive:
		year := archive.SortDate(m.Date, m.InternalDate, a.s.now()).UTC().Year()
		folder, err := a.s.archiveName(cfg.ArchivePattern, year, delimiter)
		if err != nil {
			st.finish(ResultFailed, "archive_unavailable")
			return st
		}
		st.dest = folder
	}
	return st
}

func (a *applier) active() []*itemState {
	var out []*itemState
	for _, st := range a.states {
		if st.res == "" {
			out = append(out, st)
		}
	}
	return out
}

// createFolders creates each missing destination of the triaged mailbox
// once (the target folders too, unless they are in the copy mailbox); items
// that need a folder that could not be created fail.
func (a *applier) createFolders(folders []imapx.Folder) {
	localTargets := !a.copyBox.remote()
	existing := folderSet(folders)
	failed := map[string]bool{}
	tried := map[string]bool{}
	need := func(name string) {
		if name == "" || existing[name] || tried[name] || a.lost != "" {
			return
		}
		tried[name] = true
		if err := a.sess.Create(name); err != nil {
			if imapx.IsConnError(err) {
				a.setLost(err)
				return
			}
			if ok, herr := a.sess.HasFolder(name); herr != nil || !ok {
				failed[name] = true
				if herr != nil && imapx.IsConnError(herr) {
					a.setLost(herr)
				}
			}
		}
	}
	for _, st := range a.active() {
		if localTargets {
			for _, k := range st.need {
				need(a.targets[k].Folder)
			}
		}
		need(st.dest)
	}
	for _, st := range a.active() {
		for _, k := range st.need {
			if localTargets && failed[a.targets[k].Folder] {
				st.finish(ResultFailed, "folder_create_failed")
			}
		}
		if st.dest != "" && failed[st.dest] {
			st.finish(ResultFailed, "folder_create_failed")
		}
	}
	if a.lost != "" {
		a.markLost()
	}
}

// setLost notes a lost connection; a connection closed because the apply
// ran out of time is a timeout, not a protocol error.
func (a *applier) setLost(err error) {
	if a.imapCtx.Err() != nil {
		a.lost = imapx.CodeTimeout
		return
	}
	a.lost = imapx.Code(err)
}

func (a *applier) markLost() {
	for _, st := range a.active() {
		st.finish(ResultNotApplied, "connection_lost")
	}
}

// stop reports whether the server is shutting down and then ends every
// unprocessed mail as not_applied.
func (a *applier) stop() bool {
	if a.lost != "" {
		return true
	}
	// Out of time: send nothing more, the next chunk would only race with
	// the closing connection.
	if a.imapCtx.Err() != nil {
		a.setLost(nil)
		a.markLost()
		return true
	}
	if a.stopped || a.bg.Err() != nil {
		a.stopped = true
		for _, st := range a.active() {
			st.finish(ResultNotApplied, "shutting_down")
		}
		return true
	}
	return false
}

func (a *applier) chunkDone() {
	if a.s.afterChunk != nil {
		a.s.afterChunk()
	}
}

func uidsOfStates(sts []*itemState) []uint32 {
	out := make([]uint32, len(sts))
	for i, st := range sts {
		out[i] = st.item.UID
	}
	return out
}

// copyPhase makes every copy before any mail is moved.
func (a *applier) copyPhase() {
	if a.copyBox.remote() {
		a.remoteCopyPhase()
		return
	}
	for _, key := range a.targetKeys() {
		var group []*itemState
		for _, st := range a.active() {
			if slices.Contains(st.need, key) {
				group = append(group, st)
			}
		}
		for chunk := range slices.Chunk(group, chunkSize) {
			if a.stop() {
				return
			}
			a.copyChunk(key, a.targets[key].Folder, chunk)
			a.persist(chunk)
			a.chunkDone()
		}
	}
}

// targetKeys lists the target keys in copy order: paperless first.
func (a *applier) targetKeys() []string {
	keys := make([]string, 0, len(a.targets))
	for k := range a.targets {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if i := slices.Index(keys, accounts.KeyPaperless); i > 0 {
		keys = slices.Insert(slices.Delete(keys, i, i+1), 0, accounts.KeyPaperless)
	}
	return keys
}

func (a *applier) copyChunk(key, folder string, chunk []*itemState) {
	copied, err := a.sess.CopyTo(uidsOfStates(chunk), folder)
	if err == nil {
		a.noteCopies(key, chunk, copied)
		return
	}
	if imapx.IsConnError(err) {
		a.setLost(err)
		a.markLost()
		return
	}
	// One refused mail must not fail the others: retry one by one.
	for _, st := range chunk {
		if a.outOfTime() {
			return
		}
		got, err := a.sess.CopyTo([]uint32{st.item.UID}, folder)
		switch {
		case err == nil:
			a.noteCopies(key, []*itemState{st}, got)
		case imapx.IsConnError(err):
			a.setLost(err)
			a.markLost()
			return
		default:
			st.finish(ResultFailed, "copy_failed")
		}
		a.retried()
	}
}

func (a *applier) noteCopies(key string, chunk []*itemState, copied []uint32) {
	for _, st := range chunk {
		if slices.Contains(copied, st.item.UID) {
			st.copied = append(st.copied, key)
			a.copies++
			// A kept mail is done once its last copy exists.
			if st.item.Disposition == DispKeep && len(st.copied) == len(st.need) {
				st.finish(ResultApplied, "")
			}
		} else {
			st.finish(ResultStale, "uid_gone")
		}
	}
}

// movePhase moves the mails whose copies are all made to their folder.
func (a *applier) movePhase() {
	var dests []string
	for _, st := range a.active() {
		if st.dest != "" && !slices.Contains(dests, st.dest) {
			dests = append(dests, st.dest)
		}
	}
	for _, dest := range dests {
		var group []*itemState
		for _, st := range a.active() {
			if st.dest == dest {
				group = append(group, st)
			}
		}
		for chunk := range slices.Chunk(group, chunkSize) {
			if a.stop() {
				return
			}
			a.moveChunk(dest, chunk)
			a.persist(chunk)
			a.chunkDone()
		}
	}
}

func (a *applier) moveChunk(dest string, chunk []*itemState) {
	err := a.sess.MoveTo(uidsOfStates(chunk), dest)
	if err == nil {
		for _, st := range chunk {
			st.finish(ResultApplied, "")
		}
		return
	}
	me, ok := errors.AsType[*imapx.MoveError](err)
	if ok && me.Stage != "copy" {
		// The copy exists but the original was not (or not certainly)
		// removed: it may sit flagged \Deleted in the inbox. Retrying would
		// copy again, so the mails are reported failed, and remembered so a
		// repeat does not copy them a second time. A lost connection also
		// ends the apply.
		a.leftBehind(chunk)
		if imapx.IsConnError(err) {
			a.setLost(err)
			a.markLost()
		}
		return
	}
	if imapx.IsConnError(err) {
		a.setLost(err)
		a.markLost()
		return
	}
	if !ok {
		for _, st := range chunk {
			st.finish(ResultFailed, "move_failed")
		}
		return
	}
	// A refusal at the copy stage: nothing was copied for the chunk. Retry
	// one by one so a single bad mail does not fail the others.
	for _, st := range chunk {
		if a.outOfTime() {
			return
		}
		err := a.sess.MoveTo([]uint32{st.item.UID}, dest)
		me, isMove := errors.AsType[*imapx.MoveError](err)
		switch {
		case err == nil:
			st.finish(ResultApplied, "")
		case isMove && me.Stage != "copy":
			a.leftBehind([]*itemState{st})
			if imapx.IsConnError(err) {
				a.setLost(err)
				a.markLost()
				return
			}
		case imapx.IsConnError(err):
			a.setLost(err)
			a.markLost()
			return
		default:
			st.finish(ResultFailed, "move_failed")
		}
		a.retried()
	}
}

// outOfTime ends the apply like stop() does when the IMAP context ran out,
// so the per-UID retry loops send nothing more either.
func (a *applier) outOfTime() bool {
	if a.imapCtx.Err() == nil {
		return false
	}
	a.setLost(nil)
	a.markLost()
	return true
}

// retried is the test hook after each single-UID retry.
func (a *applier) retried() {
	if a.s.afterRetry != nil {
		a.s.afterRetry()
	}
}

// leftBehind records mails whose copy in the destination exists but whose
// original may still be in the inbox.
func (a *applier) leftBehind(chunk []*itemState) {
	for _, st := range chunk {
		st.moved = true
		st.finish(ResultFailed, "expunge_failed")
	}
}

// persist writes the rows of the given mails (an unfinished mail is stored
// as not_applied with the copies made so far).
func (a *applier) persist(sts []*itemState) {
	rows := make([]itemRow, len(sts))
	for i, st := range sts {
		rows[i] = st.row()
	}
	ctx, cancel := a.dbCtx()
	defer cancel()
	if err := a.s.Runs.AddItems(ctx, a.runID, rows); err != nil {
		a.s.Logger.Error("storing triage items failed", "run_id", a.runID, "error", err)
	}
}

func (a *applier) result() ApplyResult {
	res := ApplyResult{RunID: a.runID, Items: make([]ItemResult, len(a.states))}
	res.Counts.Copies = a.copies
	for i, st := range a.states {
		res.Items[i] = ItemResult{UID: st.item.UID, Result: st.res, Code: st.code}
		switch st.res {
		case ResultApplied:
			switch st.item.Disposition {
			case DispArchive:
				res.Counts.Archive++
			case DispTrash:
				res.Counts.Trash++
			default:
				res.Counts.Keep++
			}
		case ResultStale:
			res.Counts.Stale++
		case ResultFailed:
			res.Counts.Failed++
		case ResultNotApplied:
			res.Counts.NotApplied++
		}
	}
	applied := res.Counts.Archive + res.Counts.Trash + res.Counts.Keep
	bad := res.Counts.Failed + res.Counts.NotApplied
	switch {
	case a.stopped:
		res.State = RunInterrupted
	case bad == 0:
		res.State = RunSucceeded
	case applied > 0:
		res.State = RunPartial
	default:
		res.State = RunFailed
	}
	return res
}

func (s *Service) recordMetrics(a *applier) {
	if s.Metrics == nil {
		return
	}
	s.Metrics.add("copy", ResultApplied, a.copies)
	for _, st := range a.states {
		s.Metrics.add(st.item.Disposition, st.res, 1)
	}
}
