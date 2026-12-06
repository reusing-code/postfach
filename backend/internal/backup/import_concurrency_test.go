package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/importer"
)

const imports = 200

// TestImportRunsNextToABackup: import-eml is a separate process with its own
// connection to the same database file; it must not collide with a running
// backup, and a message both hold is stored once with two locations.
func TestImportRunsNextToABackup(t *testing.T) {
	srv, started, release := blockingServer(t, 3)
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("archive"))

	dir := t.TempDir()
	for i := range imports {
		name := filepath.Join(dir, fmt.Sprintf("imp-%d.eml", i))
		if err := os.WriteFile(name, mail(fmt.Sprintf("imp-%d", i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "shared.eml"), mail("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	importDB, err := db.Open(t.Context(), filepath.Join(e.dataDir, "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { importDB.Close() })
	importBlobs, err := blobstore.New(e.dataDir, blobstore.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}

	backupDone := make(chan Run, 1)
	go func() { backupDone <- e.backup(context.WithoutCancel(t.Context()), acc) }()
	<-started

	type importResult struct {
		sum importer.Summary
		err error
	}
	importDone := make(chan importResult, 1)
	var out bytes.Buffer
	go func() {
		sum, err := importer.Run(t.Context(), importDB, importBlobs, importer.Options{
			UserEmail: "max@example.com", Label: "Mailstore", Dir: dir, MaxSize: 1 << 20, Out: &out,
		})
		importDone <- importResult{sum, err}
	}()
	// Hold the backup at its gate until the import has written, so both
	// write to the database at the same time.
	deadline := time.Now().Add(10 * time.Second)
	for e.count("SELECT count(*) FROM locations l JOIN accounts a ON a.id = l.account_id WHERE a.kind = 'import'") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the import did not start writing")
		}
		time.Sleep(time.Millisecond)
	}
	release()

	r := <-backupDone
	imp := <-importDone
	expectState(t, r, StateSucceeded, "")
	if r.Failed != 0 || r.Stored+r.Duplicates != 5 {
		t.Errorf("backup counters %+v", r.Counters)
	}
	if imp.err != nil || imp.sum.Failed != 0 || imp.sum.Files != imports+1 || imp.sum.Stored+imp.sum.Duplicates != imports+1 {
		t.Errorf("import %+v, %v, output %q", imp.sum, imp.err, out.String())
	}
	if n := e.count("SELECT count(*) FROM messages"); n != 5+imports {
		t.Errorf("messages = %d, want %d", n, 5+imports)
	}
	if n := e.count(`SELECT count(*) FROM locations l JOIN messages m ON m.id = l.message_id WHERE m.message_id = '0@example.com'`); n != 2 {
		t.Errorf("locations of the shared message = %d, want 2", n)
	}
	if n := e.count(`SELECT count(DISTINCT a.kind) FROM locations l JOIN messages m ON m.id = l.message_id JOIN accounts a ON a.id = l.account_id WHERE m.message_id = '0@example.com'`); n != 2 {
		t.Errorf("the shared message is held by %d account kinds, want imap and import", n)
	}
	logs := e.logs.String() + out.String()
	for _, bad := range []string{"database is locked", "SQLITE_BUSY"} {
		if strings.Contains(logs, bad) {
			t.Errorf("output contains %q", bad)
		}
	}
	expectNoStagingFiles(t, e)
}
