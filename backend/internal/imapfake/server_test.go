package imapfake

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func dial(t *testing.T, s *Server) *imapclient.Client {
	t.Helper()
	host, port := s.Addr()
	c, err := imapclient.DialTLS(host+":"+strconv.Itoa(port), &imapclient.Options{TLSConfig: &tls.Config{RootCAs: s.RootCAs(), ServerName: host}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.Login(DefaultUser, DefaultPassword).Wait(); err != nil {
		t.Fatal(err)
	}
	return c
}

func fetchBodies(c *imapclient.Client, uids ...imap.UID) ([][]byte, error) {
	bs := &imap.FetchItemBodySection{Peek: true}
	msgs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{bs}}).Collect()
	var out [][]byte
	for _, m := range msgs {
		out = append(out, m.FindBodySection(bs))
	}
	return out, err
}

func TestReadOnlyFlowAndRecording(t *testing.T) {
	s := New(t)
	s.AddFolder("archive", 7)
	uid := s.Append("archive", []byte("Subject: a\r\n\r\nhello\r\n"), time.Now())
	c := dial(t, s)

	data, err := c.Select("archive", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || data.UIDValidity != 7 || data.NumMessages != 1 {
		t.Fatalf("examine = %+v, %v", data, err)
	}
	bodies, err := fetchBodies(c, imap.UID(uid))
	if err != nil || len(bodies) != 1 || string(bodies[0]) != "Subject: a\r\n\r\nhello\r\n" {
		t.Fatalf("bodies = %q, %v", bodies, err)
	}
	if err := c.Store(imap.UIDSetNum(imap.UID(uid)), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err == nil {
		t.Error("STORE was accepted")
	}
	if _, err := c.Copy(imap.UIDSetNum(imap.UID(uid)), "INBOX").Wait(); err == nil {
		t.Error("COPY was accepted")
	}

	want := []string{"LOGIN", "EXAMINE", "UID FETCH", "UID STORE", "UID COPY"}
	if got := s.Commands(); !slices.Equal(got, want) {
		t.Errorf("commands = %v, want %v", got, want)
	}
	if s.BodyFetches() != 1 {
		t.Errorf("body fetches = %d", s.BodyFetches())
	}
	if flags := s.Flags("archive", uid); len(flags) != 0 {
		t.Errorf("flags after a peek = %v", flags)
	}

	if _, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{{}}}).Collect(); err != nil {
		t.Fatal(err)
	}
	if flags := s.Flags("archive", uid); !slices.Equal(flags, []imap.Flag{imap.FlagSeen}) {
		t.Errorf("flags after a non-peek fetch = %v", flags)
	}
}

func TestUIDSearchStarReturnsHighest(t *testing.T) {
	s := New(t)
	for range 5 {
		s.Append("INBOX", []byte("x"), time.Now())
	}
	c := dial(t, s)
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	data, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{{{Start: 6, Stop: 0}}}}, nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := data.AllUIDs(); !slices.Equal(got, []imap.UID{5}) {
		t.Errorf("UID SEARCH 6:* = %v, want [5] like a real server", got)
	}
	data, _ = c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{{{Start: 3, Stop: 0}}}}, nil).Wait()
	if got := data.AllUIDs(); !slices.Equal(got, []imap.UID{3, 4, 5}) {
		t.Errorf("UID SEARCH 3:* = %v", got)
	}
}

func TestDropAfterBodies(t *testing.T) {
	s := New(t)
	var uids []imap.UID
	for i := range 4 {
		uids = append(uids, imap.UID(s.Append("INBOX", []byte("m"+strconv.Itoa(i)), time.Now())))
	}
	s.DropAfterBodies(2)
	c := dial(t, s)
	c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	bodies, err := fetchBodies(c, uids...)
	if err == nil {
		t.Fatal("fetch survived the drop")
	}
	if len(bodies) > 2 {
		t.Errorf("got %d bodies after dropping at 2", len(bodies))
	}
	if s.BodyFetches() != 2 {
		t.Errorf("body fetches = %d", s.BodyFetches())
	}
}

func TestRefuseUID(t *testing.T) {
	s := New(t)
	a := s.Append("INBOX", []byte("a"), time.Now())
	b := s.Append("INBOX", []byte("b"), time.Now())
	s.Append("INBOX", []byte("c"), time.Now())
	s.RefuseUID("INBOX", b)
	c := dial(t, s)
	c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()

	bodies, err := fetchBodies(c, 1, 2, 3)
	if _, ok := err.(*imap.Error); !ok {
		t.Fatalf("err = %v, want a NO response", err)
	}
	if len(bodies) != 1 || string(bodies[0]) != "a" {
		t.Errorf("bodies before the refusal = %q", bodies)
	}
	if got, err := fetchBodies(c, imap.UID(a)); err != nil || len(got) != 1 {
		t.Errorf("fetching the good UID alone = %q, %v", got, err)
	}
}

func TestGeneratedAndUIDValidity(t *testing.T) {
	s := New(t)
	s.AddFolder("big", 1)
	payload := bytes.Repeat([]byte("x"), 3<<20)
	uid := s.AppendGenerated("big", int64(len(payload)), func(w io.Writer) error {
		_, err := w.Write(payload)
		return err
	})
	s.Append("big", []byte("small"), time.Now())
	s.Remove("big", uid)
	s.AppendGenerated("big", int64(len(payload)), func(w io.Writer) error {
		_, err := w.Write(payload)
		return err
	})
	s.SetUIDValidity("big", 9)

	c := dial(t, s)
	data, err := c.Select("big", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || data.UIDValidity != 9 || data.UIDNext != 3 {
		t.Fatalf("select = %+v, %v", data, err)
	}
	bodies, err := fetchBodies(c, 1, 2)
	if err != nil || len(bodies) != 2 || string(bodies[0]) != "small" || len(bodies[1]) != len(payload) {
		t.Fatalf("bodies = %d, %v", len(bodies), err)
	}
}

func TestLoginFailure(t *testing.T) {
	s := New(t)
	host, port := s.Addr()
	c, err := imapclient.DialTLS(host+":"+strconv.Itoa(port), &imapclient.Options{TLSConfig: &tls.Config{RootCAs: s.RootCAs(), ServerName: host}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	err = c.Login("someone", "wrong").Wait()
	e, ok := err.(*imap.Error)
	if !ok || e.Code != imap.ResponseCodeAuthenticationFailed {
		t.Fatalf("err = %v", err)
	}
}

func selectRW(t *testing.T, c *imapclient.Client, name string) {
	t.Helper()
	if _, err := c.Select(name, nil).Wait(); err != nil {
		t.Fatal(err)
	}
}

func addDeleted(t *testing.T, c *imapclient.Client, uids ...imap.UID) {
	t.Helper()
	cmd := c.Store(imap.UIDSetNum(uids...), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil)
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
}

func seeded(t *testing.T, opts ...Option) (*Server, []uint32) {
	t.Helper()
	s := New(t, opts...)
	s.AddFolder("dest", 5)
	var uids []uint32
	for _, b := range []string{"a", "b", "c", "d"} {
		uids = append(uids, s.Append("INBOX", []byte("Subject: "+b+"\r\n\r\n"+b), time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)))
	}
	return s, uids
}

func TestCopyAndMoveSemantics(t *testing.T) {
	s, uids := seeded(t)
	s.SetFlag("INBOX", uids[0], imap.FlagFlagged)
	c := dial(t, s)
	selectRW(t, c, "INBOX")

	data, err := c.Copy(imap.UIDSetNum(imap.UID(uids[0]), 99), "dest").Wait()
	if err != nil || data.UIDValidity != 5 || data.SourceUIDs.String() != "1" || data.DestUIDs.String() != "1" {
		t.Fatalf("copy = %+v, %v", data, err)
	}
	if got := s.UIDs("INBOX"); len(got) != 4 {
		t.Errorf("copy removed the original: %v", got)
	}
	if got := s.Flags("dest", 1); !slices.Equal(got, []imap.Flag{imap.FlagFlagged}) {
		t.Errorf("copy flags = %v", got)
	}

	mv, err := c.Move(imap.UIDSetNum(imap.UID(uids[1]), imap.UID(uids[2])), "dest").Wait()
	if err != nil || mv.UIDValidity != 5 || mv.SourceUIDs.String() != "2:3" || mv.DestUIDs.String() != "2:3" {
		t.Fatalf("move = %+v, %v", mv, err)
	}
	if got := s.UIDs("INBOX"); !slices.Equal(got, []uint32{1, 4}) {
		t.Errorf("inbox after move = %v", got)
	}
	if string(s.Body("dest", 2)) != "Subject: b\r\n\r\nb" {
		t.Errorf("moved body = %q", s.Body("dest", 2))
	}

	if _, err := c.Copy(imap.UIDSetNum(1), "missing").Wait(); err == nil || !strings.Contains(err.Error(), "TRYCREATE") {
		t.Errorf("copy to a missing folder = %v", err)
	}
	s.RefuseCopyTo("dest")
	if _, err := c.Copy(imap.UIDSetNum(1), "dest").Wait(); err == nil {
		t.Error("RefuseCopyTo ignored")
	}
	if _, err := c.Move(imap.UIDSetNum(1), "dest").Wait(); err == nil || !slices.Equal(s.UIDs("INBOX"), []uint32{1, 4}) {
		t.Errorf("refused move: %v", err)
	}
}

func TestStoreAndExpunge(t *testing.T) {
	s, uids := seeded(t)
	s.SetFlag("INBOX", uids[0], imap.FlagDeleted) // someone else's
	c := dial(t, s)
	selectRW(t, c, "INBOX")

	msgs, err := c.Store(imap.UIDSetNum(imap.UID(uids[1])), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Collect()
	if err != nil || len(msgs) != 1 || !slices.Contains(msgs[0].Flags, imap.FlagDeleted) {
		t.Fatalf("loud store = %+v, %v", msgs, err)
	}
	addDeleted(t, c, imap.UID(uids[2]))
	if got := s.Flags("INBOX", uids[2]); !slices.Equal(got, []imap.Flag{imap.FlagDeleted}) {
		t.Errorf("silent store flags = %v", got)
	}

	if _, err := c.UIDExpunge(imap.UIDSetNum(imap.UID(uids[1]), imap.UID(uids[3]))).Collect(); err != nil {
		t.Fatal(err)
	}
	if got := s.UIDs("INBOX"); !slices.Equal(got, []uint32{1, 3, 4}) {
		t.Errorf("UID EXPUNGE removed %v left; the pre-flagged and the other flagged mail must stay", got)
	}

	seqs, err := c.Expunge().Collect()
	if err != nil || !slices.Equal(seqs, []uint32{1, 1}) {
		t.Errorf("EXPUNGE reported %v, %v", seqs, err)
	}
	if got := s.UIDs("INBOX"); !slices.Equal(got, []uint32{4}) {
		t.Errorf("after EXPUNGE = %v", got)
	}

	if err := c.Store(imap.UIDSetNum(4), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagFlagged}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Store(imap.UIDSetNum(4), &imap.StoreFlags{Op: imap.StoreFlagsDel, Silent: true, Flags: []imap.Flag{imap.FlagFlagged}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if got := s.Flags("INBOX", 4); len(got) != 0 {
		t.Errorf("-FLAGS left %v", got)
	}
}

// rawSession drives the server with literal command lines, for commands the
// client library would not send in a mode that lacks the capability.
type rawSession struct {
	t  *testing.T
	c  net.Conn
	r  *bufio.Reader
	id int
}

func rawDial(t *testing.T, s *Server) *rawSession {
	t.Helper()
	host, port := s.Addr()
	conn, err := tls.Dial("tcp", host+":"+strconv.Itoa(port), &tls.Config{RootCAs: s.RootCAs(), ServerName: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r := &rawSession{t: t, c: conn, r: bufio.NewReader(conn)}
	if _, err := r.r.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	r.do("LOGIN " + DefaultUser + " " + DefaultPassword)
	return r
}

// do sends a command and returns its tagged status line.
func (r *rawSession) do(cmd string) string {
	r.t.Helper()
	r.id++
	tag := "t" + strconv.Itoa(r.id)
	if _, err := io.WriteString(r.c, tag+" "+cmd+"\r\n"); err != nil {
		r.t.Fatal(err)
	}
	for {
		line, err := r.r.ReadString('\n')
		if err != nil {
			r.t.Fatal(err)
		}
		if strings.HasPrefix(line, tag+" ") {
			return strings.TrimSpace(line[len(tag)+1:])
		}
	}
}

func TestModesWithoutMoveAndUIDPlus(t *testing.T) {
	s, uids := seeded(t, WithoutMove(), WithoutUIDPlus())
	c := dial(t, s)
	selectRW(t, c, "INBOX")
	caps := c.Caps()
	if caps.Has(imap.CapMove) || caps.Has(imap.CapUIDPlus) {
		t.Errorf("caps = %v", caps)
	}
	data, err := c.Copy(imap.UIDSetNum(imap.UID(uids[0])), "dest").Wait()
	if err != nil || data != nil && len(data.DestUIDs) > 0 {
		t.Errorf("copy without UIDPLUS = %+v, %v", data, err)
	}
	if len(s.UIDs("dest")) != 1 || len(s.UIDs("INBOX")) != 4 {
		t.Errorf("dest %v inbox %v", s.UIDs("dest"), s.UIDs("INBOX"))
	}

	raw := rawDial(t, s)
	raw.do("SELECT INBOX")
	raw.do("UID STORE 1 +FLAGS.SILENT (\\Deleted)")
	if got := raw.do("UID MOVE 2 dest"); !strings.HasPrefix(got, "NO") {
		t.Errorf("MOVE without the capability: %s", got)
	}
	if got := raw.do("UID EXPUNGE 1"); !strings.HasPrefix(got, "NO") {
		t.Errorf("UID EXPUNGE without UIDPLUS: %s", got)
	}
	if len(s.UIDs("INBOX")) != 4 || len(s.UIDs("dest")) != 1 {
		t.Errorf("refused commands changed mail: inbox %v dest %v", s.UIDs("INBOX"), s.UIDs("dest"))
	}
	if !slices.Contains(s.Commands(), "UID EXPUNGE") || !slices.Contains(s.Commands(), "UID MOVE") {
		t.Errorf("refused commands not recorded: %v", s.Commands())
	}

	both := New(t)
	c2 := dial(t, both)
	if !c2.Caps().Has(imap.CapMove) || !c2.Caps().Has(imap.CapUIDPlus) {
		t.Errorf("default caps = %v", c2.Caps())
	}
}

func TestExamineRefusesEveryWrite(t *testing.T) {
	s, uids := seeded(t)
	c := dial(t, s)
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	set := imap.UIDSetNum(imap.UID(uids[0]))
	deleted := &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}}
	for name, err := range map[string]error{
		"store":  c.Store(set, deleted, nil).Close(),
		"copy":   func() error { _, err := c.Copy(set, "dest").Wait(); return err }(),
		"move":   func() error { _, err := c.Move(set, "dest").Wait(); return err }(),
		"expung": func() error { _, err := c.UIDExpunge(set).Collect(); return err }(),
	} {
		var ie *imap.Error
		if !errors.As(err, &ie) || ie.Code != "READ-ONLY" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(s.UIDs("INBOX")) != 4 || len(s.UIDs("dest")) != 0 || len(s.Flags("INBOX", uids[0])) != 0 {
		t.Error("a write got through EXAMINE")
	}
}

func TestCreateAndRefusedCommands(t *testing.T) {
	s := New(t)
	c := dial(t, s)
	if err := c.Create("new", nil).Wait(); err != nil || !s.HasFolder("new") {
		t.Fatalf("create = %v", err)
	}
	var ie *imap.Error
	if err := c.Create("new", nil).Wait(); !errors.As(err, &ie) || ie.Code != imap.ResponseCodeAlreadyExists {
		t.Errorf("create existing = %v", err)
	}
	s.RefuseCreate("nope")
	if err := c.Create("nope", nil).Wait(); err == nil || s.HasFolder("nope") {
		t.Errorf("refused create = %v", err)
	}
	for _, err := range []error{c.Delete("new").Wait(), c.Rename("new", "x", nil).Wait(), c.Subscribe("new").Wait()} {
		if err == nil {
			t.Error("a refused command was accepted")
		}
	}
	if !s.HasFolder("new") || s.HasFolder("x") {
		t.Error("DELETE or RENAME took effect")
	}
	calls := s.Calls()
	if len(calls) < 5 || calls[1].Verb != "CREATE" || calls[1].Dest != "new" {
		t.Errorf("calls = %+v", calls)
	}
}

func appendMsg(c *imapclient.Client, folder string, raw []byte, opts *imap.AppendOptions) (*imap.AppendData, error) {
	cmd := c.Append(folder, int64(len(raw)), opts)
	if _, err := cmd.Write(raw); err != nil {
		return nil, err
	}
	if err := cmd.Close(); err != nil {
		return nil, err
	}
	return cmd.Wait()
}

func TestAppend(t *testing.T) {
	s := New(t)
	s.AddFolder("Paperless", 9)
	c := dial(t, s)
	date := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	raw := []byte("Subject: a\r\n\r\nbody\r\n")
	data, err := appendMsg(c, "Paperless", raw, &imap.AppendOptions{Time: date})
	if err != nil || data.UID != 1 || data.UIDValidity != 9 {
		t.Fatalf("append = %+v, %v", data, err)
	}
	if !bytes.Equal(s.Body("Paperless", 1), raw) || !s.InternalDate("Paperless", 1).Equal(date) || len(s.Flags("Paperless", 1)) != 0 {
		t.Errorf("stored %q at %v with %v", s.Body("Paperless", 1), s.InternalDate("Paperless", 1), s.Flags("Paperless", 1))
	}
	if _, err := appendMsg(c, "Paperless", raw, &imap.AppendOptions{Flags: []imap.Flag{imap.FlagSeen}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Flags("Paperless", 2), []imap.Flag{imap.FlagSeen}) {
		t.Errorf("flags = %v", s.Flags("Paperless", 2))
	}

	var ie *imap.Error
	if _, err := appendMsg(c, "missing", raw, nil); !errors.As(err, &ie) || ie.Code != imap.ResponseCodeTryCreate {
		t.Errorf("append to a missing folder = %v", err)
	}
	s.RefuseAppend("Paperless")
	if _, err := appendMsg(c, "Paperless", raw, nil); err == nil || len(s.UIDs("Paperless")) != 2 {
		t.Errorf("refused append = %v, uids %v", err, s.UIDs("Paperless"))
	}

	calls := s.Calls()
	first := calls[1]
	if first.Verb != "APPEND" || first.Dest != "Paperless" || first.Size != int64(len(raw)) || !first.Date.Equal(date) || len(first.Flags) != 0 {
		t.Errorf("first append call = %+v", first)
	}
	if !slices.Equal(calls[2].Flags, []imap.Flag{imap.FlagSeen}) {
		t.Errorf("second append call = %+v", calls[2])
	}
	for i := 1; i < len(calls); i++ {
		if calls[i].Seq <= calls[i-1].Seq {
			t.Errorf("calls out of sequence: %+v", calls)
		}
	}
}

func TestCallSeqOrdersAcrossServers(t *testing.T) {
	a, b := New(t), New(t)
	dial(t, a)
	dial(t, b)
	if a.Calls()[0].Seq >= b.Calls()[0].Seq {
		t.Errorf("seq %d (first server) >= %d (second)", a.Calls()[0].Seq, b.Calls()[0].Seq)
	}
}

func TestEnvelopeBodyStructureAndPartialFetch(t *testing.T) {
	s := New(t)
	raw := "From: =?UTF-8?Q?J=C3=BCrgen?= <j@example.com>\r\nSubject: =?UTF-8?Q?Gr=C3=BC=C3=9Fe?=\r\nDate: Wed, 31 Dec 2025 23:30:00 -0500\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n0123456789abcdef\r\n" +
		"--B\r\nContent-Type: application/pdf; name=\"a.pdf\"\r\nContent-Disposition: attachment; filename=\"a.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\nQUJD\r\n--B--\r\n"
	uid := s.Append("INBOX", []byte(raw), time.Now())
	c := dial(t, s)
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	part := &imap.FetchItemBodySection{Part: []int{1}, Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: 6}}
	msgs, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{
		UID: true, Flags: true, Envelope: true, BodyStructure: &imap.FetchItemBodyStructure{}, BodySection: []*imap.FetchItemBodySection{part},
	}).Collect()
	if err != nil || len(msgs) != 1 {
		t.Fatal(msgs, err)
	}
	m := msgs[0]
	if m.Envelope == nil || m.Envelope.Subject != "Grüße" || m.Envelope.From[0].Name != "Jürgen" || m.Envelope.Date.UTC().Year() != 2026 {
		t.Errorf("envelope = %+v", m.Envelope)
	}
	mp, ok := m.BodyStructure.(*imap.BodyStructureMultiPart)
	if !ok || len(mp.Children) != 2 || mp.Children[1].(*imap.BodyStructureSinglePart).Filename() != "a.pdf" {
		t.Errorf("body structure = %#v", m.BodyStructure)
	}
	if got := string(m.FindBodySection(part)); got != "012345" {
		t.Errorf("partial = %q", got)
	}
	if s.BodyFetches() != 0 || len(s.Flags("INBOX", uid)) != 0 {
		t.Errorf("body fetches %d flags %v", s.BodyFetches(), s.Flags("INBOX", uid))
	}
}

func TestDropOnCommand(t *testing.T) {
	s, uids := seeded(t)
	c := dial(t, s)
	selectRW(t, c, "INBOX")
	s.DropOnCommand("UID COPY")
	if _, err := c.Copy(imap.UIDSetNum(imap.UID(uids[0])), "dest").Wait(); err == nil {
		t.Fatal("copy survived the drop")
	}
	if len(s.UIDs("dest")) != 0 {
		t.Error("the dropped command was executed")
	}
	c2 := dial(t, s)
	selectRW(t, c2, "INBOX")
	if _, err := c2.Copy(imap.UIDSetNum(imap.UID(uids[0])), "dest").Wait(); err != nil {
		t.Errorf("drop was not one-shot: %v", err)
	}
	last := s.Calls()[len(s.Calls())-1]
	if last.Verb != "UID COPY" || last.Dest != "dest" || !slices.Equal(last.UIDs, []uint32{uids[0]}) || last.Folder != "INBOX" {
		t.Errorf("call = %+v", last)
	}
}

// The triage tests rely on the fake turning a CLOSE-like command into a
// recorded plain EXPUNGE (go-imap's server does that for UnselectAndExpunge
// on a read-write session), so a CLOSE after \Deleted shows up as a forbidden
// command. These two tests pin that assumption against a library upgrade.
func TestUnselectAndExpungeIsRecordedAsPlainExpunge(t *testing.T) {
	s, uids := seeded(t)
	s.SetFlag("INBOX", uids[0], imap.FlagDeleted)
	c := dial(t, s)
	selectRW(t, c, "INBOX")
	if err := c.UnselectAndExpunge().Wait(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Commands(), "EXPUNGE") {
		t.Errorf("commands = %v, want a recorded EXPUNGE", s.Commands())
	}
	if got := s.UIDs("INBOX"); !slices.Equal(got, []uint32{2, 3, 4}) {
		t.Errorf("inbox = %v, the \\Deleted mail must be gone", got)
	}
}

func TestUnselectAndExpungeOnExamineRemovesNothing(t *testing.T) {
	s, uids := seeded(t)
	s.SetFlag("INBOX", uids[0], imap.FlagDeleted)
	c := dial(t, s)
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := c.UnselectAndExpunge().Wait(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Commands(), "EXPUNGE") || len(s.UIDs("INBOX")) != 4 {
		t.Errorf("commands %v inbox %v", s.Commands(), s.UIDs("INBOX"))
	}
}
