package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

type testRun struct {
	ID            string `json:"id"`
	AccountID     string `json:"accountId"`
	Trigger       string `json:"trigger"`
	State         string `json:"state"`
	ErrorCode     string `json:"errorCode"`
	CurrentFolder string `json:"currentFolder"`
	Stored        int    `json:"stored"`
	Seen          int    `json:"seen"`
	Folders       []struct {
		Folder string `json:"folder"`
		State  string `json:"state"`
	} `json:"folders"`
}

func (a *testApp) waitRun(t *testing.T, token, runID string) testRun {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec := a.request(t, http.MethodGet, "/api/v1/runs/"+runID, token, "")
		expectStatus(t, rec, http.StatusOK)
		var r testRun
		decode(t, rec, &r)
		if r.State != "running" && a.backupIdle(t, token, r.AccountID) {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s still running (state %s)", runID, r.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// backupIdle: the manager has released the account, so metrics are
// recorded and a new backup may start.
func (a *testApp) backupIdle(t *testing.T, token, accountID string) bool {
	t.Helper()
	rec := a.request(t, http.MethodGet, "/api/v1/accounts/"+accountID, token, "")
	if rec.Code == http.StatusNotFound {
		return true
	}
	expectStatus(t, rec, http.StatusOK)
	var acc struct {
		Backup *struct {
			State string `json:"state"`
		} `json:"backup"`
	}
	decode(t, rec, &acc)
	return acc.Backup == nil || acc.Backup.State == "idle"
}

func (a *testApp) startBackup(t *testing.T, token, accountID string) string {
	t.Helper()
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+accountID+"/backup", token, "")
	expectStatus(t, rec, http.StatusAccepted)
	var resp struct {
		RunID string `json:"runId"`
	}
	decode(t, rec, &resp)
	return resp.RunID
}

func selectFolders(folders ...string) string {
	parts := make([]string, len(folders))
	for i, f := range folders {
		parts[i] = fmt.Sprintf(`{"name":%q,"includeSubfolders":false}`, f)
	}
	return `,"folders":[` + strings.Join(parts, ",") + `]`
}

// gate makes the next message's body block until it is opened.
func gate(t *testing.T, srv *imapfake.Server, folder string) (started chan struct{}, open func()) {
	started = make(chan struct{}, 1)
	ch := make(chan struct{})
	var once sync.Once
	open = func() { once.Do(func() { close(ch) }) }
	t.Cleanup(open)
	body := []byte("Subject: gated\r\n\r\nbody\r\n")
	srv.AppendGenerated(folder, int64(len(body)), func(w io.Writer) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ch
		_, err := w.Write(body)
		return err
	})
	return started, open
}

func TestBackupAPI(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	for i := range 3 {
		srv.Append("archive", []byte(fmt.Sprintf("Subject: %d\r\n\r\nbody %d\r\n", i, i)), time.Now())
	}
	started, open := gate(t, srv, "archive")
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, selectFolders("archive")))
	disabled := a.createAccount(t, token, accountBody(srv, "Off", imapfake.DefaultPassword, `,"enabled":false`))

	runID := a.startBackup(t, token, acc.ID)
	<-started
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/backup", token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+disabled.ID+"/backup", token, ""), http.StatusConflict, "account_disabled")

	rec := a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, token, "")
	var withBackup struct {
		Backup struct {
			State string `json:"state"`
			RunID string `json:"runId"`
		} `json:"backup"`
	}
	decode(t, rec, &withBackup)
	if withBackup.Backup.State != "running" || withBackup.Backup.RunID != runID {
		t.Errorf("account backup = %+v", withBackup.Backup)
	}
	rec = a.request(t, http.MethodGet, "/api/v1/runs/"+runID, token, "")
	var running testRun
	decode(t, rec, &running)
	if running.State != "running" || running.CurrentFolder != "archive" {
		t.Errorf("running run = %+v", running)
	}

	open()
	r := a.waitRun(t, token, runID)
	if r.State != "succeeded" || r.Stored != 4 || r.Trigger != "manual" || len(r.Folders) != 1 || r.Folders[0].State != "done" {
		t.Errorf("finished run = %+v", r)
	}

	second := a.startBackup(t, token, acc.ID)
	a.waitRun(t, token, second)
	rec = a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID+"/runs", token, "")
	expectStatus(t, rec, http.StatusOK)
	var list struct {
		Items []testRun `json:"items"`
	}
	decode(t, rec, &list)
	if len(list.Items) != 2 || list.Items[0].ID != second || list.Items[1].ID != runID {
		t.Errorf("history = %+v", list.Items)
	}

	rec = a.request(t, http.MethodGet, "/api/v1/accounts", token, "")
	var accounts struct {
		Items []struct {
			ID      string                 `json:"id"`
			Backup  struct{ State string } `json:"backup"`
			LastRun *testRun               `json:"lastRun"`
		} `json:"items"`
	}
	decode(t, rec, &accounts)
	for _, item := range accounts.Items {
		switch item.ID {
		case acc.ID:
			if item.Backup.State != "idle" || item.LastRun == nil || item.LastRun.ID != second {
				t.Errorf("account = %+v", item)
			}
		case disabled.ID:
			if item.LastRun != nil {
				t.Errorf("disabled account has a last run: %+v", item.LastRun)
			}
		}
	}
	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusNoContent)
}

func TestBackupAllSkipsMailboxesWithoutFolders(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "a@example.com")
	withFolders := a.createAccount(t, token, accountBody(srv, "With", imapfake.DefaultPassword, selectFolders("INBOX")))
	empty := a.createAccount(t, token, accountBody(srv, "Empty", imapfake.DefaultPassword, `,"folders":[]`))

	rec := a.request(t, http.MethodPost, "/api/v1/backup", token, "")
	expectStatus(t, rec, http.StatusAccepted)
	var resp struct {
		Queued []string `json:"queued"`
	}
	decode(t, rec, &resp)
	if len(resp.Queued) != 1 || resp.Queued[0] != withFolders.ID {
		t.Fatalf("queued = %v, want only %s", resp.Queued, withFolders.ID)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.count(t, "SELECT count(*) FROM runs WHERE account_id = ? AND state <> 'running'", withFolders.ID) < 1 || !a.backupIdle(t, token, withFolders.ID) {
		if time.Now().After(deadline) {
			t.Fatal("run did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := a.count(t, "SELECT count(*) FROM runs WHERE account_id = ?", empty.ID); n != 0 {
		t.Errorf("folderless mailbox has %d runs", n)
	}

	r := a.waitRun(t, token, a.startBackup(t, token, empty.ID))
	if r.State != "failed" || r.ErrorCode != "no_folders" {
		t.Errorf("manual run = %s %s, want failed no_folders", r.State, r.ErrorCode)
	}
}

func TestBackupAllAndIsolation(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, tokenA := a.register(t, "a@example.com")
	_, tokenB := a.register(t, "b@example.com")
	one := a.createAccount(t, tokenA, accountBody(srv, "One", imapfake.DefaultPassword, selectFolders("INBOX")))
	two := a.createAccount(t, tokenA, accountBody(srv, "Two", imapfake.DefaultPassword, selectFolders("INBOX")))
	a.createAccount(t, tokenA, accountBody(srv, "Off", imapfake.DefaultPassword, `,"enabled":false`))
	imported := insertImportAccount(t, a, user.ID, "Mailstore")

	rec := a.request(t, http.MethodPost, "/api/v1/backup", tokenA, "")
	expectStatus(t, rec, http.StatusAccepted)
	var resp struct {
		Queued []string `json:"queued"`
	}
	decode(t, rec, &resp)
	if len(resp.Queued) != 2 || !strings.Contains(strings.Join(resp.Queued, ","), one.ID) || !strings.Contains(strings.Join(resp.Queued, ","), two.ID) {
		t.Fatalf("queued = %v", resp.Queued)
	}
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+imported+"/backup", tokenA, ""), http.StatusConflict, "not_imap")
	rec = a.request(t, http.MethodGet, "/api/v1/accounts/"+imported+"/runs", tokenA, "")
	expectStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("import account runs = %s", rec.Body.String())
	}

	var runID string
	deadline := time.Now().Add(10 * time.Second)
	for runID == "" || a.count(t, "SELECT count(*) FROM runs WHERE state = 'running'") > 0 || a.count(t, "SELECT count(*) FROM runs") < 2 {
		if time.Now().After(deadline) {
			t.Fatal("runs did not finish")
		}
		time.Sleep(10 * time.Millisecond)
		a.db.QueryRow("SELECT id FROM runs WHERE account_id = ?", one.ID).Scan(&runID)
	}

	expectError(t, a.request(t, http.MethodGet, "/api/v1/runs/"+runID, tokenB, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+one.ID+"/runs", tokenB, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+one.ID+"/backup", tokenB, ""), http.StatusNotFound, "not_found")
	rec = a.request(t, http.MethodPost, "/api/v1/backup", tokenB, "")
	expectStatus(t, rec, http.StatusAccepted)
	if strings.TrimSpace(rec.Body.String()) != `{"queued":[]}` {
		t.Errorf("B queued = %s", rec.Body.String())
	}
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/runs/"+runID, tokenA, ""), http.StatusOK)
}

func TestBackupMetricsAndLogs(t *testing.T) {
	const username, password = "canary-login@example.com", "canary-secret"
	srv := imapfake.New(t, imapfake.WithUser(username, password))
	srv.AddFolder("canary-folder", 1)
	srv.Append("canary-folder", []byte("From: canary-from@example.com\r\nSubject: canary-subject\r\n\r\ncanary-body\r\n"), time.Now())
	logs, logger := captureLogs()
	a := newIMAPApp(t, srv, withLogger(logger))
	_, token := a.register(t, "max@example.com")
	host, port := srv.Addr()
	acc := a.createAccount(t, token, fmt.Sprintf(`{"name":"canary-account","host":%q,"port":%d,"username":%q,"password":%q,"folders":[{"name":"canary-folder"}]}`,
		host, port, username, password))

	r := a.waitRun(t, token, a.startBackup(t, token, acc.ID))
	if r.State != "succeeded" || r.Stored != 1 {
		t.Fatalf("run = %+v", r)
	}
	body := a.request(t, http.MethodGet, "/metrics", "", "").Body.String()
	for _, want := range []string{`postfach_backup_runs_total{outcome="succeeded"} 1`, `postfach_backup_messages_total{result="stored"} 1`, "postfach_backup_bytes_total", "postfach_backup_run_duration_seconds_count 1", "postfach_archive_messages 1"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	for _, canary := range []string{"canary", host} {
		if strings.Contains(body, canary) {
			t.Errorf("metrics contain %q", canary)
		}
		if strings.Contains(logs.String(), canary) {
			t.Errorf("logs contain %q:\n%s", canary, logs.String())
		}
	}
}

func TestBackupIntervalOffByDefault(t *testing.T) {
	srv := imapfake.New(t)
	logs, logger := captureLogs()
	a := newIMAPApp(t, srv, withLogger(logger))
	_, token := a.register(t, "max@example.com")
	a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	time.Sleep(50 * time.Millisecond)
	if a.count(t, "SELECT count(*) FROM runs") != 0 || strings.Contains(logs.String(), "scheduled backups enabled") {
		t.Error("a backup ran without BACKUP_INTERVAL")
	}
}

func TestRunsLeftRunningAreInterruptedAtStartup(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	a.db.Exec("INSERT INTO runs (id, account_id, user_id, trigger, state, started_at) VALUES ('11111111-1111-1111-1111-111111111111', ?, ?, 'manual', 'running', 0)", acc.ID, user.ID)

	if _, err := New(a.cfg, slog.New(slog.DiscardHandler), a.db).buildApp(); err != nil {
		t.Fatal(err)
	}
	if a.count(t, "SELECT count(*) FROM runs WHERE state = 'interrupted'") != 1 {
		t.Error("stale run not marked interrupted")
	}
}
