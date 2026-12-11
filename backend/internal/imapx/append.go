package imapx

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
)

// ErrAppendInbox is returned by Append for INBOX and empty folder names,
// before anything is sent. It counts as a refused command, not a connection
// error.
var ErrAppendInbox = coded(CodeCommandRefused, &imap.Error{Type: imap.StatusResponseTypeNo, Text: "not sent: append into INBOX or an unnamed folder"})

// AppendSession is a Session that may add mail to the copy-target folders of
// another mailbox. Only Dialer.ConnectAppend returns one, and only triage
// asks for it. Its only writes are CREATE and APPEND; it never selects a
// folder, so it cannot change or remove an existing message. The triaged
// mailbox's WriteSession has no Append.
type AppendSession struct{ *Session }

// ConnectAppend connects like Connect and returns the appending session.
func (d Dialer) ConnectAppend(ctx context.Context, p ConnParams) (*AppendSession, error) {
	s, err := d.Connect(ctx, p)
	if err != nil {
		return nil, err
	}
	return &AppendSession{Session: s}, nil
}

// Create makes a folder; one that already exists is not an error.
func (a *AppendSession) Create(name string) error {
	return (&WriteSession{Session: a.Session}).Create(name)
}

// Append adds the size bytes of r to folder as a new message with the given
// INTERNALDATE (zero: the server's time) and no flags, so it arrives unread.
// A refusal is *Error{CodeCommandRefused}; anything else is a connection
// error, after which it is unknown whether the server stored the message.
func (a *AppendSession) Append(folder string, r io.Reader, size int64, internalDate time.Time) error {
	if folder == "" || strings.EqualFold(folder, "INBOX") {
		return ErrAppendInbox
	}
	cmd := a.client.Append(folder, size, &imap.AppendOptions{Time: internalDate})
	if _, err := io.CopyN(cmd, r, size); err != nil {
		// A short literal leaves the server waiting for the rest: the
		// connection cannot be used any more.
		a.client.Close()
		return connErr(err)
	}
	closeErr := cmd.Close()
	if _, err := cmd.Wait(); err != nil {
		return writeErr(err)
	}
	if closeErr != nil {
		return connErr(closeErr)
	}
	return nil
}
