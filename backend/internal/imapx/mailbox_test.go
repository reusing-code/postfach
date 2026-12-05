package imapx

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

func connect(t *testing.T, srv *imapfake.Server) *Session {
	t.Helper()
	s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, SecurityTLS))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func collect(bodies map[uint32]string) StageFunc {
	return func(body io.Reader) (func(uint32) error, error) {
		b, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		return func(uid uint32) error { bodies[uid] = string(b); return nil }, nil
	}
}

func TestMailboxReadOnlyFlow(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("Entwürfe", 42)
	date := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range 5 {
		srv.Append("Entwürfe", []byte("Subject: "+strings.Repeat("x", i+1)+"\r\n\r\nbody\r\n"), date)
	}
	s := connect(t, srv)

	st, err := s.Examine("Entwürfe")
	if err != nil || st.UIDValidity != 42 || st.UIDNext != 6 || st.Messages != 5 {
		t.Fatalf("Examine = %+v, %v", st, err)
	}
	if uids, err := s.UIDsAbove(2); err != nil || !slices.Equal(uids, []uint32{3, 4, 5}) {
		t.Errorf("UIDsAbove(2) = %v, %v", uids, err)
	}
	if uids, err := s.UIDsAbove(5); err != nil || len(uids) != 0 {
		t.Errorf("UIDsAbove(5) = %v, %v, want none although n:* returns 5", uids, err)
	}
	meta, err := s.Meta([]uint32{1, 2, 99})
	if err != nil || len(meta) != 2 || meta[0].Size != int64(len("Subject: x\r\n\r\nbody\r\n")) || !meta[0].InternalDate.Equal(date) {
		t.Errorf("Meta = %+v, %v", meta, err)
	}
	bodies := map[uint32]string{}
	if err := s.FetchBodies([]uint32{1, 3}, collect(bodies)); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || !strings.HasPrefix(bodies[3], "Subject: xxx") {
		t.Errorf("bodies = %v", bodies)
	}

	cmds := srv.Commands()
	if slices.Contains(cmds, "SELECT") || !slices.Contains(cmds, "EXAMINE") {
		t.Errorf("commands = %v", cmds)
	}
	wire := srv.Wire()
	if !strings.Contains(wire, "BODY.PEEK[]") || !strings.Contains(wire, "EXAMINE \"Entw&APw-rfe\"") {
		t.Errorf("wire lacks EXAMINE with UTF-7 name or BODY.PEEK[]")
	}
	for uid := range uint32(5) {
		if flags := srv.Flags("Entwürfe", uid+1); len(flags) != 0 {
			t.Errorf("flags of %d = %v", uid+1, flags)
		}
	}
}

func TestExamineMissingFolder(t *testing.T) {
	srv := imapfake.New(t)
	s := connect(t, srv)
	_, err := s.Examine("gone")
	if Code(err) != CodeFolderMissing || IsConnError(err) {
		t.Errorf("err = %v (%s)", err, Code(err))
	}
	if _, err := s.Examine("INBOX"); err != nil {
		t.Errorf("session unusable after a missing folder: %v", err)
	}
}

func TestFetchBodiesRefusedAndDropped(t *testing.T) {
	srv := imapfake.New(t)
	for range 4 {
		srv.Append("INBOX", []byte("m"), time.Now())
	}
	srv.RefuseUID("INBOX", 3)
	s := connect(t, srv)
	s.Examine("INBOX")

	bodies := map[uint32]string{}
	err := s.FetchBodies([]uint32{1, 2, 3, 4}, collect(bodies))
	var ce *CommandError
	if !errors.As(err, &ce) || !slices.Equal(ce.Delivered, []uint32{1, 2}) || IsConnError(err) {
		t.Fatalf("err = %v", err)
	}
	if err := s.FetchBodies([]uint32{4}, collect(bodies)); err != nil || bodies[4] != "m" {
		t.Errorf("after a refusal: %v %v", err, bodies)
	}

	srv.DropAfterBodies(1)
	err = s.FetchBodies([]uint32{1, 2}, collect(map[uint32]string{}))
	if err == nil || !IsConnError(err) {
		t.Errorf("drop: err = %v", err)
	}
}

func TestFetchBodiesStopsOnStageError(t *testing.T) {
	srv := imapfake.New(t)
	for range 3 {
		srv.Append("INBOX", []byte("m"), time.Now())
	}
	s := connect(t, srv)
	s.Examine("INBOX")
	boom := errors.New("disk full")
	calls := 0
	err := s.FetchBodies([]uint32{1, 2, 3}, func(body io.Reader) (func(uint32) error, error) {
		calls++
		return nil, boom
	})
	if !errors.Is(err, boom) || calls != 1 {
		t.Errorf("err = %v, calls = %d", err, calls)
	}
}
