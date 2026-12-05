package imapfake

import (
	"bytes"
	"crypto/tls"
	"io"
	"slices"
	"strconv"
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
