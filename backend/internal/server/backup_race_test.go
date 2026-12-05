package server

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

// TestConcurrentBackupStartsRunOnce fires per-account starts and "back up
// all" at the same time: the account gets exactly one run.
func TestConcurrentBackupStartsRunOnce(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", []byte("Subject: one\r\n\r\nbody\r\n"), time.Now())
	started, open := gate(t, srv, "archive")
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, selectFolders("archive")))

	const n = 12
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			path := "/api/v1/accounts/" + acc.ID + "/backup"
			if i%3 == 0 {
				path = "/api/v1/backup"
			}
			codes[i] = a.request(t, http.MethodPost, path, token, "").Code
		})
	}
	wg.Wait()
	<-started
	open()
	accepted := 0
	for i, c := range codes {
		switch {
		case c == http.StatusAccepted && i%3 != 0:
			accepted++
		case c == http.StatusConflict && i%3 != 0:
		case i%3 == 0 && (c == http.StatusAccepted || c == http.StatusOK):
		default:
			t.Errorf("request %d: status %d", i, c)
		}
	}
	if accepted > 1 {
		t.Errorf("%d per-account starts accepted, want at most 1 (codes %v)", accepted, codes)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !a.backupIdle(t, token, acc.ID) {
		if time.Now().After(deadline) {
			t.Fatal("backup did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if runs := a.count(t, "SELECT count(*) FROM runs WHERE account_id = ?", acc.ID); runs != 1 {
		t.Errorf("%d runs, want 1", runs)
	}
	if msgs := a.count(t, "SELECT count(*) FROM messages"); msgs != 2 {
		t.Errorf("%d messages, want 2", msgs)
	}
}
