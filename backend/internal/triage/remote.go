package triage

import (
	"errors"
	"io"
	"os"
	"slices"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

// Result codes of copies into the copy mailbox.
const (
	codeCopyAccountUnavailable = "copy_account_unavailable"
	codeTooLarge               = "too_large"
	codeFetchFailed            = "fetch_failed"
)

// needsCopies lists the mails still to process that need a copy.
func (a *applier) needsCopies() []*itemState {
	var out []*itemState
	for _, st := range a.active() {
		if len(st.need) > 0 {
			out = append(out, st)
		}
	}
	return out
}

// openCopyMailbox connects to the copy mailbox when a mail needs a copy
// there and creates the missing target folders. When the copy mailbox
// cannot be reached, the mails that need copies fail and the others go on.
func (a *applier) openCopyMailbox() {
	if !a.copyBox.remote() || a.lost != "" {
		return
	}
	needing := a.needsCopies()
	if len(needing) == 0 {
		return
	}
	unavailable := func(code string) {
		a.s.Logger.Info("triage copy mailbox unavailable", "user_id", a.userID, "account_id", a.accountID,
			"copy_account_id", a.copyBox.account.ID, "code", code)
		a.closeTarget()
		for _, st := range needing {
			st.finish(ResultFailed, codeCopyAccountUnavailable)
		}
	}
	if a.s.Blobs == nil {
		unavailable("no_staging")
		return
	}
	cctx, cancel := a.dbCtx()
	params, err := a.s.Accounts.Credentials(cctx, a.userID, a.copyBox.account.ID)
	cancel()
	if err != nil {
		unavailable("credentials_unreadable")
		return
	}
	target, err := a.s.Dialer.ConnectAppend(a.imapCtx, params)
	if err != nil {
		unavailable(imapx.Code(err))
		return
	}
	a.target = target
	folders, err := target.Folders()
	if err != nil {
		unavailable(imapx.Code(err))
		return
	}
	existing := folderSet(folders)
	failed := map[string]bool{}
	for _, key := range a.targetKeys() {
		name := a.targets[key].Folder
		if existing[name] || !slices.ContainsFunc(needing, func(st *itemState) bool { return slices.Contains(st.need, key) }) {
			continue
		}
		if err := target.Create(name); err != nil {
			if imapx.IsConnError(err) {
				unavailable(imapx.Code(err))
				return
			}
			if ok, herr := target.HasFolder(name); herr != nil || !ok {
				if herr != nil && imapx.IsConnError(herr) {
					unavailable(imapx.Code(herr))
					return
				}
				failed[name] = true
			}
		}
	}
	for _, st := range needing {
		for _, k := range st.need {
			if failed[a.targets[k].Folder] {
				st.finish(ResultFailed, "folder_create_failed")
			}
		}
	}
}

func (a *applier) closeTarget() {
	if a.target != nil {
		a.target.Close()
		a.target = nil
	}
}

// remoteCopyPhase copies mail by mail into the copy mailbox: the body is
// fetched once (BODY.PEEK[]), staged, and appended to every target the mail
// needs. Each append is logged before the next one, so a repeat never
// appends twice.
func (a *applier) remoteCopyPhase() {
	if a.target == nil {
		return
	}
	keys := a.targetKeys()
	for _, st := range a.needsCopies() {
		if st.res != "" {
			continue
		}
		if a.stop() {
			return
		}
		a.remoteCopy(st, keys)
		a.persist([]*itemState{st})
		a.chunkDone()
	}
}

func (a *applier) remoteCopy(st *itemState, keys []string) {
	staged, ok := a.stage(st)
	if !ok {
		return
	}
	defer a.s.Blobs.Discard(staged)
	for _, key := range keys {
		if !slices.Contains(st.need, key) {
			continue
		}
		if a.outOfTime() {
			return
		}
		f, err := os.Open(staged.Path)
		if err != nil {
			a.s.Logger.Error("opening a staged triage copy failed", "account_id", a.accountID, "error", err)
			st.finish(ResultFailed, "copy_failed")
			return
		}
		err = a.target.Append(a.targets[key].Folder, f, staged.Size, st.date)
		f.Close()
		switch {
		case err == nil:
			st.copied = append(st.copied, key)
			st.remote = append(st.remote, key)
			a.copies++
			if st.item.Disposition == DispKeep && len(st.copied) == len(st.need) {
				st.finish(ResultApplied, "")
			}
			a.persist([]*itemState{st})
		case imapx.IsConnError(err):
			// It is unknown whether the server stored the mail.
			a.setLost(err)
			a.markLost()
			return
		default:
			st.finish(ResultFailed, "copy_failed")
			return
		}
	}
}

// stage fetches the mail's body read-only into a staging file. On failure
// the mail is finished and ok is false.
func (a *applier) stage(st *itemState) (staged *blobstore.Staged, ok bool) {
	uid := st.item.UID
	var stageErr error
	err := a.sess.FetchBodies([]uint32{uid}, func(body io.Reader) (func(uint32) error, error) {
		s, err := a.s.Blobs.Stage(body, a.s.MaxMessageSize)
		if err != nil {
			stageErr = err
			return nil, err
		}
		return func(got uint32) error {
			if got != uid || staged != nil {
				a.s.Blobs.Discard(s)
				return nil
			}
			staged = s
			return nil
		}, nil
	})
	if err == nil && staged != nil {
		return staged, true
	}
	a.s.Blobs.Discard(staged)
	var ce *imapx.CommandError
	switch {
	case errors.Is(stageErr, blobstore.ErrTooLarge):
		st.finish(ResultFailed, codeTooLarge)
	case stageErr != nil:
		a.s.Logger.Error("staging a triage copy failed", "account_id", a.accountID, "error", stageErr)
		st.finish(ResultFailed, "copy_failed")
	case errors.As(err, &ce):
		st.finish(ResultFailed, codeFetchFailed)
	case err != nil:
		a.setLost(err)
		a.markLost()
	default:
		st.finish(ResultStale, "uid_gone")
	}
	return nil, false
}
