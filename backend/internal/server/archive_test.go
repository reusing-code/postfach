package server

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

// ingest stores raw for a user as if a backup had seen it in folder.
func (a *testApp) ingest(t *testing.T, userID, accountID, folder string, uid uint32, raw string) string {
	t.Helper()
	blobs, err := blobstore.New(a.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := blobs.Stage(strings.NewReader(raw), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	sha := st.SHA256
	if _, err := archive.NewIngester(a.db, blobs).Ingest(t.Context(), userID, st, archive.Location{AccountID: accountID, Folder: folder, UIDValidity: 1, UID: uid}, archive.IngestOptions{}); err != nil {
		t.Fatal(err)
	}
	p, _ := blobs.Path(sha)
	return p
}

func (a *testApp) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := a.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func testMessage(id, body string) string {
	return fmt.Sprintf("From: a@example.com\r\nSubject: %s\r\nMessage-ID: <%s>\r\n\r\n%s\r\n", id, id, body)
}

func TestDeleteAccountKeepsMessagesOfOtherAccounts(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, token := a.register(t, "max@example.com")
	first := a.createAccount(t, token, accountBody(srv, "First", imapfake.DefaultPassword, ""))
	second := a.createAccount(t, token, accountBody(srv, "Second", imapfake.DefaultPassword, ""))
	imported := insertImportAccount(t, a, user.ID, "Mailstore")

	sharedFile := a.ingest(t, user.ID, first.ID, "INBOX", 1, testMessage("shared", "sharedword"))
	a.ingest(t, user.ID, second.ID, "archive", 5, testMessage("shared", "sharedword"))
	onlyFile := a.ingest(t, user.ID, first.ID, "INBOX", 2, testMessage("only", "onlyword"))
	importedFile := a.ingest(t, user.ID, first.ID, "INBOX", 3, testMessage("imported", "importedword"))
	a.ingest(t, user.ID, imported, "Inbox", 0, testMessage("imported", "importedword"))

	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+first.ID, token, ""), http.StatusNoContent)

	if n := a.count(t, "SELECT count(*) FROM messages"); n != 2 {
		t.Errorf("messages = %d, want the shared and the imported one", n)
	}
	for _, f := range []string{sharedFile, importedFile} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("file of a kept message removed: %v", err)
		}
	}
	if _, err := os.Stat(onlyFile); !os.IsNotExist(err) {
		t.Errorf("file of a message only in the deleted account kept: %v", err)
	}
	if n := a.count(t, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'onlyword'"); n != 0 {
		t.Error("index row of the deleted message kept")
	}
	if n := a.count(t, "SELECT count(*) FROM locations WHERE account_id = ?", first.ID); n != 0 {
		t.Error("locations of the deleted account kept")
	}

	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+imported, token, ""), http.StatusNoContent)
	if n := a.count(t, "SELECT count(*) FROM messages"); n != 1 {
		t.Errorf("messages after deleting the import account = %d", n)
	}
}

func TestArchiveGauge(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	a.ingest(t, user.ID, acc.ID, "INBOX", 1, testMessage("one", "x"))
	a.ingest(t, user.ID, acc.ID, "INBOX", 2, testMessage("two", "y"))

	rec := a.request(t, http.MethodGet, "/metrics", "", "")
	expectStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	for _, want := range []string{"postfach_archive_messages 2", "http_requests_total", "go_goroutines"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}
