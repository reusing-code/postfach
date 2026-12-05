package server

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

type messageDetail struct {
	ID        int64  `json:"id"`
	MessageID string `json:"messageId"`
	Subject   string `json:"subject"`
	From      struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"from"`
	To        []struct{ Address string } `json:"to"`
	Broken    bool                       `json:"broken"`
	Locations []struct {
		AccountName string `json:"accountName"`
		Kind        string `json:"kind"`
		Folder      string `json:"folder"`
		UID         uint32 `json:"uid"`
	} `json:"locations"`
	Attachments []struct {
		PartID      string `json:"partId"`
		FileName    string `json:"fileName"`
		ContentType string `json:"contentType"`
		Inline      bool   `json:"inline"`
	} `json:"attachments"`
	Text                 string `json:"text"`
	HTML                 string `json:"html"`
	RemoteContentBlocked int    `json:"remoteContentBlocked"`
}

// messageID returns the row ID of the message with this sha.
func (a *testApp) messageByFile(t *testing.T, file string) int64 {
	t.Helper()
	var id int64
	sha := strings.TrimSuffix(filepath.Base(file), ".eml")
	if err := a.db.QueryRow("SELECT id FROM messages WHERE sha256 = ?", sha).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (a *testApp) detail(t *testing.T, token string, id int64, query string) messageDetail {
	t.Helper()
	rec := a.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d%s", id, query), token, "")
	expectStatus(t, rec, http.StatusOK)
	var d messageDetail
	decode(t, rec, &d)
	return d
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "mailparse", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type messageEnv struct {
	*testApp
	token, userID, accountID string
	uid                      *uint32
}

func newMessageEnv(t *testing.T) messageEnv {
	a := newTestApp(t, withConfig(func(c *config.Config) { c.Registration = config.RegistrationOpen }))
	user, token := a.register(t, "max@example.com")
	return messageEnv{testApp: a, token: token, userID: user.ID, accountID: insertImportAccount(t, a, user.ID, "Mailstore"), uid: new(uint32)}
}

func (e messageEnv) add(t *testing.T, raw string) int64 {
	t.Helper()
	*e.uid++
	return e.messageByFile(t, e.ingest(t, e.userID, e.accountID, "Inbox", *e.uid, raw))
}

func TestMessageDetailFixtures(t *testing.T) {
	e := newMessageEnv(t)
	tests := []struct {
		file, subject, text, html string
		attachments               []string
	}{
		{"plain-utf8.eml", "Grüße aus München", "schöne Grüße", "", nil},
		{"latin1-qp.eml", "Änderung der Bestellung", "grün", "", nil},
		{"html-only-base64.eml", "Newsletter", "", "Newsletter &amp; Angebote", nil},
		{"alternative.eml", "Alternative", "Plain version", "HTML version", nil},
		{"mixed-pdf.eml", "Rechnung 2025-11", "Anbei die Rechnung", "Anbei die Rechnung", []string{"2:rechnung.pdf"}},
		{"nested-rfc822.eml", "Fwd: Original", "See the forwarded message", "", []string{"2.2:data.csv", "2:Original.eml"}},
		{"rfc2231-filename.eml", "Rechnung", "see attachment", "", []string{"2:Rechnung März.pdf"}},
		{"missing-boundary.eml", "Broken", "brokenmarker", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			d := e.detail(t, e.token, e.add(t, fixture(t, tt.file)), "")
			if d.Subject != tt.subject || !strings.Contains(d.Text, tt.text) || !strings.Contains(d.HTML, tt.html) {
				t.Errorf("detail = subject %q text %q html %q", d.Subject, d.Text, d.HTML)
			}
			var got []string
			for _, a := range d.Attachments {
				got = append(got, a.PartID+":"+a.FileName)
			}
			if strings.Join(got, ",") != strings.Join(tt.attachments, ",") {
				t.Errorf("attachments = %v, want %v", got, tt.attachments)
			}
			if len(d.Locations) != 1 || d.Locations[0].Kind != "import" || d.Locations[0].Folder != "Inbox" {
				t.Errorf("locations = %+v", d.Locations)
			}
		})
	}
	d := e.detail(t, e.token, e.add(t, fixture(t, "missing-boundary.eml")+"x"), "")
	if !d.Broken {
		t.Error("broken message not marked")
	}
}

const htmlMail = "From: news@example.com\r\nSubject: HTML\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=R\r\n\r\n" +
	"--R\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
	`<p onclick="steal()">Hello</p><script>alert(1)</script><img src="https://tracker.example/p.gif"><img src="http://plain.example/x.png">` +
	`<img src="cid:logo@x"><a href="https://example.com">link</a><iframe src="https://evil.example"></iframe>` + "\r\n" +
	"--R\r\nContent-Type: image/png\r\nContent-ID: <logo@x>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n--R--\r\n"

func TestMessageHTMLIsSanitised(t *testing.T) {
	e := newMessageEnv(t)
	id := e.add(t, htmlMail)
	d := e.detail(t, e.token, id, "")
	for _, bad := range []string{"<script", "onclick", "steal", "tracker.example", "plain.example", "iframe", "evil.example"} {
		if strings.Contains(d.HTML, bad) {
			t.Errorf("html contains %q: %s", bad, d.HTML)
		}
	}
	if d.RemoteContentBlocked != 2 || !strings.Contains(d.HTML, `src="data:image/png;base64,iVBORw0KGgo="`) ||
		!strings.Contains(d.HTML, `target="_blank" rel="noopener noreferrer"`) {
		t.Errorf("html = %s (blocked %d)", d.HTML, d.RemoteContentBlocked)
	}
	remote := e.detail(t, e.token, id, "?remote=1")
	if !strings.Contains(remote.HTML, `src="https://tracker.example/p.gif"`) || strings.Contains(remote.HTML, "plain.example") || remote.RemoteContentBlocked != 1 {
		t.Errorf("remote html = %s (blocked %d)", remote.HTML, remote.RemoteContentBlocked)
	}
}

const attachmentMail = "From: a@example.com\r\nSubject: Files\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
	"--B\r\nContent-Type: text/plain\r\n\r\nsee files\r\n" +
	"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"rechnung.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERi0xLjQK\r\n" +
	"--B\r\nContent-Type: text/html\r\nContent-Disposition: attachment; filename=\"page.html\"\r\n\r\n<script>alert(1)</script>\r\n" +
	"--B\r\nContent-Type: image/svg+xml\r\nContent-Disposition: attachment; filename=\"../../evil \\\"x\\\".svg\"\r\n\r\n<svg onload=\"alert(1)\"/>\r\n--B--\r\n"

func TestAttachmentDownloads(t *testing.T) {
	e := newMessageEnv(t)
	id := e.add(t, attachmentMail)
	tests := []struct {
		part, contentType, fileName, body string
	}{
		{"2", "application/pdf", "rechnung.pdf", "%PDF-1.4\n"},
		{"3", "application/octet-stream", "page.html", "<script>alert(1)</script>"},
		{"4", "application/octet-stream", "evil x.svg", `<svg onload="alert(1)"/>`},
	}
	for _, tt := range tests {
		rec := e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d/attachments/%s", id, tt.part), e.token, "")
		expectStatus(t, rec, http.StatusOK)
		h := rec.Header()
		if h.Get("Content-Type") != tt.contentType || h.Get("X-Content-Type-Options") != "nosniff" ||
			h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" || h.Get("Cache-Control") != "private, no-store" {
			t.Errorf("part %s headers = %v", tt.part, h)
		}
		disp := h.Get("Content-Disposition")
		if !strings.HasPrefix(disp, "attachment;") || !strings.Contains(disp, tt.fileName) || strings.Contains(disp, "..") {
			t.Errorf("part %s disposition = %q", tt.part, disp)
		}
		if !strings.HasPrefix(rec.Body.String(), tt.body) {
			t.Errorf("part %s body = %q", tt.part, rec.Body.String())
		}
	}
	expectError(t, e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d/attachments/9", id), e.token, ""), http.StatusNotFound, "not_found")
	for _, bad := range []string{"x", "1..2", "-1", "1.a"} {
		expectStatus(t, e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d/attachments/%s", id, url.PathEscape(bad)), e.token, ""), http.StatusBadRequest)
	}
	expectStatus(t, e.request(t, http.MethodGet, "/api/v1/messages/abc", e.token, ""), http.StatusBadRequest)
	expectError(t, e.request(t, http.MethodGet, "/api/v1/messages/999999", e.token, ""), http.StatusNotFound, "not_found")
}

func TestRawDownloadAndCorruption(t *testing.T) {
	e := newMessageEnv(t)
	file := e.ingest(t, e.userID, e.accountID, "Inbox", 0, attachmentMail)
	id := e.messageByFile(t, file)

	rec := e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d/raw", id), e.token, "")
	expectStatus(t, rec, http.StatusOK)
	if rec.Body.String() != attachmentMail || rec.Header().Get("Content-Type") != "message/rfc822" ||
		rec.Header().Get("Content-Disposition") != fmt.Sprintf(`attachment; filename=message-%d.eml`, id) {
		t.Errorf("raw = %v %q", rec.Header(), rec.Body.String()[:20])
	}

	if err := os.WriteFile(file, []byte(strings.Replace(attachmentMail, "see files", "TAMPERED!", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/raw", "/attachments/2"} {
		rec := e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d%s", id, path), e.token, "")
		expectError(t, rec, http.StatusInternalServerError, "blob_corrupt")
		if strings.Contains(rec.Body.String(), "TAMPERED") || strings.Contains(rec.Body.String(), "see files") {
			t.Errorf("%s leaked content: %s", path, rec.Body.String())
		}
	}
	os.Remove(file)
	expectError(t, e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d", id), e.token, ""), http.StatusInternalServerError, "blob_missing")
}

func TestMessagesAreIsolatedPerUser(t *testing.T) {
	e := newMessageEnv(t)
	id := e.add(t, attachmentMail)
	_, tokenB := e.register(t, "b@example.com")
	for _, path := range []string{"", "/raw", "/attachments/2"} {
		expectError(t, e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d%s", id, path), tokenB, ""), http.StatusNotFound, "not_found")
	}
	expectStatus(t, e.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d", id), e.token, ""), http.StatusOK)
}

// TestFullFlowLogsNoPrivateData runs every private path once (sign-up,
// mailbox, backup, search, message, downloads) with canaries and asserts that
// none reaches the logs.
func TestFullFlowLogsNoPrivateData(t *testing.T) {
	const (
		email    = "canary-signup@example.com"
		username = "canary-login@example.com"
		password = "canary-mailbox-password"
		folder   = "canary-folder"
	)
	srv := imapfake.New(t, imapfake.WithUser(username, password))
	srv.AddFolder(folder, 1)
	raw := "From: \"Canary Sender\" <canary-sender@example.com>\r\nTo: canary-rcpt@example.com\r\nSubject: canary-subject\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n--B\r\nContent-Type: text/plain\r\n\r\ncanary-body-text\r\n" +
		"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"canary-attachment.pdf\"\r\n\r\nPDF\r\n--B--\r\n"
	srv.Append(folder, []byte(raw), time.Now())
	logs, logger := captureLogs()
	a := newIMAPApp(t, srv, withLogger(logger))
	_, token := a.register(t, email)
	host, port := srv.Addr()
	acc := a.createAccount(t, token, fmt.Sprintf(`{"name":"canary-account","host":%q,"port":%d,"username":%q,"password":%q,"folders":[{"name":%q}]}`,
		host, port, username, password, folder))
	run := a.waitRun(t, token, a.startBackup(t, token, acc.ID))
	if run.State != "succeeded" || run.Stored != 1 {
		t.Fatalf("run = %+v", run)
	}

	a.search(t, token, url.Values{"q": {"canary-query canary-subject"}, "from": {"canary-sender"}})
	r := a.search(t, token, url.Values{"q": {"canary-subject"}})
	if r.Total != 1 {
		t.Fatalf("search = %+v", r)
	}
	id := r.Items[0].ID
	d := a.detail(t, token, id, "?remote=1")
	if d.Subject != "canary-subject" {
		t.Fatalf("detail = %+v", d)
	}
	for _, path := range []string{"/raw", "/attachments/2"} {
		rec := a.request(t, http.MethodGet, fmt.Sprintf("/api/v1/messages/%d%s", id, path), token, "")
		expectStatus(t, rec, http.StatusOK)
	}
	a.request(t, http.MethodGet, "/api/v1/archive/folders", token, "")

	out := logs.String()
	for _, canary := range []string{"canary", host + ":", imapfake.ServerText, token} {
		if strings.Contains(out, canary) {
			t.Errorf("logs contain %q", canary)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "/api/v1/messages") && strings.Contains(line, "?") {
			t.Errorf("access log has a query string: %s", line)
		}
	}
	if !strings.Contains(out, "path=/api/v1/messages") {
		t.Error("no access log for the search")
	}
}
