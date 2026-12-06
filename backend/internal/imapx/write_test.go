package imapx

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

func connectWrite(t *testing.T, srv *imapfake.Server) *WriteSession {
	t.Helper()
	w, err := Dialer{RootCAs: srv.RootCAs()}.ConnectWrite(t.Context(), params(srv, SecurityTLS))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w
}

func writeFixture(t *testing.T, opts ...imapfake.Option) (*imapfake.Server, *WriteSession) {
	t.Helper()
	srv := imapfake.New(t, opts...)
	srv.AddFolder("dest", 5)
	for _, b := range []string{"a", "b", "c", "d"} {
		srv.Append("INBOX", []byte("Subject: "+b+"\r\n\r\n"+b), time.Now())
	}
	w := connectWrite(t, srv)
	if _, err := w.Select("INBOX"); err != nil {
		t.Fatal(err)
	}
	return srv, w
}

// assertSafe fails when any recorded call is one the triage path must never
// send.
func assertSafe(t *testing.T, srv *imapfake.Server) {
	t.Helper()
	for _, c := range srv.Calls() {
		switch c.Verb {
		case "EXPUNGE", "DELETE", "RENAME", "APPEND", "SUBSCRIBE", "STORE", "COPY", "MOVE":
			t.Errorf("forbidden command %+v", c)
		case "UID STORE":
			if c.Op != "+FLAGS.SILENT" || !slices.Equal(c.Flags, []imap.Flag{imap.FlagDeleted}) {
				t.Errorf("unsafe store %+v", c)
			}
		}
	}
}

func verbs(srv *imapfake.Server, from int) []string {
	var out []string
	for _, c := range srv.Calls()[from:] {
		out = append(out, c.Verb)
	}
	return out
}

func TestWriteSelectAndCreate(t *testing.T) {
	srv, w := writeFixture(t)
	if st, err := w.Select("dest"); err != nil || st.UIDValidity != 5 {
		t.Fatalf("Select = %+v, %v", st, err)
	}
	if _, err := w.Select("missing"); Code(err) != CodeFolderMissing {
		t.Errorf("Select(missing) = %v", err)
	}
	if err := w.Create("new"); err != nil || !srv.HasFolder("new") {
		t.Errorf("Create(new) = %v", err)
	}
	if err := w.Create("new"); err != nil {
		t.Errorf("Create(existing) = %v, want nil", err)
	}
	srv.RefuseCreate("nope")
	err := w.Create("nope")
	if Code(err) != CodeCommandRefused || IsConnError(err) || srv.HasFolder("nope") {
		t.Errorf("Create(refused) = %v (conn error %v)", err, IsConnError(err))
	}
	if ok, err := w.HasFolder("new"); err != nil || !ok {
		t.Errorf("HasFolder(new) = %v, %v", ok, err)
	}
	assertSafe(t, srv)
}

func TestCopyTo(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{
		"copyuid": nil,
		"none":    {imapfake.WithoutUIDPlus(), imapfake.WithoutMove()},
	} {
		srv, w := writeFixture(t, opts...)
		got, err := w.CopyTo([]uint32{1, 3, 99}, "dest")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := []uint32{1, 3}
		if name == "none" {
			want = []uint32{1, 3, 99}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: copied = %v, want %v", name, got, want)
		}
		if !slices.Equal(srv.UIDs("INBOX"), []uint32{1, 2, 3, 4}) || len(srv.UIDs("dest")) != 2 {
			t.Errorf("%s: inbox %v dest %v", name, srv.UIDs("INBOX"), srv.UIDs("dest"))
		}
		assertSafe(t, srv)
	}

	srv, w := writeFixture(t)
	srv.RefuseCopyTo("dest")
	_, err := w.CopyTo([]uint32{1}, "dest")
	if Code(err) != CodeCommandRefused || IsConnError(err) {
		t.Errorf("refused copy = %v", err)
	}
	if _, err := w.CopyTo([]uint32{1}, "missing"); Code(err) != CodeCommandRefused {
		t.Errorf("copy to a missing folder = %v", err)
	}
}

func TestMoveToWithMove(t *testing.T) {
	srv, w := writeFixture(t)
	from := len(srv.Calls())
	if err := w.MoveTo([]uint32{2, 3}, "dest"); err != nil {
		t.Fatal(err)
	}
	if got := verbs(srv, from); !slices.Equal(got, []string{"UID MOVE"}) {
		t.Errorf("commands = %v", got)
	}
	if !slices.Equal(srv.UIDs("INBOX"), []uint32{1, 4}) || len(srv.UIDs("dest")) != 2 {
		t.Errorf("inbox %v dest %v", srv.UIDs("INBOX"), srv.UIDs("dest"))
	}
	assertSafe(t, srv)
}

func TestMoveToWithUIDPlusOnly(t *testing.T) {
	srv, w := writeFixture(t, imapfake.WithoutMove())
	srv.SetFlag("INBOX", 1, imap.FlagDeleted) // someone else's mail
	from := len(srv.Calls())
	if err := w.MoveTo([]uint32{2, 3}, "dest"); err != nil {
		t.Fatal(err)
	}
	calls := srv.Calls()[from:]
	if len(calls) != 3 || calls[0].Verb != "UID COPY" || calls[1].Verb != "UID STORE" || calls[2].Verb != "UID EXPUNGE" {
		t.Fatalf("calls = %+v", calls)
	}
	for _, c := range calls {
		if !slices.Equal(c.UIDs, []uint32{2, 3}) {
			t.Errorf("%s UIDs = %v", c.Verb, c.UIDs)
		}
	}
	if calls[1].Op != "+FLAGS.SILENT" || !slices.Equal(calls[1].Flags, []imap.Flag{imap.FlagDeleted}) {
		t.Errorf("store = %+v", calls[1])
	}
	if !slices.Equal(srv.UIDs("INBOX"), []uint32{1, 4}) || len(srv.UIDs("dest")) != 2 {
		t.Errorf("inbox %v dest %v", srv.UIDs("INBOX"), srv.UIDs("dest"))
	}
	if f := srv.Flags("INBOX", 1); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
		t.Errorf("the other client's mail changed: %v", f)
	}
	assertSafe(t, srv)
}

func TestMoveToWithNeither(t *testing.T) {
	srv, w := writeFixture(t, imapfake.WithoutMove(), imapfake.WithoutUIDPlus())
	from := len(srv.Calls())
	err := w.MoveTo([]uint32{1}, "dest")
	if !errors.Is(err, ErrNoMoveSupport) {
		t.Fatalf("err = %v", err)
	}
	if got := verbs(srv, from); len(got) != 0 {
		t.Errorf("commands were sent: %v", got)
	}
	if len(srv.UIDs("INBOX")) != 4 {
		t.Errorf("inbox = %v", srv.UIDs("INBOX"))
	}
}

func TestMoveToFailurePaths(t *testing.T) {
	t.Run("refused copy leaves the original alone", func(t *testing.T) {
		srv, w := writeFixture(t, imapfake.WithoutMove())
		srv.RefuseCopyTo("dest")
		err := w.MoveTo([]uint32{1}, "dest")
		var me *MoveError
		if !errors.As(err, &me) || me.Stage != "copy" || IsConnError(err) {
			t.Fatalf("err = %v", err)
		}
		for _, c := range srv.Calls() {
			if c.Verb == "UID STORE" || c.Verb == "UID EXPUNGE" {
				t.Errorf("sent %s after a failed copy", c.Verb)
			}
		}
		if len(srv.Flags("INBOX", 1)) != 0 || len(srv.UIDs("INBOX")) != 4 {
			t.Error("the original changed")
		}
	})
	for _, stage := range []struct{ verb, want string }{{"UID STORE", "flag"}, {"UID EXPUNGE", "expunge"}} {
		t.Run("drop at "+stage.verb, func(t *testing.T) {
			srv, w := writeFixture(t, imapfake.WithoutMove())
			srv.DropOnCommand(stage.verb)
			err := w.MoveTo([]uint32{1}, "dest")
			var me *MoveError
			if !errors.As(err, &me) || me.Stage != stage.want || !IsConnError(err) {
				t.Fatalf("err = %v (conn error %v)", err, IsConnError(err))
			}
			assertSafe(t, srv)
		})
	}
	t.Run("drop at UID MOVE", func(t *testing.T) {
		srv, w := writeFixture(t)
		srv.DropOnCommand("UID MOVE")
		if err := w.MoveTo([]uint32{1}, "dest"); !IsConnError(err) {
			t.Errorf("err = %v", err)
		}
		if len(srv.UIDs("dest")) != 0 {
			t.Error("a dropped MOVE was executed")
		}
	})
}

// Closing a write session only logs out: a mail someone else flagged
// \Deleted must survive, and no EXPUNGE may be sent (go-imap's server turns
// a CLOSE into one, so this also pins that nothing sends CLOSE).
func TestClosingAWriteSessionNeverExpunges(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{"move": nil, "uidplus": {imapfake.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			srv, w := writeFixture(t, opts...)
			srv.SetFlag("INBOX", 1, imap.FlagDeleted)
			if err := w.MoveTo([]uint32{2}, "dest"); err != nil {
				t.Fatal(err)
			}
			w.Close()
			for _, c := range srv.Calls() {
				if c.Verb == "EXPUNGE" {
					t.Errorf("plain EXPUNGE sent: %+v", c)
				}
			}
			if got := srv.UIDs("INBOX"); !slices.Contains(got, 1) {
				t.Errorf("inbox = %v: the other client's \\Deleted mail was removed", got)
			}
			if f := srv.Flags("INBOX", 1); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
				t.Errorf("flags = %v", f)
			}
		})
	}
}
