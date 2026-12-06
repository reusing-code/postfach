package importer

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
)

type env struct {
	db    *sql.DB
	blobs *blobstore.Store
	dir   string
	data  string
}

const userEmail = "max@example.com"

func newEnv(t *testing.T) *env {
	t.Helper()
	data := t.TempDir()
	sqlDB, err := db.Open(t.Context(), filepath.Join(data, "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	blobs, err := blobstore.New(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('u1', ?, 'x', 0)", userEmail); err != nil {
		t.Fatal(err)
	}
	return &env{db: sqlDB, blobs: blobs, dir: t.TempDir(), data: data}
}

func (e *env) write(t *testing.T, rel, content string) string {
	t.Helper()
	p := filepath.Join(e.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) run(t *testing.T, label string) (Summary, string) {
	t.Helper()
	var out bytes.Buffer
	sum, err := Run(t.Context(), e.db, e.blobs, Options{UserEmail: userEmail, Label: label, Dir: e.dir, Out: &out})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return sum, out.String()
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mail(id, from, subject, body string) string {
	return fmt.Sprintf("From: %s\r\nTo: you@example.com\r\nSubject: %s\r\nDate: Tue, 04 Nov 2025 10:15:00 +0100\r\nMessage-ID: <%s>\r\n\r\n%s\r\n", from, subject, id, body)
}

func (e *env) locations(t *testing.T) []string {
	t.Helper()
	rows, err := e.db.Query("SELECT folder || '|' || file_name FROM locations l JOIN accounts a ON a.id = l.account_id WHERE a.kind = 'import' ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestImportTree(t *testing.T) {
	e := newEnv(t)
	e.write(t, "Inbox/a.eml", mail("a@x", "a@example.com", "canary-subject-a", "canary body a"))
	e.write(t, "Inbox/Sub/b.EML", mail("b@x", "canary-sender@example.com", "B", "body b"))
	e.write(t, "Sent/c.eml", mail("c@x", "me@example.com", "C", "body c"))
	e.write(t, "top.eml", mail("top@x", "me@example.com", "Top", "body top"))
	e.write(t, "notes.txt", "not a message")
	outside := filepath.Join(t.TempDir(), "outside.eml")
	os.WriteFile(outside, []byte(mail("out@x", "x@example.com", "Outside", "outside")), 0o600)
	if err := os.Symlink(outside, filepath.Join(e.dir, "Inbox", "link.eml")); err != nil {
		t.Fatal(err)
	}

	sum, out := e.run(t, "Mailstore")
	if sum != (Summary{Files: 4, Stored: 4}) {
		t.Fatalf("summary = %+v\n%s", sum, out)
	}
	want := []string{"/|top.eml", "Inbox/Sub|b.EML", "Inbox|a.eml", "Sent|c.eml"}
	if got := e.locations(t); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("locations = %v, want %v", got, want)
	}
	if e.count(t, "SELECT count(*) FROM accounts WHERE kind = 'import' AND name = 'Mailstore'") != 1 {
		t.Error("import account missing")
	}
	if !strings.Contains(out, "summary: files=4 stored=4 duplicates=0 skipped=0 failed=0") {
		t.Errorf("output = %q", out)
	}
	for _, canary := range []string{"canary-subject", "canary body", "canary-sender", "a.eml"} {
		if strings.Contains(out, canary) {
			t.Errorf("output contains %q: %s", canary, out)
		}
	}

	sum, _ = e.run(t, "Mailstore")
	if sum != (Summary{Files: 4, Duplicates: 4}) {
		t.Errorf("second run = %+v", sum)
	}
	if e.count(t, "SELECT count(*) FROM messages") != 4 || len(e.locations(t)) != 4 || e.count(t, "SELECT count(*) FROM accounts") != 1 {
		t.Error("second run wrote something")
	}
}

func TestImportDuplicateRules(t *testing.T) {
	e := newEnv(t)
	if _, err := e.db.Exec("INSERT INTO accounts (id, user_id, kind, name, created_at, updated_at) VALUES ('imap1', 'u1', 'imap', 'Mail', 0, 0)"); err != nil {
		t.Fatal(err)
	}
	fromIMAP := mail("imap@x", "max@example.com", "Same", "identical bytes")
	st, _ := e.blobs.Stage(strings.NewReader(fromIMAP), 1<<20)
	if _, err := archive.NewIngester(e.db, e.blobs).Ingest(t.Context(), "u1", st, archive.Location{AccountID: "imap1", Folder: "INBOX", UIDValidity: 1, UID: 1}, archive.IngestOptions{}); err != nil {
		t.Fatal(err)
	}
	reencodedSource := mail("enc@x", "max@example.com", "Reencoded", "original")
	st, _ = e.blobs.Stage(strings.NewReader(reencodedSource), 1<<20)
	archive.NewIngester(e.db, e.blobs).Ingest(t.Context(), "u1", st, archive.Location{AccountID: "imap1", Folder: "INBOX", UIDValidity: 1, UID: 2}, archive.IngestOptions{})

	e.write(t, "identical.eml", fromIMAP)
	e.write(t, "reencoded.eml", strings.Replace(reencodedSource, "original", "Mailstore re-encoded it", 1))
	e.write(t, "same-id-other-from-1.eml", mail("dup@x", "one@example.com", "X", "one"))
	e.write(t, "same-id-other-from-2.eml", mail("dup@x", "two@example.com", "X", "two"))

	sum, _ := e.run(t, "Mailstore")
	if sum != (Summary{Files: 4, Stored: 2, Duplicates: 2}) {
		t.Errorf("summary = %+v", sum)
	}
	if n := e.count(t, "SELECT count(*) FROM messages"); n != 4 {
		t.Errorf("messages = %d, want 4", n)
	}
}

func TestImportSkipsLargeAndReportsFailures(t *testing.T) {
	e := newEnv(t)
	e.write(t, "big.eml", mail("big@x", "a@example.com", "Big", strings.Repeat("x", 2000)))
	e.write(t, "ok.eml", mail("ok@x", "a@example.com", "Ok", "ok"))
	locked := e.write(t, "Locked/secret-name.eml", mail("locked@x", "a@example.com", "Locked", "locked"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o600) })
	unreadable := os.Getuid() != 0

	var out bytes.Buffer
	sum, err := Run(t.Context(), e.db, e.blobs, Options{UserEmail: userEmail, Label: "M", Dir: e.dir, MaxSize: 1000, Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Files != 3 || sum.Skipped != 1 {
		t.Errorf("summary = %+v", sum)
	}
	if unreadable && (sum.Failed != 1 || !strings.Contains(out.String(), "failed: Locked/secret-name.eml")) {
		t.Errorf("summary %+v, output %q", sum, out.String())
	}
}

func TestImportSkipsEmptyFiles(t *testing.T) {
	e := newEnv(t)
	e.write(t, "empty.eml", "")
	e.write(t, "ok.eml", mail("ok@x", "a@example.com", "Ok", "ok"))

	sum, out := e.run(t, "M")
	if sum != (Summary{Files: 2, Stored: 1, Skipped: 1}) {
		t.Errorf("summary = %+v", sum)
	}
	if !strings.Contains(out, "skipped=1") {
		t.Errorf("output %q", out)
	}
	if n := e.count(t, "SELECT count(*) FROM messages"); n != 1 {
		t.Errorf("messages = %d", n)
	}
	if n := e.count(t, "SELECT count(*) FROM locations"); n != 1 {
		t.Errorf("locations = %d", n)
	}
	if tmp, err := os.ReadDir(filepath.Join(e.data, "tmp")); err != nil || len(tmp) != 0 {
		t.Errorf("staging files left: %d (%v)", len(tmp), err)
	}
}

func TestImportUsesMtimeWithoutDate(t *testing.T) {
	e := newEnv(t)
	p := e.write(t, "nodate.eml", "From: a@example.com\r\nSubject: No date\r\n\r\nbody\r\n")
	mtime := time.Date(2009, 2, 13, 23, 31, 30, 0, time.UTC)
	os.Chtimes(p, mtime, mtime)
	e.run(t, "M")
	if n := e.count(t, "SELECT count(*) FROM messages WHERE date IS NULL AND sort_date = ?", mtime.Unix()); n != 1 {
		t.Error("sort_date is not the file's mtime")
	}
}

func TestImportRefusesBeforeWriting(t *testing.T) {
	e := newEnv(t)
	e.write(t, "a.eml", mail("a@x", "a@example.com", "A", "a"))
	_, err := Run(t.Context(), e.db, e.blobs, Options{UserEmail: "nobody@example.com", Label: "M", Dir: e.dir})
	if !errors.Is(err, ErrUnknownUser) {
		t.Errorf("unknown user: %v", err)
	}
	_, err = Run(t.Context(), e.db, e.blobs, Options{UserEmail: userEmail, Label: "M", Dir: filepath.Join(e.dir, "missing")})
	if !errors.Is(err, ErrBadDir) {
		t.Errorf("missing dir: %v", err)
	}
	_, err = Run(t.Context(), e.db, e.blobs, Options{UserEmail: userEmail, Label: "M", Dir: filepath.Join(e.dir, "a.eml")})
	if !errors.Is(err, ErrBadDir) {
		t.Errorf("file as dir: %v", err)
	}
	for _, table := range []string{"accounts", "messages", "locations"} {
		if n := e.count(t, "SELECT count(*) FROM "+table); n != 0 {
			t.Errorf("%s = %d after refused imports", table, n)
		}
	}
}

func TestImportOnlyEmptyFilesAndRerun(t *testing.T) {
	e := newEnv(t)
	e.write(t, "a/empty.eml", "")
	e.write(t, "b/UPPER.EML", "")
	for range 2 {
		sum, _ := e.run(t, "M")
		if sum != (Summary{Files: 2, Skipped: 2}) {
			t.Errorf("summary = %+v", sum)
		}
	}
	if n := e.count(t, "SELECT count(*) FROM messages"); n != 0 {
		t.Errorf("messages = %d", n)
	}
	if tmp, err := os.ReadDir(filepath.Join(e.data, "tmp")); err != nil || len(tmp) != 0 {
		t.Errorf("staging files left: %d (%v)", len(tmp), err)
	}
}
