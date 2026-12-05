package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
)

type env struct {
	db    *sql.DB
	path  string
	blobs *blobstore.Store
	in    *Ingester
	store *Store
}

func newEnv(t testing.TB) *env {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "postfach.db")
	sqlDB, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	blobs, err := blobstore.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"u1", "u2"} {
		mustExec(t, sqlDB, "INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', 0)", u, u+"@example.com")
	}
	for _, a := range []struct{ id, user string }{{"a1", "u1"}, {"a2", "u1"}, {"b1", "u2"}} {
		mustExec(t, sqlDB, "INSERT INTO accounts (id, user_id, kind, name, created_at, updated_at) VALUES (?, ?, 'imap', ?, 0, 0)", a.id, a.user, a.id)
	}
	return &env{db: sqlDB, path: path, blobs: blobs, in: NewIngester(sqlDB, blobs), store: NewStore(sqlDB, blobs)}
}

func mustExec(t testing.TB, sqlDB *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := sqlDB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func msg(id, from, date, subject, body string) string {
	return fmt.Sprintf("From: %s\r\nTo: someone@example.com\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s>\r\n\r\n%s\r\n", from, subject, date, id, body)
}

const date1 = "Tue, 04 Nov 2025 10:15:00 +0100"

func (e *env) ingest(t *testing.T, user, raw string, loc Location, opts IngestOptions) Outcome {
	t.Helper()
	st, err := e.blobs.Stage(strings.NewReader(raw), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	o, err := e.in.Ingest(t.Context(), user, st, loc, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("staged file left behind")
	}
	return o
}

func imapLoc(account, folder string, uid uint32) Location {
	return Location{AccountID: account, Folder: folder, UIDValidity: 1, UID: uid}
}

func TestSameBytesStoredOnce(t *testing.T) {
	e := newEnv(t)
	raw := msg("m1@example.com", "Max <max@example.com>", date1, "Hello", "body text")
	if o := e.ingest(t, "u1", raw, imapLoc("a1", "archive/2025", 1), IngestOptions{}); o != Stored {
		t.Fatalf("first = %v", o)
	}
	if o := e.ingest(t, "u1", raw, imapLoc("a1", "archive/2026", 7), IngestOptions{}); o != Duplicate {
		t.Fatalf("second = %v", o)
	}
	if o := e.ingest(t, "u1", raw, imapLoc("a2", "INBOX", 3), IngestOptions{}); o != Duplicate {
		t.Fatalf("other account = %v", o)
	}
	e.ingest(t, "u1", raw, imapLoc("a1", "archive/2025", 1), IngestOptions{})
	if n := e.count(t, "SELECT count(*) FROM messages"); n != 1 {
		t.Errorf("messages = %d", n)
	}
	if n := e.count(t, "SELECT count(*) FROM locations"); n != 3 {
		t.Errorf("locations = %d", n)
	}
	// Another user gets its own row (dedup is per user) but shares the file.
	if o := e.ingest(t, "u2", raw, imapLoc("b1", "INBOX", 1), IngestOptions{}); o != Stored {
		t.Errorf("other user = %v", o)
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(e.path), "messages", "*", "*", "*.eml"))
	if len(files) != 1 {
		t.Errorf("files = %v", files)
	}
}

func TestMetadataAndIndex(t *testing.T) {
	e := newEnv(t)
	raw := "From: \"Max Müller\" <Max@Example.com>\r\nTo: Erika <erika@example.org>\r\nCc: cc@example.net\r\nSubject: Rechnung November\r\n" +
		"Date: " + date1 + "\r\nMessage-ID: <<inv@example.com>>\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain\r\n\r\nDie Rechnung ist da.\r\n--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=rechnung.pdf\r\n\r\nPDF\r\n--B--\r\n"
	e.ingest(t, "u1", raw, imapLoc("a1", "INBOX", 1), IngestOptions{InternalDate: time.Unix(1000, 0)})

	var fromName, fromAddr, subject, snippet, fromSearch, rcptSearch, attJSON string
	var sortDate int64
	var hasAtt bool
	err := e.db.QueryRow("SELECT from_name, from_addr, subject, snippet, from_search, rcpt_search, attachments_json, sort_date, has_attachments FROM messages").
		Scan(&fromName, &fromAddr, &subject, &snippet, &fromSearch, &rcptSearch, &attJSON, &sortDate, &hasAtt)
	if err != nil {
		t.Fatal(err)
	}
	if fromName != "Max Müller" || fromAddr != "max@example.com" || subject != "Rechnung November" || snippet != "Die Rechnung ist da." {
		t.Errorf("row = %q %q %q %q", fromName, fromAddr, subject, snippet)
	}
	if fromSearch != "max müller max@example.com" || !strings.Contains(rcptSearch, "erika@example.org") || !strings.Contains(rcptSearch, "cc@example.net") {
		t.Errorf("search columns = %q / %q", fromSearch, rcptSearch)
	}
	if !hasAtt || !strings.Contains(attJSON, `"fileName":"rechnung.pdf"`) || sortDate != 1762247700 {
		t.Errorf("attachments %v %s, sort_date %d", hasAtt, attJSON, sortDate)
	}
	for _, q := range []string{"rechnung", "erika", "rechnung.pdf", "max@example.com", "muller"} {
		if n := e.count(t, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH ?", `"`+q+`"`); n != 1 {
			t.Errorf("FTS %q = %d", q, n)
		}
	}
}

func TestSortDateFallsBackToInternalDate(t *testing.T) {
	e := newEnv(t)
	e.ingest(t, "u1", "Subject: no date\r\n\r\nbody\r\n", imapLoc("a1", "INBOX", 1), IngestOptions{InternalDate: time.Unix(1234567, 0)})
	if n := e.count(t, "SELECT count(*) FROM messages WHERE date IS NULL AND sort_date = 1234567"); n != 1 {
		t.Error("sort_date is not the internal date")
	}
}

func TestSameMessageIDDifferentBytesStoredTwice(t *testing.T) {
	e := newEnv(t)
	e.ingest(t, "u1", msg("same@example.com", "a@example.com", date1, "One", "first"), imapLoc("a1", "INBOX", 1), IngestOptions{})
	o := e.ingest(t, "u1", msg("same@example.com", "a@example.com", date1, "One", "second"), imapLoc("a1", "INBOX", 2), IngestOptions{})
	if o != Stored || e.count(t, "SELECT count(*) FROM messages") != 2 {
		t.Errorf("outcome %v, messages %d", o, e.count(t, "SELECT count(*) FROM messages"))
	}
}

func TestImportRule(t *testing.T) {
	e := newEnv(t)
	original := msg("imp@example.com", "Max <Max@example.com>", date1, "Report", "original bytes")
	reencoded := msg("imp@example.com", "max@EXAMPLE.com", date1, "Report", "re-encoded bytes")
	e.ingest(t, "u1", original, imapLoc("a1", "INBOX", 1), IngestOptions{})

	if o := e.ingest(t, "u1", reencoded, Location{AccountID: "a2", Folder: "Inbox", FileName: "x.eml"}, IngestOptions{ImportRule: true}); o != Duplicate {
		t.Fatalf("import of a re-encoded copy = %v", o)
	}
	if n := e.count(t, "SELECT count(*) FROM locations WHERE account_id = 'a2' AND file_name = 'x.eml'"); n != 1 {
		t.Error("import duplicate has no location")
	}
	if o := e.ingest(t, "u1", reencoded, imapLoc("a1", "INBOX", 2), IngestOptions{}); o != Stored {
		t.Errorf("IMAP ingest of the re-encoded copy = %v, want Stored (content dedup only)", o)
	}

	otherFrom := msg("imp@example.com", "someone@example.com", date1, "Report", "other sender")
	if o := e.ingest(t, "u1", otherFrom, Location{AccountID: "a2", Folder: "Inbox", FileName: "y.eml"}, IngestOptions{ImportRule: true}); o != Stored {
		t.Errorf("same Message-ID, other From = %v", o)
	}
	otherDate := msg("imp@example.com", "max@example.com", "Wed, 05 Nov 2025 10:15:00 +0100", "Report", "other date")
	if o := e.ingest(t, "u1", otherDate, Location{AccountID: "a2", Folder: "Inbox", FileName: "z.eml"}, IngestOptions{ImportRule: true}); o != Stored {
		t.Errorf("same Message-ID, other Date = %v", o)
	}
	noID := "From: max@example.com\r\nDate: " + date1 + "\r\nSubject: Report\r\n\r\nno id one\r\n"
	e.ingest(t, "u1", noID, imapLoc("a1", "INBOX", 9), IngestOptions{})
	if o := e.ingest(t, "u1", strings.Replace(noID, "one", "two", 1), Location{AccountID: "a2", Folder: "Inbox", FileName: "n.eml"}, IngestOptions{ImportRule: true}); o != Stored {
		t.Errorf("empty Message-ID matched = %v", o)
	}
}

func TestInTxErrorRollsBack(t *testing.T) {
	e := newEnv(t)
	raw := msg("tx@example.com", "a@example.com", date1, "Tx", "body")
	boom := errors.New("boom")
	st, _ := e.blobs.Stage(strings.NewReader(raw), 1<<20)
	_, err := e.in.Ingest(t.Context(), "u1", st, imapLoc("a1", "INBOX", 1), IngestOptions{InTx: func(*sql.Tx, Outcome) error { return boom }})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	for _, table := range []string{"messages", "messages_fts", "locations"} {
		if n := e.count(t, "SELECT count(*) FROM "+table); n != 0 {
			t.Errorf("%s = %d after rollback", table, n)
		}
	}
	var got Outcome
	o := e.ingest(t, "u1", raw, imapLoc("a1", "INBOX", 1), IngestOptions{InTx: func(_ *sql.Tx, o Outcome) error { got = o; return nil }})
	if o != Stored || got != Stored {
		t.Errorf("retry = %v, InTx saw %v", o, got)
	}
}

func TestConcurrentIngestOfSameBytes(t *testing.T) {
	e := newEnv(t)
	other, err := db.Open(t.Context(), e.path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ingesters := []*Ingester{e.in, NewIngester(other, e.blobs)}
	raw := msg("race@example.com", "a@example.com", date1, "Race", "body")

	var wg sync.WaitGroup
	outcomes := make([]Outcome, 8)
	errs := make([]error, 8)
	for i := range 8 {
		wg.Go(func() {
			st, err := e.blobs.Stage(strings.NewReader(raw), 1<<20)
			if err != nil {
				errs[i] = err
				return
			}
			outcomes[i], errs[i] = ingesters[i%2].Ingest(context.Background(), "u1", st, imapLoc("a1", "INBOX", uint32(i+1)), IngestOptions{})
		})
	}
	wg.Wait()
	stored := 0
	for i := range 8 {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if outcomes[i] == Stored {
			stored++
		}
	}
	if stored != 1 || e.count(t, "SELECT count(*) FROM messages") != 1 || e.count(t, "SELECT count(*) FROM locations") != 8 {
		t.Errorf("stored %d, messages %d, locations %d", stored, e.count(t, "SELECT count(*) FROM messages"), e.count(t, "SELECT count(*) FROM locations"))
	}
}

func (e *env) deleteAccount(t *testing.T, user, account string) {
	t.Helper()
	var hashes []string
	err := db.InTx(t.Context(), e.db, func(tx *sql.Tx) error {
		var err error
		if hashes, err = e.store.DeleteAccountMessages(t.Context(), tx, user, account); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM accounts WHERE id = ?", account)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.RemoveUnreferencedBlobs(t.Context(), hashes); err != nil {
		t.Fatal(err)
	}
}

func (e *env) fileExists(t *testing.T, raw string) bool {
	t.Helper()
	st, _ := e.blobs.Stage(strings.NewReader(raw), 1<<20)
	defer e.blobs.Discard(st)
	p, _ := e.blobs.Path(st.SHA256)
	_, err := os.Stat(p)
	return err == nil
}

func TestDeleteAccountKeepsSharedMessages(t *testing.T) {
	e := newEnv(t)
	shared := msg("shared@example.com", "a@example.com", date1, "Shared", "sharedword")
	only := msg("only@example.com", "a@example.com", date1, "Only", "onlyword")
	crossUser := msg("cross@example.com", "a@example.com", date1, "Cross", "crossword")
	e.ingest(t, "u1", shared, imapLoc("a1", "INBOX", 1), IngestOptions{})
	e.ingest(t, "u1", shared, imapLoc("a2", "INBOX", 1), IngestOptions{})
	e.ingest(t, "u1", only, imapLoc("a1", "INBOX", 2), IngestOptions{})
	e.ingest(t, "u1", crossUser, imapLoc("a1", "INBOX", 3), IngestOptions{})
	e.ingest(t, "u2", crossUser, imapLoc("b1", "INBOX", 1), IngestOptions{})
	if n, _ := e.store.Count(t.Context()); n != 4 {
		t.Fatalf("Count = %d", n)
	}

	e.deleteAccount(t, "u1", "a1")

	if e.count(t, "SELECT count(*) FROM messages WHERE user_id = 'u1'") != 1 || !e.fileExists(t, shared) {
		t.Error("shared message lost")
	}
	if e.count(t, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'sharedword'") != 1 {
		t.Error("shared message lost its index row")
	}
	if e.count(t, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'onlyword'") != 0 || e.fileExists(t, only) {
		t.Error("message only in the deleted account kept")
	}
	if !e.fileExists(t, crossUser) || e.count(t, "SELECT count(*) FROM messages WHERE user_id = 'u2'") != 1 {
		t.Error("file another user still references was removed")
	}
	if e.count(t, "SELECT count(*) FROM locations WHERE account_id = 'a1'") != 0 {
		t.Error("locations of the deleted account kept")
	}
}
