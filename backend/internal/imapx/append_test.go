package imapx

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

func appendFixture(t *testing.T) (*imapfake.Server, *AppendSession) {
	t.Helper()
	srv := imapfake.New(t)
	srv.AddFolder("Paperless", 5)
	a, err := Dialer{RootCAs: srv.RootCAs()}.ConnectAppend(t.Context(), params(srv, SecurityTLS))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return srv, a
}

func TestAppendSession(t *testing.T) {
	srv, a := appendFixture(t)
	raw := []byte("Subject: a\r\n\r\nbody\r\n")
	date := time.Date(2023, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := a.Append("Paperless", bytes.NewReader(raw), int64(len(raw)), date); err != nil {
		t.Fatal(err)
	}
	if err := a.Create("Kontor"); err != nil || !srv.HasFolder("Kontor") {
		t.Fatalf("Create = %v", err)
	}
	if err := a.Create("Kontor"); err != nil {
		t.Errorf("Create(existing) = %v", err)
	}
	if err := a.Append("Kontor", bytes.NewReader(raw), int64(len(raw)), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(srv.Body("Paperless", 1), raw) || !srv.InternalDate("Paperless", 1).Equal(date) {
		t.Errorf("stored %q at %v", srv.Body("Paperless", 1), srv.InternalDate("Paperless", 1))
	}
	for _, f := range []string{"Paperless", "Kontor"} {
		if flags := srv.Flags(f, 1); len(flags) != 0 {
			t.Errorf("%s flags = %v, want none (unread)", f, flags)
		}
	}
	if got := verbs(srv, 0); !slices.Equal(got, []string{"LOGIN", "APPEND", "CREATE", "CREATE", "APPEND"}) {
		t.Errorf("commands = %v", got)
	}
	for _, c := range srv.Calls() {
		if c.Verb == "APPEND" && (len(c.Flags) != 0 || c.Size != int64(len(raw))) {
			t.Errorf("append call = %+v", c)
		}
	}
}

func TestAppendFailures(t *testing.T) {
	raw := []byte("Subject: a\r\n\r\nbody\r\n")
	t.Run("refused", func(t *testing.T) {
		srv, a := appendFixture(t)
		srv.RefuseAppend("Paperless")
		err := a.Append("Paperless", bytes.NewReader(raw), int64(len(raw)), time.Time{})
		if Code(err) != CodeCommandRefused || IsConnError(err) {
			t.Errorf("err = %v (conn error %v)", err, IsConnError(err))
		}
		if strings.Contains(err.Error(), imapfake.ServerText) {
			t.Errorf("error text carries server text: %v", err)
		}
		if err := a.Append("missing", bytes.NewReader(raw), int64(len(raw)), time.Time{}); Code(err) != CodeCommandRefused {
			t.Errorf("append to a missing folder = %v", err)
		}
		if err := a.Create("Kontor"); err != nil {
			t.Errorf("session unusable after a refusal: %v", err)
		}
	})
	t.Run("INBOX is never sent", func(t *testing.T) {
		srv, a := appendFixture(t)
		for _, name := range []string{"INBOX", "inbox", ""} {
			err := a.Append(name, bytes.NewReader(raw), int64(len(raw)), time.Time{})
			if !errors.Is(err, ErrAppendInbox) || IsConnError(err) {
				t.Errorf("Append(%q) = %v", name, err)
			}
		}
		if got := verbs(srv, 0); !slices.Equal(got, []string{"LOGIN"}) {
			t.Errorf("commands = %v", got)
		}
	})
	t.Run("dropped", func(t *testing.T) {
		srv, a := appendFixture(t)
		srv.DropOnCommand("APPEND")
		if err := a.Append("Paperless", bytes.NewReader(raw), int64(len(raw)), time.Time{}); !IsConnError(err) {
			t.Errorf("err = %v", err)
		}
		if len(srv.UIDs("Paperless")) != 0 {
			t.Error("a dropped APPEND was stored")
		}
	})
	t.Run("short body", func(t *testing.T) {
		srv, a := appendFixture(t)
		if err := a.Append("Paperless", bytes.NewReader(raw[:4]), int64(len(raw)), time.Time{}); !IsConnError(err) {
			t.Errorf("err = %v", err)
		}
		if len(srv.UIDs("Paperless")) != 0 {
			t.Error("a short APPEND was stored")
		}
	})
}

func methods(typ reflect.Type) []string {
	var out []string
	for i := range typ.NumMethod() {
		out = append(out, typ.Method(i).Name)
	}
	slices.Sort(out)
	return out
}

// Only AppendSession may APPEND; the session on the triaged mailbox must
// not be able to.
func TestOnlyTheAppendSessionAppends(t *testing.T) {
	session := methods(reflect.TypeFor[*Session]())
	want := slices.Sorted(slices.Values(append(slices.Clone(session), "Append", "Create")))
	if got := methods(reflect.TypeFor[*AppendSession]()); !slices.Equal(got, want) {
		t.Errorf("AppendSession methods = %v, want %v", got, want)
	}
	if slices.Contains(methods(reflect.TypeFor[*WriteSession]()), "Append") {
		t.Error("WriteSession has Append")
	}
}
