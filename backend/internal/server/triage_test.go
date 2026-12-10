package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
	"github.com/reusing-code/postfach/backend/internal/triage"
)

func triageApp(t *testing.T, srv *imapfake.Server, fake *llmtest.Fake, opts ...testOption) *testApp {
	t.Helper()
	return newIMAPApp(t, srv, append([]testOption{withServer(WithLLM(fake))}, opts...)...)
}

const triageSettings = `,"triage":{"paperlessFolder":"Paperless","kontorFolders":[{"label":"Kontor","folder":"Kontor"}]}`

func answerKeep(f *llmtest.Fake) {
	f.Func = func(req llm.Request) (json.RawMessage, error) {
		var in struct {
			Mails []struct {
				ID int `json:"id"`
			} `json:"mails"`
		}
		_ = json.Unmarshal([]byte(req.Input), &in)
		items := []map[string]any{}
		for _, m := range in.Mails {
			items = append(items, map[string]any{"id": m.ID, "copy_to": []string{"paperless"}, "disposition": "archive", "reason": "invoice"})
		}
		return json.Marshal(map[string]any{"items": items})
	}
}

func TestTriageProposeFlow(t *testing.T) {
	srv := imapfake.New(t)
	srv.Append("INBOX", []byte("From: Bob <bob@example.com>\r\nSubject: Invoice\r\nDate: Wed, 31 Dec 2025 23:30:00 -0500\r\n\r\nbody"), time.Now())
	fake := llmtest.New()
	answerKeep(fake)
	a := triageApp(t, srv, fake)
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, triageSettings))
	path := "/api/v1/accounts/" + acc.ID + "/triage"

	for _, body := range []string{"", `{}`, `{"afterUid":0}`} {
		rec := a.request(t, http.MethodPost, path, token, body)
		expectStatus(t, rec, http.StatusOK)
		var p triage.Proposal
		decode(t, rec, &p)
		if len(p.Items) != 1 || p.Items[0].Subject != "Invoice" || p.Items[0].Disposition != "archive" || p.Items[0].ArchiveFolder != "archive/2026" ||
			len(p.Items[0].CopyTo) != 1 || p.Items[0].CopyTo[0] != "paperless" || !p.CanApply || p.TrashFolder != nil || p.UIDValidity != 1 {
			t.Fatalf("body %q: proposal = %+v", body, p)
		}
	}
	expectStatus(t, a.request(t, http.MethodPost, path, token, `{"afterUid":1}`), http.StatusOK)
	expectStatus(t, a.request(t, http.MethodPost, path, token, `{"nope":1}`), http.StatusBadRequest)
	expectStatus(t, a.request(t, http.MethodPost, path, token, `{`), http.StatusBadRequest)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/not-a-uuid/triage", token, ""), http.StatusBadRequest)
}

func TestTriageEmptyInbox(t *testing.T) {
	srv := imapfake.New(t)
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestTriageErrors(t *testing.T) {
	srv := imapfake.New(t)
	fake := llmtest.New()
	answerKeep(fake)
	a := triageApp(t, srv, fake)
	_, token := a.register(t, "a@example.com")
	_, other := a.register(t, "b@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	disabled := a.createAccount(t, token, accountBody(srv, "Off", imapfake.DefaultPassword, `,"enabled":false`))
	wrong := a.createAccount(t, token, accountBody(srv, "Wrong", "wrong-password", ""))
	owner, ownerToken := a.register(t, "d@example.com")
	imp := insertImportAccount(t, a, owner.ID, "Mailstore")

	post := func(token, id string) *httptest.ResponseRecorder {
		return a.request(t, http.MethodPost, "/api/v1/accounts/"+id+"/triage", token, "")
	}
	expectError(t, post(other, acc.ID), http.StatusNotFound, "not_found")
	expectError(t, post(token, uuid.NewString()), http.StatusNotFound, "not_found")
	expectError(t, post(ownerToken, imp), http.StatusConflict, "not_imap")
	expectError(t, post(token, disabled.ID), http.StatusConflict, "account_disabled")
	rec := post(token, wrong.ID)
	expectError(t, rec, http.StatusUnprocessableEntity, "auth_failed")
	if strings.Contains(rec.Body.String(), imapfake.ServerText) {
		t.Errorf("server text in %s", rec.Body)
	}
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", "", ""), http.StatusUnauthorized, "")
}

func TestTriageWithoutLLMUsesRulesOnly(t *testing.T) {
	srv := imapfake.New(t)
	srv.Append("INBOX", []byte("From: shop@example.com\r\nSubject: Invoice\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\n\r\nruled body"), time.Now())
	srv.Append("INBOX", []byte("From: friend@example.org\r\nSubject: Hi\r\n\r\ncanary-unmatched-body"), time.Now())
	logs, logger := captureLogs()
	a := newIMAPApp(t, srv, withLogger(logger))
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, triageSettings))
	expectStatus(t, a.request(t, http.MethodPost, rulesPath(acc.ID), token, `{"senderKind":"domain","sender":"example.com","copyTo":["paperless"],"disposition":"archive"}`), http.StatusCreated)

	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	var p triage.Proposal
	decode(t, rec, &p)
	if len(p.Items) != 2 || p.LLMError != "" {
		t.Fatalf("proposal = %+v", p)
	}
	ruled, rest := p.Items[0], p.Items[1]
	if ruled.Source != triage.SourceRule || ruled.Disposition != "archive" || len(ruled.CopyTo) != 1 || ruled.ArchiveFolder != "archive/2025" {
		t.Errorf("ruled item = %+v", ruled)
	}
	if rest.Source != triage.SourceNone || rest.Disposition != "keep" || rest.Reason != triage.ReasonNoRule || len(rest.CopyTo) != 0 {
		t.Errorf("unmatched item = %+v", rest)
	}
	if strings.Contains(srv.Wire(), "canary-unmatched-body") {
		t.Error("an excerpt was read without an LLM")
	}
	if !strings.Contains(logs.String(), "llm_calls=0") {
		t.Errorf("log:\n%s", logs.String())
	}

	rec = a.request(t, http.MethodPost, applyPath(acc.ID), token, applyBody(fmt.Sprintf(`{"uid":%d,"uidValidity":%d,"copyTo":["paperless"],"disposition":"archive"}`, ruled.UID, p.UIDValidity)))
	expectStatus(t, rec, http.StatusOK)
	var res triage.ApplyResult
	decode(t, rec, &res)
	if res.State != triage.RunSucceeded || res.Items[0].Result != triage.ResultApplied {
		t.Errorf("apply = %+v", res)
	}
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID+"/triage/runs", token, ""), http.StatusOK)
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+uuid.NewString()+"/triage", token, ""), http.StatusNotFound, "not_found")
}

func TestTriageIsExclusiveWithBackupsAndItself(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("archive", 1)
	started, open := gate(t, srv, "archive")
	srv.Append("INBOX", []byte("Subject: x\r\n\r\nbody"), time.Now())
	fake := llmtest.New()
	answerKeep(fake)
	a := triageApp(t, srv, fake)
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, selectFolders("archive")))
	path := "/api/v1/accounts/" + acc.ID + "/triage"

	runID := a.startBackup(t, token, acc.ID)
	<-started
	expectError(t, a.request(t, http.MethodPost, path, token, ""), http.StatusConflict, "backup_running")
	open()
	a.waitRun(t, token, runID)

	release := make(chan struct{})
	inLLM := make(chan struct{}, 1)
	var calls atomic.Int32
	inner := fake.Func
	fake.Func = func(req llm.Request) (json.RawMessage, error) {
		if calls.Add(1) == 1 {
			inLLM <- struct{}{}
			<-release
		}
		return inner(req)
	}
	done := make(chan int, 1)
	go func() { done <- a.request(t, http.MethodPost, path, token, "").Code }()
	<-inLLM
	expectError(t, a.request(t, http.MethodPost, path, token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/backup", token, ""), http.StatusConflict, "backup_running")
	expectError(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusConflict, "backup_running")
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Errorf("first propose = %d", code)
	}
	expectStatus(t, a.request(t, http.MethodPost, path, token, ""), http.StatusOK)
}

func TestTriageLLMFailureIs200(t *testing.T) {
	srv := imapfake.New(t)
	srv.Append("INBOX", []byte("Subject: x\r\n\r\nbody"), time.Now())
	fake := llmtest.New()
	fake.Func = func(llm.Request) (json.RawMessage, error) {
		return nil, fmt.Errorf("canary-upstream-text: %w", &llm.APIError{StatusCode: 500})
	}
	a := triageApp(t, srv, fake)
	_, token := a.register(t, "a@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	var p triage.Proposal
	decode(t, rec, &p)
	if p.LLMError != "llm_failed" || len(p.Items) != 1 || p.Items[0].Disposition != "keep" || strings.Contains(rec.Body.String(), "canary-upstream") {
		t.Errorf("proposal = %s", rec.Body)
	}
}
