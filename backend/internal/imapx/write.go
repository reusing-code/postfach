package imapx

import (
	"context"
	"errors"

	"github.com/emersion/go-imap/v2"
)

// CodeCommandRefused is a tagged NO or BAD to a command; the session is
// still usable.
const CodeCommandRefused = "command_refused"

// ErrNoMoveSupport means the server has neither MOVE nor UIDPLUS; nothing
// was sent.
var ErrNoMoveSupport = &Error{Code: "no_move_support"}

// MoveError is a failed MoveTo. Stage is where it failed: "copy" (the mail
// was not copied, so it was not changed), "flag" or "expunge" (the copy
// exists; the original may still be there).
type MoveError struct {
	Stage string
	Err   error
}

func (e *MoveError) Error() string { return "imap: move failed at " + e.Stage }
func (e *MoveError) Unwrap() error { return e.Err }

// WriteSession is a Session that may change the mailbox. Only
// Dialer.ConnectWrite returns one, and only the triage package asks for it;
// the backup works on the read-only Session.
//
// It never sends a plain EXPUNGE, CLOSE or UNSELECT-with-expunge and never
// calls the library's Move fallback: a mail leaves a folder only through
// UID MOVE, or UID COPY + UID STORE +FLAGS.SILENT (\Deleted) + UID EXPUNGE
// of exactly the copied UIDs.
type WriteSession struct{ *Session }

// ConnectWrite connects like Connect and returns the writing session.
func (d Dialer) ConnectWrite(ctx context.Context, p ConnParams) (*WriteSession, error) {
	s, err := d.Connect(ctx, p)
	if err != nil {
		return nil, err
	}
	return &WriteSession{Session: s}, nil
}

func writeErr(err error) error {
	if _, ok := errors.AsType[*imap.Error](err); ok {
		return coded(CodeCommandRefused, err)
	}
	return connErr(err)
}

// Select opens a folder read-write. A folder the server refuses is
// folder_missing.
func (w *WriteSession) Select(name string) (MailboxStatus, error) {
	data, err := w.client.Select(name, &imap.SelectOptions{}).Wait()
	if err != nil {
		if imapErr, ok := errors.AsType[*imap.Error](err); ok {
			return MailboxStatus{}, coded(CodeFolderMissing, imapErr)
		}
		return MailboxStatus{}, connErr(err)
	}
	return MailboxStatus{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext), Messages: data.NumMessages}, nil
}

// Create makes a folder; one that already exists is not an error.
func (w *WriteSession) Create(name string) error {
	err := w.client.Create(name, nil).Wait()
	if imapErr, ok := errors.AsType[*imap.Error](err); ok && imapErr.Code == imap.ResponseCodeAlreadyExists {
		return nil
	}
	if err != nil {
		return writeErr(err)
	}
	return nil
}

// CopyTo copies messages of the selected folder (UID COPY; the originals
// stay) and returns the source UIDs that were copied: those of COPYUID when
// the server sent it, else all of uids.
func (w *WriteSession) CopyTo(uids []uint32, dest string) ([]uint32, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	data, err := w.client.Copy(uidSet(uids), dest).Wait()
	if err != nil {
		return nil, writeErr(err)
	}
	if data != nil && len(data.SourceUIDs) > 0 {
		if nums, ok := data.SourceUIDs.Nums(); ok {
			out := make([]uint32, len(nums))
			for i, n := range nums {
				out[i] = uint32(n)
			}
			return out, nil
		}
	}
	return append([]uint32(nil), uids...), nil
}

// MoveTo moves messages of the selected folder to dest: UID MOVE when the
// server has MOVE; else with UIDPLUS UID COPY, then UID STORE +FLAGS.SILENT
// (\Deleted) and UID EXPUNGE on exactly the UIDs the copy reported. With
// neither it returns ErrNoMoveSupport before sending anything.
func (w *WriteSession) MoveTo(uids []uint32, dest string) error {
	if len(uids) == 0 {
		return nil
	}
	caps := w.Caps()
	switch {
	case caps.Move:
		// Move only issues UID MOVE here; its COPY+STORE+plain EXPUNGE fallback
		// is for servers without MOVE. It decides with its own c.Caps() call,
		// so the two reads could in theory disagree if the server changed its
		// capabilities between them (a CAPABILITY update that drops MOVE and
		// UIDPLUS). That needs a server that does so mid-session; the
		// fallback would then pipeline COPY, STORE and a plain EXPUNGE
		// without waiting for the COPY. TestMoveToWithMove pins that the
		// MOVE case sends exactly one UID MOVE.
		if _, err := w.client.Move(uidSet(uids), dest).Wait(); err != nil {
			return &MoveError{Stage: "copy", Err: writeErr(err)}
		}
		return nil
	case caps.UIDPlus:
		copied, err := w.CopyTo(uids, dest)
		if err != nil {
			return &MoveError{Stage: "copy", Err: err}
		}
		if len(copied) == 0 {
			return nil
		}
		set := uidSet(copied)
		store := &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}
		if err := w.client.Store(set, store, nil).Close(); err != nil {
			return &MoveError{Stage: "flag", Err: writeErr(err)}
		}
		if err := w.client.UIDExpunge(set).Close(); err != nil {
			return &MoveError{Stage: "expunge", Err: writeErr(err)}
		}
		return nil
	}
	return ErrNoMoveSupport
}
