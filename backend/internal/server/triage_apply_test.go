package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
	"github.com/reusing-code/postfach/backend/internal/triage"
)

func applyBody(items string) string { return `{"items":[` + items + `]}` }

const archiveItem = `{"uid":1,"uidValidity":1,"copyTo":["paperless"],"disposition":"archive"}`

func applyPath(id string) string { return "/api/v1/accounts/" + id + "/triage/apply" }

func tableCount(t *testing.T, a *testApp, table string) int {
	t.Helper()
	return a.count(t, "SELECT count(*) FROM "+table)
}

func TestTriageApplyFlowRunsAndMetrics(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("Trash", 3, imap.MailboxAttrTrash)
	for range 3 {
		srv.Append("INBOX", []byte("From: a@example.com\r\nSubject: x\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\n\r\nbody"), time.Now())
	}
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, triageSettings))

	rec := a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem+`,{"uid":2,"uidValidity":1,"copyTo":[],"disposition":"trash"},{"uid":3,"uidValidity":9,"copyTo":["paperless"],"disposition":"keep"}`))
	expectStatus(t, rec, http.StatusOK)
	var res triage.ApplyResult
	decode(t, rec, &res)
	if res.State != "succeeded" || res.Counts.Archive != 1 || res.Counts.Trash != 1 || res.Counts.Copies != 1 || res.Counts.Stale != 1 ||
		len(res.Items) != 3 || res.Items[2].Result != "stale" || res.Items[2].Code != "uidvalidity_changed" {
		t.Fatalf("result = %+v", res)
	}
	if got := srv.UIDs("INBOX"); len(got) != 1 || got[0] != 3 {
		t.Errorf("inbox = %v", got)
	}

	rec = a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID+"/triage/runs", token, "")
	expectStatus(t, rec, http.StatusOK)
	var list struct {
		Items []triage.RunInfo `json:"items"`
	}
	decode(t, rec, &list)
	if len(list.Items) != 1 || list.Items[0].ID != res.RunID || list.Items[0].Counts != res.Counts || list.Items[0].State != "succeeded" {
		t.Errorf("runs = %+v", list.Items)
	}

	metrics := a.request(t, http.MethodGet, "/metrics", "", "").Body.String()
	for _, want := range []string{
		`postfach_triage_actions_total{action="archive",result="applied"} 1`,
		`postfach_triage_actions_total{action="trash",result="applied"} 1`,
		`postfach_triage_actions_total{action="keep",result="stale"} 1`,
		`postfach_triage_actions_total{action="copy",result="applied"} 1`,
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}

// The copy targets live in a second, disabled mailbox: the apply stages the
// mail and appends it there over its own connection.
func TestTriageApplyIntoACopyMailbox(t *testing.T) {
	srv := imapfake.New(t)
	raw := []byte("From: a@example.com\r\nSubject: x\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\n\r\nbody")
	date := time.Date(2025, 6, 2, 10, 0, 0, 0, time.UTC)
	srv.Append("INBOX", raw, date)
	dst := imapfake.New(t, imapfake.WithMode(imapfake.Plain))
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "max@example.com")
	copies := a.createAccount(t, token, accountBody(dst, "Copies", imapfake.DefaultPassword, `,"security":"none","enabled":false`))
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword,
		`,"triage":{"paperlessFolder":"Paperless","copyAccountId":"`+copies.ID+`"}`))

	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	var p triage.Proposal
	decode(t, rec, &p)
	if p.CopyAccount == nil || p.CopyAccount.ID != copies.ID || len(p.Targets) != 1 {
		t.Fatalf("proposal copy account %+v targets %+v", p.CopyAccount, p.Targets)
	}

	rec = a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem))
	expectStatus(t, rec, http.StatusOK)
	var res triage.ApplyResult
	decode(t, rec, &res)
	if res.State != "succeeded" || res.Counts.Archive != 1 || res.Counts.Copies != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got := dst.UIDs("Paperless"); len(got) != 1 || string(dst.Body("Paperless", got[0])) != string(raw) ||
		!dst.InternalDate("Paperless", got[0]).Equal(date) || len(dst.Flags("Paperless", got[0])) != 0 {
		t.Errorf("copy mailbox Paperless = %v", got)
	}
	if srv.HasFolder("Paperless") || len(srv.UIDs("INBOX")) != 0 {
		t.Errorf("triaged mailbox: Paperless %v inbox %v", srv.HasFolder("Paperless"), srv.UIDs("INBOX"))
	}
	if n := a.count(t, "SELECT count(*) FROM triage_items WHERE remote_copies = 'paperless'"); n != 1 {
		t.Errorf("remote copies logged: %d", n)
	}
}

func TestTriageApplyErrors(t *testing.T) {
	srv := imapfake.New(t)
	srv.Append("INBOX", []byte("Subject: x\r\n\r\nbody"), time.Now())
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "a@example.com")
	_, other := a.register(t, "b@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	disabled := a.createAccount(t, token, accountBody(srv, "Off", imapfake.DefaultPassword, `,"enabled":false`))
	wrong := a.createAccount(t, token, accountBody(srv, "Wrong", "wrong-password", ""))
	owner, ownerToken := a.register(t, "d@example.com")
	imp := insertImportAccount(t, a, owner.ID, "Mailstore")

	body := applyBody(archiveItem)
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), other, body), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPost, applyPath(uuid.NewString()), token, body), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPost, applyPath(imp), ownerToken, body), http.StatusConflict, "not_imap")
	expectError(t, a.request(t, http.MethodPost, applyPath(disabled.ID), token, body), http.StatusConflict, "account_disabled")
	rec := a.request(t, http.MethodPost, applyPath(wrong.ID), token, body)
	expectError(t, rec, http.StatusUnprocessableEntity, "auth_failed")
	if strings.Contains(rec.Body.String(), imapfake.ServerText) {
		t.Errorf("server text in %s", rec.Body)
	}
	for _, b := range map[string]string{
		"empty list":      `{"items":[]}`,
		"bad disposition": applyBody(`{"uid":1,"uidValidity":1,"copyTo":[],"disposition":"purge"}`),
		"keep no copy":    applyBody(`{"uid":1,"uidValidity":1,"copyTo":[],"disposition":"keep"}`),
		"duplicate":       applyBody(archiveItem + "," + archiveItem),
	} {
		expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, b), http.StatusBadRequest, "invalid_input")
	}
	expectStatus(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, `{"items":[{"nope":1}]}`), http.StatusBadRequest)
	expectStatus(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, ""), http.StatusBadRequest)
	expectError(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID+"/triage/runs", other, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), "", body), http.StatusUnauthorized, "")
	if tableCount(t, a, "triage_runs") != 0 {
		t.Error("a refused apply left a run")
	}
}

func TestTriageApplyUnsupportedServerStillProposes(t *testing.T) {
	srv := imapfake.New(t, imapfake.WithoutMove(), imapfake.WithoutUIDPlus())
	srv.Append("INBOX", []byte("Subject: x\r\n\r\nbody"), time.Now())
	fake := llmtest.New()
	answerKeep(fake)
	a := triageApp(t, srv, fake)
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))

	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	var p triage.Proposal
	decode(t, rec, &p)
	if p.CanApply || len(p.Items) != 1 {
		t.Errorf("proposal = %+v", p)
	}
	before := len(srv.Calls())
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem)), http.StatusConflict, "apply_unsupported")
	for _, c := range srv.Calls()[before:] {
		switch c.Verb {
		case "LOGIN", "LIST":
		default:
			t.Errorf("command before refusing: %+v", c)
		}
	}
}

func TestTriageApplyIsExclusiveWithBackups(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	started, open := gate(t, srv, "archive")
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, selectFolders("archive")))

	runID := a.startBackup(t, token, acc.ID)
	<-started
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem)), http.StatusConflict, "backup_running")
	open()
	a.waitRun(t, token, runID)

	// The inbox message of the apply blocks while its structure is read.
	started2, open2 := gate(t, srv, "INBOX")
	done := make(chan int, 1)
	go func() {
		done <- a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(`{"uid":1,"uidValidity":1,"copyTo":[],"disposition":"archive"}`)).Code
	}()
	<-started2
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/backup", token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem)), http.StatusConflict, "backup_running")
	open2()
	if code := <-done; code != http.StatusOK {
		t.Errorf("apply = %d", code)
	}
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/backup", token, ""), http.StatusAccepted)
}

func TestTriageApplyNeverTouchesTheArchive(t *testing.T) {
	srv := imapfake.New(t)
	for i := range 3 {
		srv.Append("INBOX", []byte(fmt.Sprintf("From: a@example.com\r\nSubject: s%d\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\n\r\nbody %d", i, i)), time.Now())
	}
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, selectFolders("INBOX")))
	a.waitRun(t, token, a.startBackup(t, token, acc.ID))
	counts := func() [3]int {
		return [3]int{tableCount(t, a, "messages"), tableCount(t, a, "locations"), tableCount(t, a, "folder_state")}
	}
	before := counts()
	if before[0] != 3 || before[1] != 3 {
		t.Fatalf("archive before = %v", before)
	}
	rec := a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem+`,{"uid":2,"uidValidity":1,"copyTo":[],"disposition":"trash"}`))
	expectStatus(t, rec, http.StatusOK)
	if after := counts(); after != before {
		t.Errorf("archive tables changed: %v -> %v", before, after)
	}
}

func TestTriageApplyAfterShutdownIs503(t *testing.T) {
	srv := imapfake.New(t)
	srv.Append("INBOX", []byte("Subject: x\r\n\r\nbody"), time.Now())
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	a.cancel()
	expectError(t, a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(archiveItem)), http.StatusServiceUnavailable, "shutting_down")
}

func TestTriageRunsLeftRunningAreInterruptedAtStartup(t *testing.T) {
	srv := imapfake.New(t)
	a := triageApp(t, srv, llmtest.New())
	user, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	a.db.Exec("INSERT INTO triage_runs (id, account_id, user_id, state, started_at) VALUES ('11111111-1111-1111-1111-111111111111', ?, ?, 'running', 0)", acc.ID, user.ID)
	if _, err := New(a.cfg, slog.New(slog.DiscardHandler), a.db).buildApp(); err != nil {
		t.Fatal(err)
	}
	if a.count(t, "SELECT count(*) FROM triage_runs WHERE state = 'interrupted'") != 1 {
		t.Error("stale triage run not marked interrupted")
	}
}

func TestTriageProposeAndApplyLogNoPrivateData(t *testing.T) {
	canaries := []string{"canary-sender", "canary-subject", "canary-body", "canary-attachment", "canary-paperless-folder",
		"canary-kontor-folder", "canary-kontor-label", "canary-trash-folder", "canary-archive-folder", "canary-llm-answer"}
	srv := imapfake.New(t, imapfake.WithUser("canary-user@example.com", "canary-password"))
	srv.AddFolder("canary-trash-folder", 4)
	raw := "From: canary-sender <canary-sender@example.com>\r\nSubject: canary-subject\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
		"--M\r\nContent-Type: text/plain\r\n\r\ncanary-body\r\n--M\r\nContent-Type: application/pdf; name=\"canary-attachment.pdf\"\r\nContent-Disposition: attachment; filename=\"canary-attachment.pdf\"\r\n\r\nzz\r\n--M--\r\n"
	for range 2 {
		srv.Append("INBOX", []byte(raw), time.Now())
	}
	fake := llmtest.New()
	fake.Func = func(req llm.Request) (json.RawMessage, error) {
		return json.RawMessage(`{"items":[{"id":1,"copy_to":["paperless"],"disposition":"archive","reason":"invoice"},{"id":2,"copy_to":[],"disposition":"canary-llm-answer","reason":"other"}]}`), nil
	}
	logs, logger := captureLogs()
	a := triageApp(t, srv, fake, withLogger(logger))
	_, token := a.register(t, "max@example.com")
	host, port := srv.Addr()
	acc := a.createAccount(t, token, fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"username":"canary-user@example.com","password":"canary-password",`+
		`"triage":{"paperlessFolder":"canary-paperless-folder","kontorFolders":[{"label":"canary-kontor-label","folder":"canary-kontor-folder"}],"archivePattern":"canary-archive-folder/{year}","trashFolder":"canary-trash-folder"}}`, host, port))

	var errorBodies []string
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	rec = a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(
		`{"uid":1,"uidValidity":1,"copyTo":["paperless"],"disposition":"archive"},{"uid":2,"uidValidity":1,"copyTo":[],"disposition":"trash"}`))
	expectStatus(t, rec, http.StatusOK)
	runs := a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID+"/triage/runs?q=canary-subject", token, "")
	expectStatus(t, runs, http.StatusOK)
	for _, b := range []string{
		applyBody(`{"uid":1,"uidValidity":1,"copyTo":[],"disposition":"canary-body"}`),
		`{"canary-subject":1}`,
		applyBody(`{"uid":1,"uidValidity":1,"copyTo":["canary-kontor-folder"],"disposition":"keep"}`),
	} {
		rec := a.request(t, http.MethodPost, applyPath(acc.ID), token, b)
		errorBodies = append(errorBodies, rec.Body.String())
	}
	errorBodies = append(errorBodies, a.request(t, http.MethodPost, applyPath(acc.ID), "", applyBody(archiveItem)).Body.String())
	metrics := a.request(t, http.MethodGet, "/metrics", "", "").Body.String()

	var dump strings.Builder
	for _, q := range []string{"SELECT * FROM triage_items", "SELECT id, account_id, user_id, state, error_code FROM triage_runs"} {
		rows, err := a.db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			fmt.Fprintln(&dump, vals...)
		}
		rows.Close()
	}
	out := logs.String()
	for _, want := range []string{"triage proposed", "triage applied"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q log line:\n%s", want, out)
		}
	}
	for _, canary := range append(canaries, "canary-user", "canary-password", imapfake.ServerText) {
		for where, text := range map[string]string{"log": out, "metrics": metrics, "item rows": dump.String(), "error responses": strings.Join(errorBodies, "\n")} {
			if strings.Contains(text, canary) {
				t.Errorf("%s contain %q", where, canary)
			}
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "/triage") && strings.Contains(line, "?") {
			t.Errorf("access log has a query string: %s", line)
		}
	}
	if strings.TrimSpace(dump.String()) == "" {
		t.Error("no rows were dumped")
	}
}
