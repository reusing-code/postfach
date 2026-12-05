package imapx

import (
	"errors"
	"io"
	"slices"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// MailboxStatus is what EXAMINE reports.
type MailboxStatus struct {
	UIDValidity uint32
	UIDNext     uint32
	Messages    uint32
}

// IsConnError reports whether err left the connection unusable (as opposed
// to a tagged NO/BAD answer, after which the session can go on).
func IsConnError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := errors.AsType[*imap.Error](err); ok {
		return false
	}
	var ce *CommandError
	return !errors.As(err, &ce)
}

func connErr(err error) error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	if isTimeout(err) {
		return coded(CodeTimeout, err)
	}
	return coded(CodeProtocolError, err)
}

// Examine opens a folder read-only (EXAMINE, never SELECT). A folder the
// server refuses (NONEXISTENT or any NO) is folder_missing.
func (s *Session) Examine(name string) (MailboxStatus, error) {
	data, err := s.client.Select(name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		if imapErr, ok := errors.AsType[*imap.Error](err); ok {
			return MailboxStatus{}, coded(CodeFolderMissing, imapErr)
		}
		return MailboxStatus{}, connErr(err)
	}
	return MailboxStatus{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext), Messages: data.NumMessages}, nil
}

// UIDsAbove returns the UIDs above last, sorted. "UID SEARCH UID n:*" always
// contains the highest UID, even below n, so the result is filtered.
func (s *Session) UIDsAbove(last uint32) ([]uint32, error) {
	criteria := &imap.SearchCriteria{UID: []imap.UIDSet{{{Start: imap.UID(last + 1), Stop: 0}}}}
	data, err := s.client.UIDSearch(criteria, nil).Wait()
	if err != nil {
		if _, ok := errors.AsType[*imap.Error](err); ok {
			return nil, coded(CodeProtocolError, err)
		}
		return nil, connErr(err)
	}
	var out []uint32
	for _, uid := range data.AllUIDs() {
		if uint32(uid) > last {
			out = append(out, uint32(uid))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// MessageMeta is a message's size and INTERNALDATE.
type MessageMeta struct {
	UID          uint32
	Size         int64
	InternalDate time.Time
}

// Meta fetches UID, RFC822.SIZE and INTERNALDATE. UIDs that no longer exist
// are missing from the result.
func (s *Session) Meta(uids []uint32) ([]MessageMeta, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	msgs, err := s.client.Fetch(uidSet(uids), &imap.FetchOptions{UID: true, RFC822Size: true, InternalDate: true}).Collect()
	if err != nil {
		if _, ok := errors.AsType[*imap.Error](err); ok {
			return nil, coded(CodeProtocolError, err)
		}
		return nil, connErr(err)
	}
	out := make([]MessageMeta, 0, len(msgs))
	for _, m := range msgs {
		if m.UID == 0 {
			continue
		}
		out = append(out, MessageMeta{UID: uint32(m.UID), Size: m.RFC822Size, InternalDate: m.InternalDate})
	}
	return out, nil
}

func uidSet(uids []uint32) imap.UIDSet {
	var set imap.UIDSet
	for _, u := range uids {
		set.AddNum(imap.UID(u))
	}
	return set
}

// StageFunc receives a message body; it must read it to the end. It returns
// the function that commits the message once its UID is known (servers may
// send the UID after the body). FetchBodies calls it exactly once per staged
// body; commit(0) means no UID came and the staged body must be discarded.
type StageFunc func(body io.Reader) (commit func(uid uint32) error, err error)

// CommandError is a tagged NO/BAD to a FETCH: the connection is still
// usable; Delivered lists the UIDs committed before it.
type CommandError struct {
	Delivered []uint32
	Err       error
}

func (e *CommandError) Error() string { return "imap: fetch refused" }
func (e *CommandError) Unwrap() error { return e.Err }

// FetchBodies streams BODY.PEEK[] of uids through stage and commits each
// message. An error of stage or commit ends the fetch and is returned as is;
// a refused FETCH is a *CommandError; anything else is a connection error.
func (s *Session) FetchBodies(uids []uint32, stage StageFunc) error {
	if len(uids) == 0 {
		return nil
	}
	section := &imap.FetchItemBodySection{Peek: true}
	cmd := s.client.Fetch(uidSet(uids), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}})
	var delivered []uint32
	var callbackErr error
	for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
		if callbackErr != nil {
			continue
		}
		uid, commit, err := readMessage(msg, stage)
		if err != nil {
			callbackErr = err
			continue
		}
		if commit == nil {
			continue
		}
		if uid == 0 {
			commit(0)
			continue
		}
		if err := commit(uid); err != nil {
			callbackErr = err
			continue
		}
		delivered = append(delivered, uid)
	}
	err := cmd.Close()
	if callbackErr != nil {
		return callbackErr
	}
	if err != nil {
		if _, ok := errors.AsType[*imap.Error](err); ok {
			return &CommandError{Delivered: delivered, Err: err}
		}
		return connErr(err)
	}
	return nil
}

func readMessage(msg *imapclient.FetchMessageData, stage StageFunc) (uint32, func(uint32) error, error) {
	var uid uint32
	var commit func(uint32) error
	for item := msg.Next(); item != nil; item = msg.Next() {
		switch item := item.(type) {
		case imapclient.FetchItemDataUID:
			uid = uint32(item.UID)
		case imapclient.FetchItemDataBodySection:
			if item.Literal == nil {
				continue
			}
			c, err := stage(item.Literal)
			if err != nil {
				io.Copy(io.Discard, item.Literal)
				return 0, nil, err
			}
			commit = c
		}
	}
	return uid, commit, nil
}
