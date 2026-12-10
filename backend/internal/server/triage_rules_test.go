package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
	"github.com/reusing-code/postfach/backend/internal/triage"
)

func rulesPath(accountID string) string { return "/api/v1/accounts/" + accountID + "/triage/rules" }

func TestTriageRulesCRUD(t *testing.T) {
	srv := imapfake.New(t)
	a := triageApp(t, srv, llmtest.New())
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, triageSettings))
	path := rulesPath(acc.ID)

	rec := a.request(t, http.MethodGet, path, token, "")
	expectStatus(t, rec, http.StatusOK)
	var list struct{ Items []triage.Rule }
	decode(t, rec, &list)
	if list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("empty list = %+v", list)
	}

	rec = a.request(t, http.MethodPost, path, token, `{"senderKind":"domain","sender":"@News.Example.com","subject":" Weekly ","copyTo":["paperless"],"disposition":"archive"}`)
	expectStatus(t, rec, http.StatusCreated)
	var r triage.Rule
	decode(t, rec, &r)
	if r.ID == "" || r.Sender != "news.example.com" || r.Subject != "Weekly" || !slices.Equal(r.CopyTo, []string{"paperless"}) || !r.Enabled || r.Hits != 0 || r.LastUsedAt != nil {
		t.Fatalf("created = %+v", r)
	}
	expectError(t, a.request(t, http.MethodPost, path, token, `{"senderKind":"domain","sender":"news.example.com","subject":"weekly","disposition":"keep"}`), http.StatusConflict, "rule_exists")
	expectError(t, a.request(t, http.MethodPost, path, token, `{"senderKind":"domain","sender":"x.org","copyTo":["nope"],"disposition":"keep"}`), http.StatusBadRequest, "unknown_target")
	expectError(t, a.request(t, http.MethodPost, path, token, `{"senderKind":"domain","sender":"x","disposition":"keep"}`), http.StatusBadRequest, "invalid_input")
	expectStatus(t, a.request(t, http.MethodPost, path, token, `{"senderKind":"domain","sender":"x.org","disposition":"keep","extra":1}`), http.StatusBadRequest)

	rec = a.request(t, http.MethodPut, path+"/"+r.ID, token, `{"senderKind":"address","sender":"bob@example.com","disposition":"trash","enabled":false}`)
	expectStatus(t, rec, http.StatusOK)
	decode(t, rec, &r)
	if r.SenderKind != "address" || r.Disposition != "trash" || r.Enabled || len(r.CopyTo) != 0 {
		t.Fatalf("updated = %+v", r)
	}
	expectStatus(t, a.request(t, http.MethodPut, path+"/not-a-uuid", token, `{}`), http.StatusBadRequest)
	expectError(t, a.request(t, http.MethodPut, path+"/00000000-0000-0000-0000-000000000000", token, `{"senderKind":"domain","sender":"x.org","disposition":"keep"}`), http.StatusNotFound, "not_found")

	// Another user sees nothing of the mailbox or its rules.
	_, other := a.register(t, "eve@example.com")
	expectError(t, a.request(t, http.MethodGet, path, other, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPost, path, other, `{"senderKind":"domain","sender":"x.org","disposition":"keep"}`), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPut, path+"/"+r.ID, other, `{"senderKind":"domain","sender":"x.org","disposition":"keep"}`), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodDelete, path+"/"+r.ID, other, ""), http.StatusNotFound, "not_found")

	expectStatus(t, a.request(t, http.MethodDelete, path+"/"+r.ID, token, ""), http.StatusNoContent)
	expectError(t, a.request(t, http.MethodDelete, path+"/"+r.ID, token, ""), http.StatusNotFound, "not_found")

}

func TestTriageRulesOfAnImportAreRefused(t *testing.T) {
	a := triageApp(t, imapfake.New(t), llmtest.New())
	user, token := a.register(t, "max@example.com")
	id := insertImportAccount(t, a, user.ID, "Old")
	expectError(t, a.request(t, http.MethodGet, rulesPath(id), token, ""), http.StatusConflict, "not_imap")
	expectError(t, a.request(t, http.MethodPost, rulesPath(id), token, `{"senderKind":"domain","sender":"x.org","disposition":"keep"}`), http.StatusConflict, "not_imap")
}

func TestTriageRulesLogNoPrivateData(t *testing.T) {
	srv := imapfake.New(t)
	logs, logger := captureLogs()
	a := triageApp(t, srv, llmtest.New(), withLogger(logger))
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, triageSettings))
	path := rulesPath(acc.ID)
	srv.Append("INBOX", []byte("From: canary-sender@canary-domain.org\r\nSubject: canary-subject 1\r\n\r\nbody"), time.Now())

	var errorBodies []string
	for _, body := range []string{
		`{"senderKind":"address","sender":"canary-sender@canary-domain.org","subject":"canary-subject","disposition":"keep"}`,
		`{"senderKind":"address","sender":"canary-sender@canary-domain.org","subject":"canary-subject","disposition":"keep"}`,
		`{"senderKind":"address","sender":"canary-sender","subject":"canary-subject","disposition":"keep"}`,
		`{"senderKind":"domain","sender":"canary-domain","disposition":"keep"}`,
		`{"senderKind":"domain","sender":"canary-domain.org","subject":"canary-subject` + strings.Repeat("x", 200) + `","disposition":"keep"}`,
		`{"senderKind":"domain","sender":"canary-domain.org","copyTo":["canary-key"],"disposition":"keep"}`,
		`{"senderKind":"domain","sender":"canary-domain.org","disposition":"canary-disposition"}`,
	} {
		if rec := a.request(t, http.MethodPost, path, token, body); rec.Code >= 400 {
			errorBodies = append(errorBodies, rec.Body.String())
		}
	}
	if len(errorBodies) != 6 {
		t.Fatalf("error responses = %d, want 6", len(errorBodies))
	}
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/"+acc.ID+"/triage", token, "")
	expectStatus(t, rec, http.StatusOK)
	var p triage.Proposal
	decode(t, rec, &p)
	if len(p.Items) != 1 || p.Items[0].Source != triage.SourceRule {
		t.Fatalf("proposal = %+v", p)
	}
	out := logs.String()
	if !strings.Contains(out, "triage rule created") || !strings.Contains(out, "rule_matched=1") {
		t.Errorf("no log lines for the rule and the proposal:\n%s", out)
	}
	metrics := a.request(t, http.MethodGet, "/metrics", "", "").Body.String()
	for _, canary := range []string{"canary-sender", "canary-domain", "canary-subject", "canary-key", "canary-disposition"} {
		if strings.Contains(out, canary) {
			t.Errorf("log contains %q", canary)
		}
		if strings.Contains(metrics, canary) {
			t.Errorf("metrics contain %q", canary)
		}
		for _, b := range errorBodies {
			if strings.Contains(b, canary) {
				t.Errorf("error response %s contains %q", b, canary)
			}
		}
	}
}
