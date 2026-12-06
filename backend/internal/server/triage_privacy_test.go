package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
)

func TestTriageLogsNoPrivateData(t *testing.T) {
	canaries := []string{"canary-sender", "canary-subject", "canary-body", "canary-attachment", "canary-paperless-folder",
		"canary-kontor-folder", "canary-kontor-label", "canary-trash-folder", "canary-llm-answer", "canary-llm-error", "canary-archive-folder"}
	srv := imapfake.New(t, imapfake.WithUser("canary-user@example.com", "canary-password"))
	srv.AddFolder("canary-trash-folder", 4)
	raw := "From: canary-sender <canary-sender@example.com>\r\nSubject: canary-subject\r\nDate: Mon, 02 Jun 2025 10:00:00 +0000\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
		"--M\r\nContent-Type: text/plain\r\n\r\ncanary-body\r\n--M\r\nContent-Type: application/pdf; name=\"canary-attachment.pdf\"\r\nContent-Disposition: attachment; filename=\"canary-attachment.pdf\"\r\n\r\nzz\r\n--M--\r\n"
	srv.Append("INBOX", []byte(raw), time.Now())

	fake := llmtest.New()
	calls := 0
	fake.Func = func(req llm.Request) (json.RawMessage, error) {
		calls++
		switch calls {
		case 1: // echoes canaries in every field: all must be rejected, never logged
			return json.RawMessage(`{"items":[{"id":1,"copy_to":["canary-llm-answer"],"disposition":"canary-llm-answer","reason":"canary-llm-answer"}]}`), nil
		case 2:
			return nil, fmt.Errorf("canary-llm-error: %w", llm.ErrInvalidOutput)
		}
		return nil, fmt.Errorf("canary-llm-error: %w", &llm.APIError{StatusCode: 500})
	}
	logs, logger := captureLogs()
	a := triageApp(t, srv, fake, withLogger(logger))
	_, token := a.register(t, "max@example.com")
	host, port := srv.Addr()
	body := fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"username":"canary-user@example.com","password":"canary-password",`+
		`"triage":{"paperlessFolder":"canary-paperless-folder","kontorFolders":[{"label":"canary-kontor-label","folder":"canary-kontor-folder"}],"archivePattern":"canary-archive-folder/{year}","trashFolder":"canary-trash-folder"}}`, host, port)
	acc := a.createAccount(t, token, body)
	path := "/api/v1/accounts/" + acc.ID + "/triage"

	// Successful proposals show the user their own mail; only error
	// responses must be free of mailbox data, and no response may echo the
	// LLM's answers or errors.
	var errorBodies, allBodies []string
	record := func(rec *httptest.ResponseRecorder) {
		allBodies = append(allBodies, rec.Body.String())
		if rec.Code != http.StatusOK {
			errorBodies = append(errorBodies, rec.Body.String())
		}
	}
	rec := a.request(t, http.MethodPost, path, token, "")
	expectStatus(t, rec, http.StatusOK)
	record(rec)
	for _, other := range []struct{ method, path, token, body string }{
		{http.MethodPost, path, token, ""},
		{http.MethodPost, path + "?q=canary-subject", token, `{"afterUid":0}`},
		{http.MethodPost, "/api/v1/accounts/00000000-0000-0000-0000-000000000000/triage", token, ""},
		{http.MethodPost, path, "", ""},
		{http.MethodPost, path, token, `{"canary-body":1}`},
	} {
		record(a.request(t, other.method, other.path, other.token, other.body))
	}
	wrong := a.createAccount(t, token, strings.Replace(body, "canary-password", "wrong-canary-password", 1))
	rec = a.request(t, http.MethodPost, "/api/v1/accounts/"+wrong.ID+"/triage", token, "")
	expectError(t, rec, http.StatusUnprocessableEntity, "auth_failed")
	record(rec)
	metrics := a.request(t, http.MethodGet, "/metrics", "", "").Body.String()

	out := logs.String()
	if !strings.Contains(out, "triage proposed") || !strings.Contains(out, acc.ID) {
		t.Errorf("no triage log line:\n%s", out)
	}
	for _, canary := range append(canaries, "canary-user", "canary-password", imapfake.ServerText) {
		if strings.Contains(out, canary) {
			t.Errorf("logs contain %q:\n%s", canary, out)
		}
		if strings.Contains(metrics, canary) {
			t.Errorf("metrics contain %q", canary)
		}
		for _, r := range errorBodies {
			if strings.Contains(r, canary) {
				t.Errorf("an error response contains %q: %s", canary, r)
			}
		}
	}
	for _, canary := range []string{"canary-llm-answer", "canary-llm-error"} {
		for _, r := range allBodies {
			if strings.Contains(r, canary) {
				t.Errorf("a response contains %q: %s", canary, r)
			}
		}
	}
	if len(errorBodies) < 4 {
		t.Errorf("only %d error responses were checked", len(errorBodies))
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "/triage") && strings.Contains(line, "?") {
			t.Errorf("access log has a query string: %s", line)
		}
	}
}
