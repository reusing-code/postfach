package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

// TestUnparseableMessagesAreStoredRaw: whatever bytes the server delivers are
// archived as they are, and one bad message never aborts the folder.
func TestUnparseableMessagesAreStoredRaw(t *testing.T) {
	bodies := [][]byte{
		[]byte("\x00\xff\xfe binary garbage without headers"),
		[]byte("not a header line\r\n\r\nbody"),
		[]byte("Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nunterminated"),
		[]byte("Subject: =?utf-8?B?!!!?=\r\nFrom: <<<@@@>>>\r\nDate: 99 Foo 99999\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!\r\n"),
		[]byte("Subject: " + strings.Repeat("A", 300_000) + "\r\n\r\nhuge header"),
		[]byte("Content-Type: message/rfc822\r\n\r\n" + strings.Repeat("Content-Type: message/rfc822\r\n\r\n", 100) + "deep"),
		mail("good"),
	}
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for _, b := range bodies {
		srv.Append("archive", b, time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Counters.Stored != int64(len(bodies)) || r.Counters.Failed != 0 {
		t.Errorf("counters = %+v, want %d stored", r.Counters, len(bodies))
	}
	if n := e.count("SELECT count(*) FROM messages"); n != len(bodies) {
		t.Errorf("%d rows, want %d", n, len(bodies))
	}
	if n := e.count("SELECT count(*) FROM messages_fts"); n != len(bodies) {
		t.Errorf("%d index rows, want %d", n, len(bodies))
	}
	e.checkFilesMatchRows()

	r = e.backup(t.Context(), acc)
	if r.Counters.Fetched != 0 || r.Counters.Stored != 0 {
		t.Errorf("second run counters = %+v", r.Counters)
	}
}

func TestEmptyFolderSucceeds(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("empty", 1)
	e := newEnv(t, srv, 1<<20)
	r := e.backup(t.Context(), e.account(srv, sel("empty")))
	expectState(t, r, StateSucceeded, "")
	if r.Counters.Seen != 0 || r.Counters.Stored != 0 || srv.BodyFetches() != 0 {
		t.Errorf("counters = %+v", r.Counters)
	}
}
