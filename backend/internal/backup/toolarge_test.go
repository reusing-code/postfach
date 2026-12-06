package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

const (
	limit = 1 << 20
	big   = 2 << 20
)

func bigMail(subject string, size int) []byte {
	return append([]byte(fmt.Sprintf("Subject: %s\r\nMessage-ID: <%s@example.com>\r\n\r\n", subject, subject)), bytes.Repeat([]byte("x"), size)...)
}

func commandsSince(srv *imapfake.Server, n int) []string { return srv.Commands()[n:] }

func expectNoFetchCommands(t *testing.T, cmds []string) {
	t.Helper()
	for _, c := range cmds {
		if strings.Contains(c, "UID SEARCH") || strings.Contains(c, "UID FETCH") {
			t.Errorf("unexpected command %q in %v", c, cmds)
		}
	}
}

type failureRow struct {
	code     string
	size     int64
	attempts int
	givenUp  bool
}

func (e *env) failures() []failureRow {
	e.t.Helper()
	rows, err := e.db.Query("SELECT code, size, attempts, given_up FROM sync_failures ORDER BY uid")
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []failureRow
	for rows.Next() {
		var r failureRow
		if err := rows.Scan(&r.code, &r.size, &r.attempts, &r.givenUp); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func tooLargeServer(t *testing.T) (*imapfake.Server, uint32) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", mail("small1"), time.Now())
	uid := srv.Append("archive", bigMail("big", big), time.Now())
	srv.Append("archive", mail("small2"), time.Now())
	return srv, uid
}

func TestTooLargeIsRememberedAndFetchedAfterRaisingTheLimit(t *testing.T) {
	srv, bigUID := tooLargeServer(t)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 1 || r.Stored != 2 || len(r.Issues) != 1 {
		t.Fatalf("run 1: %+v %+v", r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0] != (failureRow{code: IssueTooLarge, size: int64(len(bigMail("big", big)))}) {
		t.Fatalf("failures = %+v", got)
	}

	fetches, cmds := srv.BodyFetches(), len(srv.Commands())
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if got := folderState(r, "archive").State; got != FolderUnchanged {
		t.Errorf("run 2 folder state = %s", got)
	}
	if srv.BodyFetches() != fetches || r.Skipped != 0 || len(r.Issues) != 0 || r.Seen != 0 {
		t.Errorf("run 2: counters %+v issues %+v", r.Counters, r.Issues)
	}
	expectNoFetchCommands(t, commandsSince(srv, cmds))

	e.engine.MaxSize = 4 << 20
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Fetched != 1 || r.Stored != 1 || r.Seen != 1 || r.Skipped != 0 || r.Failed != 0 || len(r.Issues) != 0 {
		t.Errorf("run 3: counters %+v issues %+v", r.Counters, r.Issues)
	}
	if srv.BodyFetches() != fetches+1 {
		t.Errorf("body fetches = %d, want %d", srv.BodyFetches(), fetches+1)
	}
	if n := e.count("SELECT count(*) FROM locations WHERE uid = ?", bigUID); n != 1 {
		t.Errorf("locations of the retried message = %d", n)
	}
	if n := e.count("SELECT count(*) FROM messages"); n != 3 {
		t.Errorf("messages = %d", n)
	}
	if n := e.count("SELECT last_uid FROM folder_state WHERE account_id = ?", acc); n != 3 {
		t.Errorf("last_uid = %d, want 3", n)
	}
	if got := e.failures(); len(got) != 0 {
		t.Errorf("failures kept: %+v", got)
	}
	e.checkFilesMatchRows()

	fetches = srv.BodyFetches()
	r = e.backup(t.Context(), acc)
	if got := folderState(r, "archive").State; got != FolderUnchanged || srv.BodyFetches() != fetches {
		t.Errorf("run 4: %s, %+v", got, r.Counters)
	}
}

func TestTooLargeLiarIsRememberedWithLimitPlusOne(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	liar := srv.Append("archive", bigMail("liar", big), time.Now())
	srv.SetReportedSize("archive", liar, 100)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	if r.Skipped != 1 || r.Fetched != 0 || len(r.Issues) != 1 {
		t.Fatalf("run 1: %+v %+v", r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0].size != limit+1 {
		t.Fatalf("failures = %+v, want size %d", got, limit+1)
	}
	fetches := srv.BodyFetches()
	r = e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches || folderState(r, "archive").State != FolderUnchanged {
		t.Errorf("run 2 fetched or was not unchanged: %+v", r.Counters)
	}

	e.engine.MaxSize = 1<<20 + 512<<10
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if srv.BodyFetches() != fetches+1 || r.Skipped != 0 || len(r.Issues) != 0 || r.Stored != 0 {
		t.Errorf("run 3 (still too small): fetches %d, %+v %+v", srv.BodyFetches()-fetches, r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0].size != e.engine.MaxSize+1 {
		t.Errorf("failures = %+v, want size %d", got, e.engine.MaxSize+1)
	}
	fetches = srv.BodyFetches()
	e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches {
		t.Error("run 4 fetched the body again")
	}

	e.engine.MaxSize = 4 << 20
	r = e.backup(t.Context(), acc)
	if r.Stored != 1 || r.Fetched != 1 {
		t.Errorf("run 5: %+v", r.Counters)
	}
	if n := e.count("SELECT count(*) FROM messages WHERE subject = 'liar'"); n != 1 {
		t.Errorf("liar stored %d times", n)
	}
}

func TestStillTooLargeAfterRaisingIsNotReReported(t *testing.T) {
	srv, _ := tooLargeServer(t)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	e.engine.MaxSize = 1<<20 + 512<<10
	fetches, cmds := srv.BodyFetches(), len(srv.Commands())
	r := e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches || r.Skipped != 0 || len(r.Issues) != 0 {
		t.Errorf("record over the limit was looked at: %+v", r.Counters)
	}
	expectNoFetchCommands(t, commandsSince(srv, cmds))

	if _, err := e.db.Exec("UPDATE sync_failures SET size = 100"); err != nil {
		t.Fatal(err)
	}
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 0 || len(r.Issues) != 0 || r.Seen != 1 || srv.BodyFetches() != fetches {
		t.Errorf("quiet retry: %+v %+v, fetches %d", r.Counters, r.Issues, srv.BodyFetches()-fetches)
	}
	if got := e.failures(); len(got) != 1 || got[0].size < big {
		t.Errorf("size not updated: %+v", got)
	}
}

func TestTooLargeRecordGoneOnServerIsRemoved(t *testing.T) {
	srv, bigUID := tooLargeServer(t)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	srv.Remove("archive", bigUID)
	e.engine.MaxSize = 4 << 20
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if got := e.failures(); len(got) != 0 {
		t.Errorf("failures = %+v", got)
	}
}

func TestTooLargeRetryDuplicateCounts(t *testing.T) {
	srv, _ := tooLargeServer(t)
	srv.AddFolder("other", 2)
	srv.Append("other", bigMail("big", big), time.Now())
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))
	other := e.account(srv, sel("other"))
	e.backup(t.Context(), acc)

	e.engine.MaxSize = 4 << 20
	if r := e.backup(t.Context(), other); r.Stored != 1 {
		t.Fatalf("other: %+v", r.Counters)
	}
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Duplicates != 1 || r.Stored != 0 || r.Fetched != 1 {
		t.Errorf("retry: %+v", r.Counters)
	}
	if got := e.failures(); len(got) != 0 {
		t.Errorf("failures = %+v", got)
	}
}

func TestRefusedAndTooLargeInOneFolder(t *testing.T) {
	srv, _ := tooLargeServer(t)
	refused := srv.Append("archive", mail("refused"), time.Now())
	srv.RefuseUID("archive", refused)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StatePartial, "")
	if r.Skipped != 1 || r.Failed != 1 {
		t.Fatalf("run 1: %+v", r.Counters)
	}
	e.engine.MaxSize = 4 << 20
	r = e.backup(t.Context(), acc)
	if r.Stored != 1 || r.Failed != 1 || r.Seen != 2 {
		t.Errorf("run 2: %+v %+v", r.Counters, r.Issues)
	}
	r = e.backup(t.Context(), acc)
	if r.Failed != 1 || len(r.Issues) != 1 || r.Issues[0].Code != IssueGivenUp {
		t.Errorf("run 3: %+v %+v", r.Counters, r.Issues)
	}
	got := e.failures()
	if len(got) != 1 || got[0].code != IssueFetchRefused || !got[0].givenUp {
		t.Errorf("failures = %+v", got)
	}
	if n := e.count("SELECT count(*) FROM messages WHERE subject = 'big'"); n != 1 {
		t.Errorf("big stored %d times", n)
	}
}

func TestTooLargeRecordFollowsRefusedRow(t *testing.T) {
	srv, bigUID := tooLargeServer(t)
	srv.RefuseUID("archive", bigUID)
	e := newEnv(t, srv, 4<<20)
	acc := e.account(srv, sel("archive"))
	if r := e.backup(t.Context(), acc); r.Failed != 1 {
		t.Fatalf("run 1: %+v", r.Counters)
	}
	e.engine.MaxSize = limit
	srv.AllowUID("archive", bigUID)
	r := e.backup(t.Context(), acc)
	if r.Skipped != 1 || len(r.Issues) != 1 || r.Issues[0].Code != IssueTooLarge {
		t.Errorf("run 2: %+v %+v", r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0].code != IssueTooLarge || got[0].attempts != 0 {
		t.Errorf("failures = %+v", got)
	}
}

func TestTooLargeRecordsAreDroppedWithTheirState(t *testing.T) {
	t.Run("uidvalidity", func(t *testing.T) {
		srv, _ := tooLargeServer(t)
		e := newEnv(t, srv, limit)
		acc := e.account(srv, sel("archive"))
		e.backup(t.Context(), acc)
		srv.SetUIDValidity("archive", 7)
		e.engine.MaxSize = 4 << 20
		e.backup(t.Context(), acc)
		if got := e.failures(); len(got) != 0 {
			t.Errorf("failures of the old validity kept: %+v", got)
		}
		if n := e.count("SELECT count(*) FROM messages WHERE subject = 'big'"); n != 1 {
			t.Errorf("big stored %d times after the re-read", n)
		}
	})

	t.Run("connection change", func(t *testing.T) {
		srv, _ := tooLargeServer(t)
		e := newEnv(t, srv, limit)
		acc := e.account(srv, sel("archive"))
		e.backup(t.Context(), acc)
		host, port := srv.Addr()
		pw := imapfake.DefaultPassword
		in := accounts.Input{Name: "Renamed", Host: host, Port: port, Username: imapfake.DefaultUser, Password: &pw, Folders: sel("archive")}
		if err := in.Validate(false); err != nil {
			t.Fatal(err)
		}
		if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
			t.Fatal(err)
		}
		if len(e.failures()) != 1 {
			t.Error("an unchanged connection dropped the record")
		}
		in.Username = "other-user"
		if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
			t.Fatal(err)
		}
		if n := e.count("SELECT count(*) FROM sync_failures"); n != 0 {
			t.Errorf("sync_failures = %d after a connection change", n)
		}
	})
}

func TestTooLargeWriteAfterConnectionChangeIsDropped(t *testing.T) {
	srv, started, release := blockingServer(t, 0)
	srv.Append("archive", bigMail("big", big), time.Now())
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))

	done := make(chan Run)
	go func() { done <- e.backup(context.WithoutCancel(t.Context()), acc) }()
	<-started
	host, port := srv.Addr()
	pw := imapfake.DefaultPassword
	in := accounts.Input{Name: "Moved", Host: host, Port: port, Username: "someone-else", Password: &pw, Folders: sel("archive")}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accounts.Update(t.Context(), userID, acc, in); err != nil {
		t.Fatal(err)
	}
	release()
	<-done
	if n := e.count("SELECT count(*) FROM sync_failures"); n != 0 {
		t.Errorf("the old run wrote %d sync_failures rows after the change", n)
	}
}

func TestTooLargeRetryLogsNoPrivateData(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("canary-folder", 1)
	srv.Append("canary-folder", append([]byte("Subject: canary-subject\r\n\r\n"), bytes.Repeat([]byte("x"), big)...), time.Now())
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("canary-folder"))

	runs := []Run{e.backup(t.Context(), acc)}
	e.engine.MaxSize = 1<<20 + 512<<10
	runs = append(runs, e.backup(t.Context(), acc))
	e.engine.MaxSize = 4 << 20
	runs = append(runs, e.backup(t.Context(), acc))
	if runs[2].Stored != 1 {
		t.Fatalf("retry run: %+v", runs[2].Counters)
	}
	host, _ := srv.Addr()
	for _, canary := range []string{"canary", host + ":", imapfake.ServerText} {
		if logs := e.logs.String(); strings.Contains(logs, canary) {
			t.Errorf("logs contain %q:\n%s", canary, logs)
		}
	}
	raw, err := json.Marshal(runs)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range []string{"canary-subject", "Subject:", "xxxx"} {
		if strings.Contains(string(raw), canary) {
			t.Errorf("runs contain %q", canary)
		}
	}
}

// TestTooLargeIsNotReReportedAfterAnInterruptedRun: the run that recorded the
// skip did not move the watermark past it (a lower UID was still pending), so
// the UID comes back through the new-UID scan; it must stay quiet.
func TestTooLargeIsNotReReportedAfterAnInterruptedRun(t *testing.T) {
	srv, started, release := blockingServer(t, 0)
	srv.Append("archive", bigMail("big", big), time.Now())
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan Run, 1)
	go func() { done <- e.backup(ctx, acc) }()
	<-started
	cancel()
	r := <-done
	release()
	expectState(t, r, StateInterrupted, "")
	if r.Skipped != 1 || len(r.Issues) != 1 {
		t.Fatalf("run 1: %+v %+v", r.Counters, r.Issues)
	}

	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 0 || len(r.Issues) != 0 {
		t.Errorf("run 2 reported the skip again: %+v %+v", r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0].code != IssueTooLarge {
		t.Errorf("failures = %+v", got)
	}
}

// TestRefusedAfterTooLargeResetsSize: a record that turns from too_large into
// fetch_refused must not keep the old size.
func TestRefusedAfterTooLargeResetsSize(t *testing.T) {
	srv, bigUID := tooLargeServer(t)
	e := newEnv(t, srv, limit)
	acc := e.account(srv, sel("archive"))
	e.backup(t.Context(), acc)

	srv.RefuseUID("archive", bigUID)
	e.engine.MaxSize = 4 << 20
	r := e.backup(t.Context(), acc)
	if r.Failed != 1 {
		t.Fatalf("run: %+v", r.Counters)
	}
	if got := e.failures(); len(got) != 1 || got[0].code != IssueFetchRefused || got[0].size != 0 {
		t.Errorf("failures = %+v, want fetch_refused with size 0", got)
	}
}

func exactMail(tag string, size int) []byte {
	head := []byte("Subject: " + tag + "\r\nMessage-ID: <" + tag + "@example.com>\r\n\r\n")
	return append(head, bytes.Repeat([]byte("x"), size-len(head))...)
}

// The limit itself is allowed; one byte more is skipped and becomes eligible
// again exactly when the limit reaches its size.
func TestTooLargeSizeBoundary(t *testing.T) {
	const max = 64 << 10
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	srv.Append("archive", exactMail("atlimit", max), time.Now())
	over := srv.Append("archive", exactMail("overlimit", max+1), time.Now())
	e := newEnv(t, srv, max)
	acc := e.account(srv, sel("archive"))

	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 1 || r.Skipped != 1 || len(r.Issues) != 1 || r.Issues[0].UID != over {
		t.Fatalf("run 1: %+v %+v", r.Counters, r.Issues)
	}
	if got := e.failures(); len(got) != 1 || got[0].size != max+1 {
		t.Fatalf("failures = %+v, want one record of size %d", got, max+1)
	}

	fetches := srv.BodyFetches()
	e.engine.MaxSize = max // unchanged limit: nothing to do
	r = e.backup(t.Context(), acc)
	if srv.BodyFetches() != fetches || r.Skipped != 0 || len(r.Issues) != 0 {
		t.Errorf("run 2: %+v %+v", r.Counters, r.Issues)
	}

	e.engine.MaxSize = max + 1
	r = e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Stored != 1 || r.Skipped != 0 || srv.BodyFetches() != fetches+1 {
		t.Errorf("run 3: %+v, fetches %d", r.Counters, srv.BodyFetches()-fetches)
	}
	if got := e.failures(); len(got) != 0 {
		t.Errorf("failures kept: %+v", got)
	}
}

// Lowering the limit again must neither drop stored messages nor create
// records for them.
func TestLoweringTheLimitKeepsStoredMessages(t *testing.T) {
	srv, _ := tooLargeServer(t)
	e := newEnv(t, srv, 4<<20)
	acc := e.account(srv, sel("archive"))
	expectState(t, e.backup(t.Context(), acc), StateSucceeded, "")

	e.engine.MaxSize = 1024
	srv.Append("archive", mail("later"), time.Now())
	r := e.backup(t.Context(), acc)
	expectState(t, r, StateSucceeded, "")
	if r.Skipped != 0 || e.count("SELECT count(*) FROM messages") != 4 || len(e.failures()) != 0 {
		t.Errorf("run: %+v, failures %+v", r.Counters, e.failures())
	}
}
