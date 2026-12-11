package imapx

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

const (
	plainMail = "From: =?UTF-8?Q?J=C3=BCrgen?= <Jue@Example.com>\r\nTo: canary-to@example.com\r\nSubject: =?UTF-8?Q?Gr=C3=BC=C3=9Fe?=\r\n" +
		"Date: Wed, 31 Dec 2025 23:30:00 -0500\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHallo =FCberall 0123456789\r\n"
	alternativeInMixed = "From: a@example.com\r\nSubject: alt\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
		"--M\r\nContent-Type: multipart/alternative; boundary=A\r\n\r\n" +
		"--A\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nplain text body\r\n" +
		"--A\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>html body</p>\r\n--A--\r\n" +
		"--M\r\nContent-Type: application/pdf; name=\"report.PDF\"\r\nContent-Disposition: attachment; filename=\"report.PDF\"\r\nContent-Transfer-Encoding: base64\r\n\r\nQUJD\r\n" +
		"--M\r\nContent-Type: image/png\r\nContent-Disposition: inline\r\nContent-ID: <x>\r\nContent-Transfer-Encoding: base64\r\n\r\nQUJD\r\n--M--\r\n"
	htmlOnly = "From: h@example.com\r\nSubject: html\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<b>only html</b>\r\n"
	nested   = "From: n@example.com\r\nSubject: nested\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
		"--M\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment; filename=\"fwd.eml\"\r\n\r\n" +
		"From: inner@example.com\r\nSubject: inner\r\nContent-Type: multipart/mixed; boundary=I\r\n\r\n--I\r\nContent-Type: text/plain\r\n\r\ninner text\r\n--I\r\nContent-Type: application/zip; name=\"inner.zip\"\r\n\r\nzz\r\n--I--\r\n" +
		"--M--\r\n"
)

func inboxServer(t *testing.T, opts ...imapfake.Option) (*imapfake.Server, *Session) {
	t.Helper()
	srv := imapfake.New(t, opts...)
	date := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	for _, raw := range []string{plainMail, alternativeInMixed, htmlOnly, nested} {
		srv.Append("INBOX", []byte(raw), date)
	}
	s := connect(t, srv)
	if _, err := s.Examine("INBOX"); err != nil {
		t.Fatal(err)
	}
	return srv, s
}

func TestInboxMeta(t *testing.T) {
	srv, s := inboxServer(t)
	srv.SetFlag("INBOX", 3, `\Deleted`)
	msgs, err := s.InboxMeta([]uint32{1, 2, 3, 4, 99})
	if err != nil || len(msgs) != 4 {
		t.Fatalf("InboxMeta = %+v, %v", msgs, err)
	}
	m := msgs[0]
	if m.UID != 1 || m.From.Name != "Jürgen" || m.From.Address != "jue@example.com" || m.Subject != "Grüße" ||
		m.Date.UTC().Year() != 2026 || m.InternalDate.Year() != 2025 || m.Deleted || len(m.Attachments) != 0 {
		t.Errorf("plain = %+v", m)
	}
	if !slices.Equal(m.Text.Path, []int{1}) || m.Text.Encoding != "quoted-printable" || !strings.EqualFold(m.Text.Charset, "iso-8859-1") || m.Text.HTML {
		t.Errorf("plain text part = %+v", m.Text)
	}

	alt := msgs[1]
	if !slices.Equal(alt.Text.Path, []int{1, 1}) || alt.Text.HTML {
		t.Errorf("alternative text part = %+v", alt.Text)
	}
	if len(alt.Attachments) != 1 || alt.Attachments[0] != (AttachmentInfo{Name: "report.PDF", ContentType: "application/pdf"}) {
		t.Errorf("alternative attachments = %+v (an inline image with a Content-ID is not one)", alt.Attachments)
	}

	h := msgs[2]
	if !slices.Equal(h.Text.Path, []int{1}) || !h.Text.HTML || !h.Deleted {
		t.Errorf("html only = %+v", h)
	}

	n := msgs[3]
	if len(n.Text.Path) != 0 || len(n.Attachments) != 0 {
		t.Errorf("nested message/rfc822 must be ignored: %+v", n)
	}
	if msgs, err := s.InboxMeta(nil); err != nil || len(msgs) != 0 {
		t.Errorf("InboxMeta(nil) = %v, %v", msgs, err)
	}
}

func TestInboxMetaChunks(t *testing.T) {
	srv := imapfake.New(t)
	var uids []uint32
	for range 120 {
		uids = append(uids, srv.Append("INBOX", []byte(htmlOnly), time.Now()))
	}
	s := connect(t, srv)
	s.Examine("INBOX")
	msgs, err := s.InboxMeta(uids)
	if err != nil || len(msgs) != 120 {
		t.Fatalf("got %d, %v", len(msgs), err)
	}
	fetches := 0
	for _, c := range srv.Calls() {
		if c.Verb == "UID FETCH" {
			fetches++
		}
	}
	if fetches != 3 {
		t.Errorf("FETCH commands = %d, want 3 chunks of at most 50", fetches)
	}
}

func TestFetchExcerptsGroupsAndCuts(t *testing.T) {
	srv, s := inboxServer(t)
	for range 3 {
		srv.Append("INBOX", []byte(plainMail), time.Now())
	}
	msgs, err := s.InboxMeta([]uint32{1, 2, 3, 4, 5, 6, 7})
	if err != nil {
		t.Fatal(err)
	}
	before := len(srv.Calls())
	got, err := s.FetchExcerpts(msgs, 10, 8)
	if err != nil {
		t.Fatal(err)
	}
	if string(got[1]) != "Hallo =FCb" || string(got[5]) != "Hallo =FCb" {
		t.Errorf("plain cut at 10 bytes: %q, %q", got[1], got[5])
	}
	if string(got[2]) != "plain te" && string(got[2]) != "plain text" {
		t.Errorf("alternative excerpt = %q", got[2])
	}
	if len(got[2]) != 10 || string(got[3]) != "<b>only " || len(got[4]) != 0 {
		t.Errorf("excerpts = %q %q %q", got[2], got[3], got[4])
	}
	fetches := 0
	for _, c := range srv.Calls()[before:] {
		if c.Verb != "UID FETCH" {
			t.Errorf("unexpected command %+v", c)
		}
		fetches++
	}
	// part 1 plain (uids 1,5,6,7), part 1.1 plain (2), part 1 html (3): three groups.
	if fetches != 3 {
		t.Errorf("FETCH commands = %d, want 3 groups", fetches)
	}
	if n := strings.Count(srv.Wire(), "BODY.PEEK[1]<0.10>"); n != 1 {
		t.Errorf("wire has %d fetches of part 1 <0.10>", n)
	}
}

func TestInboxReadsAreReadOnly(t *testing.T) {
	srv, s := inboxServer(t)
	msgs, err := s.InboxMeta([]uint32{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FetchExcerpts(msgs, 100, 100); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasFolder("INBOX"); err != nil || !ok {
		t.Errorf("HasFolder(INBOX) = %v, %v", ok, err)
	}
	if ok, err := s.HasFolder("nope"); err != nil || ok {
		t.Errorf("HasFolder(nope) = %v, %v", ok, err)
	}
	s.Caps()
	for _, c := range srv.Calls() {
		switch c.Verb {
		case "LOGIN", "EXAMINE", "UID FETCH", "LIST":
		default:
			t.Errorf("unexpected command %+v", c)
		}
	}
	for uid := uint32(1); uid <= 4; uid++ {
		if f := srv.Flags("INBOX", uid); len(f) != 0 {
			t.Errorf("uid %d flags %v", uid, f)
		}
	}
	if srv.BodyFetches() != 0 {
		t.Errorf("body fetches = %d", srv.BodyFetches())
	}
}

func TestCapsInTheThreeModes(t *testing.T) {
	for name, tc := range map[string]struct {
		opts []imapfake.Option
		want Caps
	}{
		"both":      {nil, Caps{Move: true, UIDPlus: true}},
		"uidplus":   {[]imapfake.Option{imapfake.WithoutMove()}, Caps{UIDPlus: true}},
		"neither":   {[]imapfake.Option{imapfake.WithoutMove(), imapfake.WithoutUIDPlus()}, Caps{}},
		"move only": {[]imapfake.Option{imapfake.WithoutUIDPlus()}, Caps{Move: true}},
		"gmail":     {[]imapfake.Option{imapfake.WithCapability(CapGmail)}, Caps{Move: true, UIDPlus: true, Gmail: true}},
	} {
		if got := connect(t, imapfake.New(t, tc.opts...)).Caps(); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestCovers(t *testing.T) {
	sel := []Selection{{Name: "INBOX"}, {Name: "Mail", IncludeSubfolders: true}, {Name: "Plain"}}
	for _, tc := range []struct {
		name, delim string
		want        bool
	}{
		{"INBOX", "/", true},
		{"inbox", "/", true},
		{"Mail", "/", true},
		{"Mail/Trash", "/", true},
		{"Mail/a/b", "/", true},
		{"Mail.Trash", ".", true},
		{"Mail.Trash", "/", false},
		{"MailX", "/", false},
		{"Plain", "/", true},
		{"Plain/Trash", "/", false},
		{"Trash", "/", false},
		{"Mail/Trash", "", false},
	} {
		if got := Covers(sel, tc.name, tc.delim); got != tc.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", tc.name, tc.delim, got, tc.want)
		}
	}
}

func TestSessionHasNoWriteMethods(t *testing.T) {
	allowed := []string{"Caps", "Close", "Examine", "FetchBodies", "FetchExcerpts", "Folders", "HasFolder", "InboxMeta", "Meta", "UIDsAbove"}
	var got []string
	typ := reflect.TypeFor[*Session]()
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, allowed) {
		t.Errorf("Session methods = %v, want exactly %v; a new method needs a conscious decision (writes belong on WriteSession)", got, allowed)
	}
}
