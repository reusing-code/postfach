package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

const userID = "u1"

type env struct {
	t        *testing.T
	db       *sql.DB
	dataDir  string
	blobs    *blobstore.Store
	accounts *accounts.Store
	runs     *RunStore
	engine   *Engine
	logs     *syncBuffer
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newEnv(t *testing.T, srv *imapfake.Server, maxSize int64) *env {
	t.Helper()
	dir := t.TempDir()
	sqlDB, err := db.Open(t.Context(), filepath.Join(dir, "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	blobs, err := blobstore.New(dir, blobstore.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES (?, 'max@example.com', 'x', 0)", userID); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	accts := accounts.NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), archive.NewStore(sqlDB, blobs))
	runs := NewRunStore(sqlDB)
	var dialer imapx.Dialer
	if srv != nil {
		dialer = imapx.Dialer{RootCAs: srv.RootCAs(), GreetingTimeout: 5 * time.Second}
	}
	engine := NewEngine(EngineConfig{
		DB: sqlDB, Dialer: dialer, Accounts: accts, Blobs: blobs, Runs: runs, MaxSize: maxSize,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	return &env{t: t, db: sqlDB, dataDir: dir, blobs: blobs, accounts: accts, runs: runs, engine: engine, logs: logs}
}

func sel(names ...string) []imapx.Selection {
	out := make([]imapx.Selection, 0, len(names))
	for _, n := range names {
		sub := strings.HasSuffix(n, "/*")
		out = append(out, imapx.Selection{Name: strings.TrimSuffix(n, "/*"), IncludeSubfolders: sub})
	}
	return out
}

func (e *env) account(srv *imapfake.Server, folders []imapx.Selection) string {
	e.t.Helper()
	host, _ := srv.Addr()
	return e.accountAt(srv, host, folders)
}

func (e *env) accountAt(srv *imapfake.Server, host string, folders []imapx.Selection) string {
	e.t.Helper()
	_, port := srv.Addr()
	pw := imapfake.DefaultPassword
	in := accounts.Input{Name: "Mail " + uuid.NewString()[:8], Host: host, Port: port, Username: imapfake.DefaultUser, Password: &pw, Folders: folders}
	if err := in.Validate(true); err != nil {
		e.t.Fatal(err)
	}
	acc, err := e.accounts.Create(e.t.Context(), userID, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return acc.ID
}

func (e *env) backup(ctx context.Context, accountID string) Run {
	e.t.Helper()
	run := &Run{ID: uuid.NewString(), AccountID: accountID, UserID: userID, Trigger: TriggerManual, State: StateRunning, StartedAt: time.Now().UTC()}
	if err := e.runs.Create(e.t.Context(), run); err != nil {
		e.t.Fatal(err)
	}
	e.engine.Run(ctx, run)
	got, err := e.runs.Get(e.t.Context(), userID, run.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if got.Counters != run.Counters {
		e.t.Errorf("stored counters %+v differ from the engine's %+v", got.Counters, run.Counters)
	}
	return got
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func mail(id string) []byte {
	return []byte(fmt.Sprintf("From: sender@example.com\r\nTo: max@example.com\r\nSubject: Message %s\r\nMessage-ID: <%s@example.com>\r\nDate: Tue, 04 Nov 2025 10:15:00 +0100\r\n\r\nBody of %s\r\n", id, id, id))
}

func folderState(r Run, folder string) FolderResult {
	for _, f := range r.Folders {
		if f.Folder == folder {
			return f
		}
	}
	return FolderResult{}
}

func expectState(t *testing.T, r Run, state State, code string) {
	t.Helper()
	if r.State != state || r.ErrorCode != code {
		t.Fatalf("run = %s/%q, want %s/%q; folders %+v issues %+v", r.State, r.ErrorCode, state, code, r.Folders, r.Issues)
	}
}

var writingCommands = []string{"SELECT", "STORE", "UID STORE", "COPY", "UID COPY", "MOVE", "UID MOVE", "EXPUNGE", "UID EXPUNGE", "APPEND", "DELETE", "RENAME", "CREATE", "SUBSCRIBE", "UNSUBSCRIBE"}

func TestBackupIsReadOnly(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.AddFolder("Sent", 2)
	var uids []uint32
	for i := range 5 {
		uids = append(uids, srv.Append("archive", mail(fmt.Sprint("a", i)), time.Now()))
		srv.Append("Sent", mail(fmt.Sprint("s", i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive", "Sent"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Seen != 10 || r.Fetched != 10 || r.Stored != 10 || r.Duplicates != 0 || r.Bytes == 0 {
		t.Errorf("counters = %+v", r.Counters)
	}
	for _, c := range srv.Commands() {
		if slices.Contains(writingCommands, c) {
			t.Errorf("backup sent %s (commands %v)", c, srv.Commands())
		}
	}
	if !slices.Contains(srv.Commands(), "EXAMINE") || !strings.Contains(srv.Wire(), "BODY.PEEK[]") {
		t.Errorf("commands = %v", srv.Commands())
	}
	for _, uid := range uids {
		if flags := srv.Flags("archive", uid); len(flags) != 0 {
			t.Errorf("flags of %d changed to %v", uid, flags)
		}
	}
	if f := folderState(r, "archive"); f.State != FolderDone || f.Stored != 5 {
		t.Errorf("folder = %+v", f)
	}
}

func TestBackupIsIncremental(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 4 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)
	fetches := srv.BodyFetches()

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if srv.BodyFetches() != fetches || r.Fetched != 0 || r.Stored != 0 || r.Duplicates != 0 {
		t.Errorf("second run fetched %d bodies, counters %+v", srv.BodyFetches()-fetches, r.Counters)
	}
	if f := folderState(r, "archive"); f.State != FolderUnchanged {
		t.Errorf("folder = %+v", f)
	}

	srv.Append("archive", mail("new"), time.Now())
	r = e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches+1 || r.Stored != 1 || r.Seen != 1 {
		t.Errorf("new message: fetches %d, counters %+v", srv.BodyFetches()-fetches, r.Counters)
	}
}

func TestUIDValidityChangeRescansWithoutDuplicates(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 3 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	srv.SetUIDValidity("archive", 99)
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Fetched != 3 || r.Duplicates != 3 || r.Stored != 0 {
		t.Errorf("rescan counters = %+v", r.Counters)
	}
	if e.count("SELECT count(*) FROM messages") != 3 || e.count("SELECT count(*) FROM locations WHERE uid_validity = 99") != 3 {
		t.Error("rescan did not add the new locations")
	}
	if e.count("SELECT count(*) FROM folder_state WHERE uid_validity = 99 AND last_uid = 3") != 1 {
		t.Error("watermark not reset to the new UIDVALIDITY")
	}
}

func TestDedupScenarios(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive/2025", 1)
	srv.AddFolder("archive/2026", 2)
	m := mail("m")
	srv.Append("INBOX", m, time.Now())
	uid := srv.Append("archive/2025", m, time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive/2025", "archive/2026"))

	e.backup(t.Context(), acc)
	if e.count("SELECT count(*) FROM messages") != 1 || e.count("SELECT count(*) FROM locations") != 1 {
		t.Fatal("unselected INBOX copy was stored or located")
	}

	r := e.backup(t.Context(), acc)
	if r.Duplicates != 0 || r.Fetched != 0 {
		t.Errorf("unchanged message counted: %+v", r.Counters)
	}

	srv.Remove("archive/2025", uid)
	srv.Append("archive/2026", m, time.Now())
	r = e.backup(t.Context(), acc)
	if r.Duplicates != 1 || r.Stored != 0 || e.count("SELECT count(*) FROM locations") != 2 ||
		e.count("SELECT count(*) FROM locations WHERE folder = 'archive/2026'") != 1 {
		t.Errorf("moved message: %+v, locations %d", r.Counters, e.count("SELECT count(*) FROM locations"))
	}

	other := e.account(srv, sel("INBOX"))
	r = e.backup(t.Context(), other)
	if r.Duplicates != 1 || e.count("SELECT count(*) FROM messages") != 1 || e.count("SELECT count(*) FROM locations WHERE account_id = ?", other) != 1 {
		t.Errorf("second account: %+v", r.Counters)
	}

	srv.Append("archive/2026", []byte(strings.Replace(string(m), "Body of m", "Other bytes", 1)), time.Now())
	r = e.backup(t.Context(), acc)
	if r.Stored != 1 || e.count("SELECT count(*) FROM messages WHERE message_id = 'm@example.com'") != 2 {
		t.Errorf("same Message-ID, other bytes: %+v", r.Counters)
	}
}

func TestSubfoldersMissingAndUnicodeNames(t *testing.T) {
	for _, delim := range []rune{'/', '.'} {
		t.Run(string(delim), func(t *testing.T) {
			srv := imapfake.New(t, imapfake.WithDelimiter(delim))
			d := string(delim)
			srv.AddFolder("archive", 1, imap.MailboxAttrNoSelect)
			srv.AddFolder("archive"+d+"2024", 2)
			srv.AddFolder("archive"+d+"2025", 3)
			srv.AddFolder("[Gmail]"+d+"Sent Mail", 4)
			srv.AddFolder("Entwürfe", 5)
			srv.Append("archive"+d+"2024", mail("a24"), time.Now())
			srv.Append("archive"+d+"2025", mail("a25"), time.Now())
			srv.Append("[Gmail]"+d+"Sent Mail", mail("sent"), time.Now())
			srv.Append("Entwürfe", mail("draft"), time.Now())
			e := newEnv(t, srv, 1<<20)
			acc := e.account(srv, []imapx.Selection{
				{Name: "archive", IncludeSubfolders: true}, {Name: "[Gmail]" + d + "Sent Mail"}, {Name: "Entwürfe"}, {Name: "gone"},
			})

			r := e.backup(t.Context(), acc)
			expectState(t, r, StatePartial, imapx.CodeFolderMissing)
			if r.Stored != 4 {
				t.Errorf("stored = %d", r.Stored)
			}
			if f := folderState(r, "gone"); f.State != FolderMissing || f.ErrorCode != imapx.CodeFolderMissing {
				t.Errorf("missing folder = %+v", f)
			}
			for _, name := range []string{"archive" + d + "2024", "archive" + d + "2025", "[Gmail]" + d + "Sent Mail", "Entwürfe"} {
				if f := folderState(r, name); f.State != FolderDone || f.Stored != 1 {
					t.Errorf("%s = %+v", name, f)
				}
			}
		})
	}
}

func TestManySmallMessages(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 5000 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	start := time.Now()
	r := e.backup(t.Context(), acc)
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("5000 messages took %v", d)
	}
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 5000 || e.count("SELECT count(*) FROM messages") != 5000 {
		t.Errorf("stored = %d", r.Stored)
	}
}

func TestTooLargeIsSkipped(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("small1"), time.Now())
	big := srv.AppendGenerated("archive", 2<<20, func(w io.Writer) error {
		_, err := w.Write(bytes.Repeat([]byte("x"), 2<<20))
		return err
	})
	srv.Append("archive", mail("small2"), time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 1 || r.Stored != 2 || len(r.Issues) != 1 || r.Issues[0] != (Issue{Folder: "archive", UID: big, Code: IssueTooLarge}) {
		t.Errorf("counters %+v issues %+v", r.Counters, r.Issues)
	}
	fetches := srv.BodyFetches()
	if fetches != 2 {
		t.Errorf("body fetches = %d, the large one must not be downloaded", fetches)
	}
	r = e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches || r.Skipped != 0 {
		t.Errorf("second run: fetches %d, counters %+v", srv.BodyFetches()-fetches, r.Counters)
	}
}

func TestBodyLargerThanAnnouncedIsSkipped(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("before"), time.Now())
	liar := srv.Append("archive", append([]byte("Subject: liar\r\n\r\n"), bytes.Repeat([]byte("x"), 2<<20)...), time.Now())
	srv.SetReportedSize("archive", liar, 100)
	srv.Append("archive", mail("after"), time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 1 || r.Stored != 2 || r.Fetched != 2 || len(r.Issues) != 1 || r.Issues[0] != (Issue{Folder: "archive", UID: liar, Code: IssueTooLarge}) {
		t.Errorf("counters %+v issues %+v", r.Counters, r.Issues)
	}
	if e.count("SELECT count(*) FROM messages WHERE subject = 'liar'") != 0 {
		t.Error("oversized body was stored")
	}
	e.checkFilesMatchRows()
	if r := e.backup(t.Context(), acc); r.Seen != 0 {
		t.Errorf("skipped message seen again: %+v", r.Counters)
	}
}

func TestLargeMessageIsStreamed(t *testing.T) {
	const size = 50 << 20
	srv := imapfake.New(t)
	srv.AddFolder("big", 1)
	header := []byte("Subject: big\r\nContent-Type: application/octet-stream\r\n\r\n")
	chunk := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	gen := func(w io.Writer) error {
		if _, err := w.Write(header); err != nil {
			return err
		}
		for written := len(header); written < size; {
			n := min(len(chunk), size-written)
			if _, err := w.Write(chunk[:n]); err != nil {
				return err
			}
			written += n
		}
		return nil
	}
	srv.AppendGenerated("big", size, gen)
	h := sha256.New()
	gen(h)
	want := hex.EncodeToString(h.Sum(nil))

	e := newEnv(t, srv, 100<<20)
	acc := e.account(srv, sel("big"))
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	r := e.backup(t.Context(), acc)
	runtime.ReadMemStats(&after)

	expectState(t, r, StateSucceeded, "")
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 32<<20 {
		t.Errorf("allocated %d MiB for a 50 MiB message", grown>>20)
	}
	f, err := e.blobs.Open(want)
	if err != nil {
		t.Fatalf("stored file: %v", err)
	}
	f.Close()
	if r.Bytes != size {
		t.Errorf("bytes = %d", r.Bytes)
	}
}

func TestDroppedConnectionResumes(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 10 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	srv.DropAfterBodies(3)
	r := e.backup(t.Context(), acc)
	if r.State != StateFailed || r.Stored != 3 || folderState(r, "archive").State != FolderFailed {
		t.Fatalf("first run = %s, %+v, %+v", r.State, r.Counters, r.Folders)
	}
	if e.count("SELECT last_uid FROM folder_state") != 3 {
		t.Errorf("watermark = %d", e.count("SELECT last_uid FROM folder_state"))
	}

	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 7 || r.Duplicates != 0 || e.count("SELECT count(*) FROM messages") != 10 || e.count("SELECT count(*) FROM locations") != 10 {
		t.Errorf("second run %+v, messages %d", r.Counters, e.count("SELECT count(*) FROM messages"))
	}
}

func TestRefusedMessageIsRetriedThenGivenUp(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 5 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	srv.RefuseUID("archive", 3)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StatePartial, "")
	if r.Stored != 4 || r.Failed != 1 || folderState(r, "archive").State != FolderDone ||
		!slices.Contains(r.Issues, Issue{Folder: "archive", UID: 3, Code: IssueFetchRefused}) {
		t.Fatalf("first run %+v %+v", r.Counters, r.Issues)
	}
	if e.count("SELECT last_uid FROM folder_state") != 5 {
		t.Error("watermark did not move past the refused message")
	}
	r = e.backup(t.Context(), acc)
	if r.Seen != 1 || r.Failed != 1 || r.Issues[0].Code != IssueFetchRefused {
		t.Errorf("second run %+v %+v", r.Counters, r.Issues)
	}
	r = e.backup(t.Context(), acc)
	if r.Failed != 1 || r.Issues[0].Code != IssueGivenUp {
		t.Errorf("third run %+v %+v", r.Counters, r.Issues)
	}
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Seen != 0 || folderState(r, "archive").State != FolderUnchanged {
		t.Errorf("after giving up: %+v", r.Counters)
	}
}

func TestRefusedMessageSucceedsOnRetry(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("1"), time.Now())
	srv.Append("archive", mail("2"), time.Now())
	srv.RefuseUID("archive", 2)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	srv.AllowUID("archive", 2)
	r := e.backup(t.Context(), acc)
	if r.Stored != 1 || r.Failed != 0 || e.count("SELECT count(*) FROM sync_failures") != 0 {
		t.Errorf("retry run %+v, failures %d", r.Counters, e.count("SELECT count(*) FROM sync_failures"))
	}
}

// TestBodyWithoutUIDLeavesNoStagingFile: a FETCH response without a UID
// cannot be committed; its staged body must not stay in tmp/.
func TestBodyWithoutUIDLeavesNoStagingFile(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("1"), time.Now())
	srv.Append("archive", mail("2"), time.Now())
	srv.Append("archive", mail("3"), time.Now())
	srv.OmitUID("archive", 2)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StatePartial, "")
	if r.Stored != 2 || r.Failed != 1 || !slices.Contains(r.Issues, Issue{Folder: "archive", UID: 2, Code: IssueFetchRefused}) {
		t.Errorf("first run %+v %+v", r.Counters, r.Issues)
	}
	expectNoStagingFiles(t, e)

	// The undelivered message is retried; the ones after it are not
	// downloaded again.
	r = e.backup(t.Context(), acc)
	if r.Seen != 1 || r.Failed != 1 || r.Fetched != 0 || r.Duplicates != 0 {
		t.Errorf("second run %+v %+v", r.Counters, r.Issues)
	}
	srv.OmitUIDOff("archive", 2)
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 1 || e.count("SELECT count(*) FROM sync_failures") != 0 {
		t.Errorf("third run %+v", r.Counters)
	}
}

// TestUndeliveredButExpungedIsDone: a message that a successful FETCH left
// out because it was expunged meanwhile is done, not a failure.
func TestUndeliveredButExpungedIsDone(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 3 {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	srv.RemoveOnBodyFetch("archive", 2)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 2 || r.Failed != 0 || e.count("SELECT last_uid FROM folder_state") != 3 {
		t.Errorf("run %+v %+v, watermark %d", r.Counters, r.Issues, e.count("SELECT last_uid FROM folder_state"))
	}
}

func expectNoStagingFiles(t *testing.T, e *env) {
	t.Helper()
	if entries, _ := os.ReadDir(filepath.Join(e.dataDir, "tmp")); len(entries) != 0 {
		t.Errorf("staging files left: %d", len(entries))
	}
}

// TestCommitZeroDiscardsStagedBody: the go-imap client drops a response
// without UID before the body is staged, so the commit(0) contract of
// FetchBodies is checked on the stage function directly.
func TestCommitZeroDiscardsStagedBody(t *testing.T) {
	e := newEnv(t, nil, 1<<20)
	f := &folderSync{e: e.engine, ctx: t.Context(), run: &Run{}, done: map[uint32]bool{}}
	for _, body := range [][]byte{mail("1"), bytes.Repeat([]byte("x"), 2<<20)} {
		commit, err := f.stage(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if err := commit(0); err != nil {
			t.Fatal(err)
		}
	}
	expectNoStagingFiles(t, e)
}

func TestWatermarkWithDoesNotMutate(t *testing.T) {
	f := &folderSync{above: []uint32{3, 5, 7, 9}, done: map[uint32]bool{7: true}, wm: 1}
	if wm := f.watermarkWith(5); wm != 1 {
		t.Errorf("watermarkWith(5) = %d, want 1 (3 not done)", wm)
	}
	if wm := f.watermarkWith(3); wm != 3 {
		t.Errorf("watermarkWith(3) = %d, want 3", wm)
	}
	f.done[5] = true
	if wm := f.watermarkWith(3); wm != 7 {
		t.Errorf("watermarkWith(3) = %d, want 7", wm)
	}
	if f.wm != 1 || f.next != 0 || f.done[3] {
		t.Errorf("watermarkWith changed f: wm=%d next=%d", f.wm, f.next)
	}
}

// TestRefusedThenRemovedClearsRetry: a refused message that is deleted on
// the server before its retry must not be retried forever.
func TestRefusedThenRemovedClearsRetry(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("1"), time.Now())
	srv.Append("archive", mail("2"), time.Now())
	srv.RefuseUID("archive", 2)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)
	if e.count("SELECT count(*) FROM sync_failures") != 1 {
		t.Fatal("refusal not recorded")
	}

	srv.Remove("archive", 2)
	e.backup(t.Context(), acc)
	if n := e.count("SELECT count(*) FROM sync_failures"); n != 0 {
		t.Errorf("sync_failures = %d after the message was removed", n)
	}
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Seen != 0 || folderState(r, "archive").State != FolderUnchanged {
		t.Errorf("third run %+v %+v", r.Counters, r.Folders)
	}
}

func TestNoFoldersSelectedFails(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, nil)
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateFailed, CodeNoFolders)
	if cmds := srv.Commands(); len(cmds) != 0 {
		t.Errorf("connected without folders: %v", cmds)
	}
}

// TestConnectionChangeResetsSyncState: UIDs of another server or user say
// nothing about this one, so its watermark must not skip their messages.
func TestConnectionChangeResetsSyncState(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("1"), time.Now())
	srv.Append("archive", mail("2"), time.Now())
	other := imapfake.New(t)
	other.AddFolder("archive", 1)
	other.Append("archive", mail("3"), time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	host, port := other.Addr()
	pw := imapfake.DefaultPassword
	in := accounts.Input{Name: "Moved", Host: host, Port: port, Username: imapfake.DefaultUser, Password: &pw, Folders: sel("archive")}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
		t.Fatal(err)
	}
	if e.count("SELECT count(*) FROM folder_state") != 0 {
		t.Error("folder_state kept after the server changed")
	}
	e.engine.Dialer.RootCAs = other.RootCAs()
	r := e.backup(t.Context(), acc)
	if r.Stored != 1 {
		t.Errorf("message of the new server not stored: %+v", r.Counters)
	}
}

func TestErrors(t *testing.T) {
	t.Run("auth failure", func(t *testing.T) {
		srv := imapfake.New(t, imapfake.WithUser("someone", "else"))
		e := newEnv(t, srv, 1<<20)
		r := e.backup(t.Context(), e.account(srv, sel("INBOX")))
		expectState(t, r, StateFailed, imapx.CodeAuthFailed)
	})
	t.Run("drop in first folder", func(t *testing.T) {
		srv := imapfake.New(t)
		srv.AddFolder("a", 1)
		srv.AddFolder("b", 2)
		for i := range 3 {
			srv.Append("a", mail(fmt.Sprint("a", i)), time.Now())
			srv.Append("b", mail(fmt.Sprint("b", i)), time.Now())
		}
		srv.DropAfterBodies(1)
		e := newEnv(t, srv, 1<<20)
		r := e.backup(t.Context(), e.account(srv, sel("a", "b")))
		expectState(t, r, StatePartial, imapx.CodeProtocolError)
		if fa, fb := folderState(r, "a"), folderState(r, "b"); fa.State != FolderFailed || fb.State != FolderDone || fb.Stored != 3 {
			t.Errorf("folders = %+v", r.Folders)
		}
	})
	t.Run("only missing folders", func(t *testing.T) {
		srv := imapfake.New(t)
		e := newEnv(t, srv, 1<<20)
		r := e.backup(t.Context(), e.account(srv, sel("gone")))
		expectState(t, r, StateFailed, imapx.CodeFolderMissing)
	})
}

func TestDeletedOnServerStaysInArchive(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	uid := srv.Append("archive", mail("keep"), time.Now())
	srv.Append("archive", mail("other"), time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	srv.Remove("archive", uid)
	srv.Append("archive", mail("new"), time.Now())
	e.backup(t.Context(), acc)
	if e.count("SELECT count(*) FROM messages WHERE message_id = 'keep@example.com'") != 1 ||
		e.count("SELECT count(*) FROM locations l JOIN messages m ON m.id = l.message_id WHERE m.message_id = 'keep@example.com'") != 1 ||
		e.count("SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'keep'") != 1 {
		t.Error("message deleted on the server is gone from the archive")
	}
	var sha string
	e.db.QueryRow("SELECT sha256 FROM messages WHERE message_id = 'keep@example.com'").Scan(&sha)
	if f, err := e.blobs.Open(sha); err != nil {
		t.Errorf("file: %v", err)
	} else {
		f.Close()
	}
}

// blockingServer has n small messages and then one whose body blocks until
// release is closed; started receives once the blocking body begins.
func blockingServer(t *testing.T, n int) (srv *imapfake.Server, started chan struct{}, release func()) {
	srv = imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range n {
		srv.Append("archive", mail(fmt.Sprint(i)), time.Now())
	}
	started = make(chan struct{}, 1)
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	body := mail("blocking")
	srv.AppendGenerated("archive", int64(len(body)), func(w io.Writer) error {
		w.Write(body[:10])
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		_, err := w.Write(body[10:])
		return err
	})
	srv.Append("archive", mail("after"), time.Now())
	return srv, started, release
}

// TestConnectionChangeDuringRunKeepsStateReset: a run still talking to the
// old server must not write its watermark back after the account was
// pointed at another server, or that server's messages up to the old UID
// (same UIDVALIDITY) would be skipped.
func TestConnectionChangeDuringRunKeepsStateReset(t *testing.T) {
	srv, started, release := blockingServer(t, 1)
	other := imapfake.New(t)
	other.AddFolder("archive", 1)
	for i := range 3 {
		other.Append("archive", mail(fmt.Sprintf("new-%d", i)), time.Now())
	}
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	done := make(chan Run)
	go func() { done <- e.backup(context.WithoutCancel(t.Context()), acc) }()
	<-started
	host, port := other.Addr()
	pw := imapfake.DefaultPassword
	in := accounts.Input{Name: "Moved", Host: host, Port: port, Username: imapfake.DefaultUser, Password: &pw, Folders: sel("archive")}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
		t.Fatal(err)
	}
	release()
	<-done
	if n := e.count("SELECT count(*) FROM folder_state"); n != 0 {
		t.Fatalf("the old run wrote %d folder_state rows after the change", n)
	}

	e.engine.Dialer.RootCAs = other.RootCAs()
	r := e.backup(t.Context(), acc)
	if r.Stored != 3 {
		t.Errorf("new server: %+v, want all 3 stored", r.Counters)
	}
}

func TestCancelMidRunIsInterruptedAndResumes(t *testing.T) {
	srv, started, release := blockingServer(t, 2)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan Run)
	go func() { done <- e.backup(ctx, acc) }()
	<-started
	cancel()
	r := <-done
	release()

	expectState(t, r, StateInterrupted, "")
	// The two messages before the blocking one may or may not have been
	// committed before the cancel; the blocking one never is.
	if r.Stored > 2 || r.FinishedAt == nil || folderState(r, "archive").ErrorCode != CodeInterrupted {
		t.Errorf("interrupted run %+v %+v", r.Counters, r.Folders)
	}
	e.checkFilesMatchRows()
	before := r.Stored

	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if before+r.Stored != 4 || r.Duplicates != 0 || e.count("SELECT count(*) FROM messages") != 4 || e.count("SELECT count(*) FROM locations") != 4 {
		t.Errorf("resumed run %+v after %d", r.Counters, before)
	}
	e.checkFilesMatchRows()
}

// checkFilesMatchRows asserts that every row has its file and every file
// its row (no half-stored message).
func (e *env) checkFilesMatchRows() {
	e.t.Helper()
	rows, err := e.db.Query("SELECT sha256 FROM messages")
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]bool{}
	for rows.Next() {
		var sha string
		rows.Scan(&sha)
		want[sha] = true
		if f, err := e.blobs.Open(sha); err != nil {
			e.t.Errorf("row without a valid file: %v", err)
		} else {
			f.Close()
		}
	}
	files, _ := filepath.Glob(filepath.Join(e.dataDir, "messages", "*", "*", "*.eml"))
	for _, f := range files {
		if !want[strings.TrimSuffix(filepath.Base(f), ".eml")] {
			e.t.Errorf("file without a row: %s", filepath.Base(f))
		}
	}
	staged, _ := os.ReadDir(filepath.Join(e.dataDir, "tmp"))
	if len(staged) != 0 {
		e.t.Errorf("staging files left: %d", len(staged))
	}
}

func TestMarkInterruptedAtStartup(t *testing.T) {
	srv := imapfake.New(t)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("INBOX"))
	stale := &Run{ID: uuid.NewString(), AccountID: acc, UserID: userID, Trigger: TriggerManual, State: StateRunning, StartedAt: time.Now()}
	e.runs.Create(t.Context(), stale)
	e.runs.StartFolder(t.Context(), stale.ID, "INBOX", 0, FolderRunning, "")

	n, err := e.runs.MarkInterrupted(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("MarkInterrupted = %d, %v", n, err)
	}
	got, _ := e.runs.Get(t.Context(), userID, stale.ID)
	if got.State != StateInterrupted || got.FinishedAt == nil || got.Folders[0].ErrorCode != CodeInterrupted {
		t.Errorf("stale run = %+v", got)
	}

	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	var wg sync.WaitGroup
	m.Bind(t.Context(), &wg)
	if _, err := m.Start(t.Context(), userID, acc, TriggerManual); err != nil {
		t.Errorf("new backup after an interrupted one: %v", err)
	}
	wg.Wait()
}

func TestManager(t *testing.T) {
	srv, started, release := blockingServer(t, 1)
	e := newEnv(t, srv, 1<<20)
	busy := e.account(srv, sel("archive"))
	idle := e.account(srv, sel("INBOX"))
	disabled := e.account(srv, sel("INBOX"))
	e.db.Exec("UPDATE accounts SET enabled = 0 WHERE id = ?", disabled)
	imported, _ := e.accounts.FindOrCreateImport(t.Context(), userID, "Mailstore")

	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	if _, err := m.Start(t.Context(), userID, busy, TriggerManual); err != ErrNotStarted {
		t.Errorf("unbound Start = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	m.Bind(ctx, &wg)

	runID, err := m.Start(t.Context(), userID, busy, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if state, id := m.Active(busy); state != ActivityRunning || id != runID {
		t.Errorf("Active = %s %s", state, id)
	}
	if _, err := m.Start(t.Context(), userID, busy, TriggerManual); err != ErrRunning {
		t.Errorf("second Start = %v", err)
	}
	if _, err := m.Start(t.Context(), userID, disabled, TriggerManual); err != ErrDisabled {
		t.Errorf("disabled = %v", err)
	}
	if _, err := m.Start(t.Context(), userID, imported.ID, TriggerManual); err != ErrNotIMAP {
		t.Errorf("import = %v", err)
	}
	if _, err := m.Start(t.Context(), userID, uuid.NewString(), TriggerManual); err == nil {
		t.Error("unknown account started")
	}
	queued, err := m.StartAll(t.Context(), userID, TriggerAll)
	if err != nil || !slices.Equal(queued, []string{idle}) {
		t.Errorf("StartAll = %v, %v; want only %s", queued, err, idle)
	}

	release()
	wg.Wait()
	if !m.Busy(busy) && m.Busy(idle) {
		t.Error("idle account still busy")
	}
	runs, _ := e.runs.ListByAccount(t.Context(), userID, idle, 10)
	if len(runs) != 1 || runs[0].Trigger != TriggerAll || runs[0].State != StateSucceeded {
		t.Errorf("queued account runs = %+v", runs)
	}
	got, _ := e.runs.Get(t.Context(), userID, runID)
	if got.State != StateSucceeded || got.Stored != 3 {
		t.Errorf("busy run = %s %+v", got.State, got.Counters)
	}
}

// TestStartDuringShutdown: a shutdown that begins while Start writes the
// run row must not leave a run started after the server stopped waiting.
func TestStartDuringShutdown(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))
	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	m.Bind(ctx, &wg)
	m.afterNewRun = cancel

	if id, err := m.Start(t.Context(), userID, acc, TriggerManual); err == nil {
		t.Errorf("Start during shutdown started run %s", id)
	}
	wg.Wait()
	if len(srv.Commands()) != 0 {
		t.Errorf("a run connected after shutdown: %v", srv.Commands())
	}
	if state, _ := m.Active(acc); state != ActivityIdle {
		t.Errorf("account left %s", state)
	}
	if n := e.count("SELECT count(*) FROM runs WHERE state = ?", StateInterrupted); n != 1 {
		t.Errorf("interrupted runs = %d, want 1", n)
	}
}

func TestScheduler(t *testing.T) {
	srv, started, release := blockingServer(t, 0)
	e := newEnv(t, srv, 1<<20)
	busy := e.account(srv, sel("archive"))
	other := e.account(srv, sel("INBOX"))
	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	m.Bind(ctx, &wg)
	if _, err := m.Start(t.Context(), userID, busy, TriggerManual); err != nil {
		t.Fatal(err)
	}
	<-started

	users := func(context.Context) ([]string, error) { return []string{userID}, nil }
	NewScheduler(m, users, 50*time.Millisecond, slog.New(slog.DiscardHandler)).Start(ctx, &wg)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.count("SELECT count(*) FROM runs WHERE account_id = ? AND trigger = 'schedule' AND state = 'succeeded'", other) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.count("SELECT count(*) FROM runs WHERE account_id = ? AND trigger = 'schedule'", other) < 2 {
		t.Error("scheduler did not back up the idle account repeatedly")
	}
	if e.count("SELECT count(*) FROM runs WHERE account_id = ?", busy) != 1 {
		t.Error("scheduler started a second run of the busy account")
	}
	release()
	cancel()
	wg.Wait()
}

func TestRunHistoryIsPruned(t *testing.T) {
	srv := imapfake.New(t)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("INBOX"))
	e.backup(t.Context(), acc)
	var first string
	e.db.QueryRow("SELECT id FROM runs").Scan(&first)
	for i := range KeepRuns + 4 {
		e.db.Exec("INSERT INTO runs (id, account_id, user_id, trigger, state, started_at, finished_at) VALUES (?, ?, ?, 'manual', 'succeeded', ?, ?)",
			uuid.NewString(), acc, userID, 1000+i, 1000+i)
	}
	if err := e.runs.Prune(t.Context(), acc, KeepRuns); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM runs WHERE account_id = ?", acc); n != KeepRuns {
		t.Errorf("runs = %d", n)
	}
	if e.count("SELECT count(*) FROM runs WHERE id = ?", first) != 1 {
		t.Error("newest run pruned")
	}
}

func TestLogsCarryNoPrivateData(t *testing.T) {
	const user, password = "canary-user@example.com", "canary-password"
	srv := imapfake.New(t, imapfake.WithUser(user, password))
	srv.AddFolder("canary-folder", 1)
	srv.Append("canary-folder", []byte("From: canary-sender@example.com\r\nSubject: canary-subject\r\n\r\ncanary-body\r\n"), time.Now())
	e := newEnv(t, srv, 1<<20)
	host, port := srv.Addr()
	pw := password
	in := accounts.Input{Name: "canary-account", Host: host, Port: port, Username: user, Password: &pw, Folders: sel("canary-folder", "canary-missing")}
	in.Validate(true)
	acc, _ := e.accounts.Create(t.Context(), userID, in)

	r := e.backup(t.Context(), acc.ID)
	if r.Stored != 1 {
		t.Fatalf("run = %+v", r)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, r.ID) {
		t.Errorf("logs do not mention the run: %s", logs)
	}
	for _, canary := range []string{"canary", host + ":", imapfake.ServerText} {
		if strings.Contains(logs, canary) {
			t.Errorf("logs contain %q:\n%s", canary, logs)
		}
	}
}

func TestStartAllSkipsMailboxesWithoutFolders(t *testing.T) {
	srv := imapfake.New(t)
	e := newEnv(t, srv, 1<<20)
	normal := e.account(srv, sel("INBOX"))
	empty := e.account(srv, nil)
	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	var wg sync.WaitGroup
	m.Bind(t.Context(), &wg)

	queued, err := m.StartAll(t.Context(), userID, TriggerAll)
	if err != nil || !slices.Equal(queued, []string{normal}) {
		t.Fatalf("StartAll = %v, %v; want only %s", queued, err, normal)
	}
	wg.Wait()
	if n := e.count("SELECT count(*) FROM runs WHERE account_id = ?", empty); n != 0 {
		t.Errorf("folderless mailbox has %d runs", n)
	}
	if state, _ := m.Active(empty); state != ActivityIdle {
		t.Errorf("folderless mailbox is %s", state)
	}
	if n := e.count("SELECT count(*) FROM runs WHERE account_id = ? AND trigger = 'all'", normal); n != 1 {
		t.Errorf("normal mailbox has %d all runs, want 1", n)
	}
}

func TestSchedulerSkipsMailboxesWithoutFolders(t *testing.T) {
	srv := imapfake.New(t)
	e := newEnv(t, srv, 1<<20)
	normal := e.account(srv, sel("INBOX"))
	empty := e.account(srv, nil)
	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	m.Bind(ctx, &wg)

	users := func(context.Context) ([]string, error) { return []string{userID}, nil }
	NewScheduler(m, users, 50*time.Millisecond, slog.New(slog.DiscardHandler)).Start(ctx, &wg)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.count("SELECT count(*) FROM runs WHERE account_id = ? AND trigger = 'schedule' AND state = 'succeeded'", normal) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.count("SELECT count(*) FROM runs WHERE account_id = ? AND trigger = 'schedule'", normal) < 2 {
		t.Error("scheduler did not back up the mailbox with folders repeatedly")
	}
	cancel()
	wg.Wait()
	if n := e.count("SELECT count(*) FROM runs WHERE account_id = ?", empty); n != 0 {
		t.Errorf("scheduler started %d runs of a folderless mailbox", n)
	}
}

func TestRunQueuedSkipsAccountWithoutFolders(t *testing.T) {
	srv := imapfake.New(t)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("INBOX"))
	m := NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	m.active[acc] = activity{state: ActivityQueued}
	if _, err := e.db.Exec("UPDATE accounts SET folders_json = '[]' WHERE id = ?", acc); err != nil {
		t.Fatal(err)
	}

	m.runQueued(t.Context(), userID, acc, TriggerAll)
	if n := e.count("SELECT count(*) FROM runs WHERE account_id = ?", acc); n != 0 {
		t.Errorf("runs = %d, want 0", n)
	}
	if m.Busy(acc) {
		t.Error("account still reserved")
	}
	if len(srv.Commands()) != 0 {
		t.Errorf("connected: %v", srv.Commands())
	}
}

// TestConnGuardIgnoresHostCase: editing only the case of the host (which
// keeps the sync state) must not make a running backup lose its writes.
func TestConnGuardIgnoresHostCase(t *testing.T) {
	srv, started, release := blockingServer(t, 1)
	e := newEnv(t, srv, 1<<20)
	acc := e.accountAt(srv, "localhost", sel("archive"))

	done := make(chan Run)
	go func() { done <- e.backup(context.WithoutCancel(t.Context()), acc) }()
	<-started
	_, port := srv.Addr()
	in := accounts.Input{Name: "Mail", Host: "LOCALHOST", Port: port, Username: imapfake.DefaultUser, Folders: sel("archive")}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
		t.Fatal(err)
	}
	release()
	r := <-done
	expectState(t, r, StateSucceeded, "")
	if n := e.count("SELECT last_uid FROM folder_state WHERE account_id = ?", acc); n != 3 {
		t.Errorf("last_uid = %d, want 3", n)
	}
	fetches := srv.BodyFetches()
	r = e.backup(t.Context(), acc)
	if folderState(r, "archive").State != FolderUnchanged || srv.BodyFetches() != fetches || r.Stored != 0 {
		t.Errorf("second run: %+v", r.Counters)
	}
}

func TestConnGuardIsASCIIOnly(t *testing.T) {
	e := newEnv(t, nil, 1<<20)
	for _, c := range []struct {
		a, b string
		want int
	}{{"Imap.Example.COM", "imap.example.com", 1}, {"\u212a.example", "k.example", 0}} {
		var got int
		if err := e.db.QueryRow("SELECT lower(?) = lower(?)", c.a, c.b).Scan(&got); err != nil || got != c.want {
			t.Errorf("lower(%q) = lower(%q): %d (%v), want %d", c.a, c.b, got, err, c.want)
		}
	}
}
