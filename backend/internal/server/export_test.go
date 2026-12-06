package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/config"
)

// ingestAt stores raw for a user at loc and returns the message row ID and
// its file.
func (a *testApp) ingestAt(t *testing.T, userID string, loc archive.Location, raw string) (int64, string) {
	t.Helper()
	blobs, err := blobstore.New(a.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := blobs.Stage(strings.NewReader(raw), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	sha := st.SHA256
	if _, err := archive.NewIngester(a.db, blobs).Ingest(t.Context(), userID, st, loc, archive.IngestOptions{}); err != nil {
		t.Fatal(err)
	}
	file, _ := blobs.Path(sha)
	return a.messageByFile(t, file), file
}

func (a *testApp) exportTicket(t *testing.T, token, body string) string {
	t.Helper()
	rec := a.request(t, http.MethodPost, "/api/v1/export/tickets", token, body)
	expectStatus(t, rec, http.StatusCreated)
	var resp struct {
		Ticket    string    `json:"ticket"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	decode(t, rec, &resp)
	if resp.Ticket == "" || time.Until(resp.ExpiresAt) > time.Minute || time.Until(resp.ExpiresAt) < 50*time.Second {
		t.Fatalf("ticket response = %s", rec.Body.String())
	}
	return resp.Ticket
}

func (a *testApp) download(t *testing.T, ticket string) *httptest.ResponseRecorder {
	t.Helper()
	return a.request(t, http.MethodGet, "/api/v1/export/download?ticket="+url.QueryEscape(ticket), "", "")
}

type exportedArchive struct {
	names    []string
	files    map[string][]byte
	manifest exportManifest
}

type exportManifest struct {
	Format    string `json:"format"`
	Version   int    `json:"version"`
	Scope     string `json:"scope"`
	Mailboxes []struct {
		ID, Name, Kind, Directory string
	} `json:"mailboxes"`
	Messages []struct {
		Path      string `json:"path"`
		SHA256    string `json:"sha256"`
		Size      int64  `json:"size"`
		Locations []struct {
			MailboxID string `json:"mailboxId"`
			Folder    string `json:"folder"`
			UID       uint32 `json:"uid"`
			FileName  string `json:"fileName"`
		} `json:"locations"`
	} `json:"messages"`
}

// unpack reads the .tar.gz, checks that every entry is a regular file below
// root without "..", and strips root from the names.
func unpack(t *testing.T, rec *httptest.ResponseRecorder, root string) exportedArchive {
	t.Helper()
	expectStatus(t, rec, http.StatusOK)
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := exportedArchive{files: map[string][]byte{}}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg || !strings.HasPrefix(hdr.Name, root+"/") || path.Clean(hdr.Name) != hdr.Name ||
			strings.Contains("/"+hdr.Name+"/", "/../") {
			t.Fatalf("unsafe entry %q (type %c)", hdr.Name, hdr.Typeflag)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(hdr.Name, root+"/")
		if _, dup := out.files[name]; dup {
			t.Fatalf("entry %q twice", name)
		}
		out.names = append(out.names, name)
		out.files[name] = data
	}
	if len(out.names) == 0 || out.names[0] != "manifest.json" {
		t.Fatalf("manifest is not the first entry: %v", out.names)
	}
	if err := json.Unmarshal(out.files["manifest.json"], &out.manifest); err != nil {
		t.Fatalf("manifest: %v\n%s", err, out.files["manifest.json"])
	}
	if out.manifest.Format != "postfach-export" || out.manifest.Version != 1 {
		t.Errorf("manifest header = %+v", out.manifest)
	}
	return out
}

type exportEnv struct {
	*testApp
	token, userID, private, mailstore string
	ids                               map[string]int64
	files                             map[string]string
	raws                              map[string]string
}

func newExportEnv(t *testing.T, opts ...testOption) exportEnv {
	t.Helper()
	opts = append([]testOption{withConfig(func(c *config.Config) { c.Registration = config.RegistrationOpen })}, opts...)
	a := newTestApp(t, opts...)
	user, token := a.register(t, "max@example.com")
	e := exportEnv{testApp: a, token: token, userID: user.ID, ids: map[string]int64{}, files: map[string]string{}, raws: map[string]string{},
		private: insertImportAccount(t, a, user.ID, "Private"), mailstore: insertImportAccount(t, a, user.ID, "Mailstore")}
	add := func(key string, loc archive.Location) {
		raw := testMessage(key, "body of "+key)
		e.raws[key] = raw
		e.ids[key], e.files[key] = a.ingestAt(t, user.ID, loc, raw)
	}
	add("shared", archive.Location{AccountID: e.private, Folder: "INBOX", UIDValidity: 1, UID: 1})
	add("shared", archive.Location{AccountID: e.private, Folder: "[Gmail]/All Mail", UIDValidity: 1, UID: 7})
	add("shared", archive.Location{AccountID: e.mailstore, Folder: "/", FileName: "old.eml"})
	add("evil", archive.Location{AccountID: e.private, Folder: "../../evil", UIDValidity: 1, UID: 2})
	add("lower", archive.Location{AccountID: e.mailstore, Folder: "Archiv/2020", FileName: "a.eml"})
	add("upper", archive.Location{AccountID: e.mailstore, Folder: "Archiv/2020", FileName: "A.EML"})

	other, _ := a.register(t, "other@example.com")
	a.ingestAt(t, other.ID, archive.Location{AccountID: insertImportAccount(t, a, other.ID, "Other"), Folder: "INBOX", UID: 1}, testMessage("foreign", "x"))
	return e
}

func (e exportEnv) imapName(key string) string {
	return fmt.Sprintf("%s_%d.eml", time.Now().UTC().Format("2006-01-02"), e.ids[key])
}

func TestExportWholeArchive(t *testing.T) {
	e := newExportEnv(t)
	ticket := e.exportTicket(t, e.token, `{}`)
	rec := e.download(t, ticket)
	root := "postfach-" + time.Now().UTC().Format("2006-01-02")
	h := rec.Header()
	if h.Get("Content-Type") != "application/gzip" || h.Get("Content-Disposition") != "attachment; filename="+root+".tar.gz" ||
		h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", h)
	}
	got := unpack(t, rec, root)

	want := map[string]string{
		"Private/INBOX/" + e.imapName("shared"):                       "shared",
		"Private/_/_/evil/" + e.imapName("evil"):                      "evil",
		"Mailstore/Archiv/2020/a.eml":                                 "lower",
		fmt.Sprintf("Mailstore/Archiv/2020/A_%d.eml", e.ids["upper"]): "upper",
	}
	if len(got.files) != len(want)+1 {
		t.Errorf("entries = %v", got.names)
	}
	for name, key := range want {
		if string(got.files[name]) != e.raws[key] {
			t.Errorf("%s = %q, want message %s (entries %v)", name, got.files[name], key, got.names)
		}
	}

	m := got.manifest
	if m.Scope != "all" || len(m.Mailboxes) != 2 || len(m.Messages) != 4 {
		t.Fatalf("manifest = %+v", m)
	}
	if m.Mailboxes[0].Name != "Mailstore" || m.Mailboxes[0].Directory != "Mailstore" || m.Mailboxes[0].Kind != "import" {
		t.Errorf("mailboxes = %+v", m.Mailboxes)
	}
	for _, msg := range m.Messages {
		if _, ok := got.files[msg.Path]; !ok {
			t.Errorf("manifest path %q not in the archive", msg.Path)
		}
		if msg.Path == "Private/INBOX/"+e.imapName("shared") {
			var locs []string
			for _, l := range msg.Locations {
				locs = append(locs, fmt.Sprintf("%s:%s:%d:%s", l.MailboxID, l.Folder, l.UID, l.FileName))
			}
			wantLocs := []string{e.private + ":INBOX:1:", e.private + ":[Gmail]/All Mail:7:", e.mailstore + ":/:0:old.eml"}
			if strings.Join(locs, ",") != strings.Join(wantLocs, ",") || msg.Size != int64(len(e.raws["shared"])) {
				t.Errorf("shared message = %+v", msg)
			}
		}
	}

	expectError(t, e.download(t, ticket), http.StatusGone, "ticket_invalid")
}

func TestExportOneMailbox(t *testing.T) {
	e := newExportEnv(t)
	rec := e.download(t, e.exportTicket(t, e.token, `{"accountId":"`+e.mailstore+`"}`))
	root := "postfach-Mailstore-" + time.Now().UTC().Format("2006-01-02")
	if !strings.Contains(rec.Header().Get("Content-Disposition"), root+".tar.gz") {
		t.Errorf("disposition = %q", rec.Header().Get("Content-Disposition"))
	}
	got := unpack(t, rec, root)
	for name, key := range map[string]string{
		"Mailstore/old.eml":           "shared",
		"Mailstore/Archiv/2020/a.eml": "lower",
		fmt.Sprintf("Mailstore/Archiv/2020/A_%d.eml", e.ids["upper"]): "upper",
	} {
		if string(got.files[name]) != e.raws[key] {
			t.Errorf("%s missing or wrong (entries %v)", name, got.names)
		}
	}
	m := got.manifest
	if len(got.files) != 4 || m.Scope != "mailbox" || len(m.Mailboxes) != 1 || len(m.Messages) != 3 {
		t.Fatalf("archive %v, manifest %+v", got.names, m)
	}
	for _, msg := range m.Messages {
		for _, l := range msg.Locations {
			if l.MailboxID != e.mailstore {
				t.Errorf("location of another mailbox: %+v", l)
			}
		}
	}
}

func TestExportTicketErrors(t *testing.T) {
	e := newExportEnv(t)
	_, tokenB := e.register(t, "b@example.com")
	expectError(t, e.request(t, http.MethodPost, "/api/v1/export/tickets", tokenB, `{"accountId":"`+e.private+`"}`), http.StatusNotFound, "not_found")
	expectStatus(t, e.request(t, http.MethodPost, "/api/v1/export/tickets", e.token, `{"accountId":"nope"}`), http.StatusBadRequest)
	expectStatus(t, e.request(t, http.MethodPost, "/api/v1/export/tickets", e.token, `{"other":1}`), http.StatusBadRequest)
	expectStatus(t, e.request(t, http.MethodPost, "/api/v1/export/tickets", "", `{}`), http.StatusUnauthorized)
	for _, ticket := range []string{"", "x", strings.Repeat("A", 43)} {
		expectError(t, e.download(t, ticket), http.StatusGone, "ticket_invalid")
	}

	// A bearer token is no ticket, and a ticket of user B exports only B's mail.
	expectError(t, e.request(t, http.MethodGet, "/api/v1/export/download", e.token, ""), http.StatusGone, "ticket_invalid")
	got := unpack(t, e.download(t, e.exportTicket(t, tokenB, `{}`)), "postfach-"+time.Now().UTC().Format("2006-01-02"))
	if len(got.names) != 1 || len(got.manifest.Messages) != 0 || len(got.manifest.Mailboxes) != 0 {
		t.Errorf("user B's export = %v %+v", got.names, got.manifest)
	}

	// The mailbox was deleted between ticket and download.
	ticket := e.exportTicket(t, e.token, `{"accountId":"`+e.private+`"}`)
	expectStatus(t, e.request(t, http.MethodDelete, "/api/v1/accounts/"+e.private, e.token, ""), http.StatusNoContent)
	expectError(t, e.download(t, ticket), http.StatusNotFound, "not_found")
}

func TestExportSkipsDamagedFiles(t *testing.T) {
	e := newExportEnv(t)
	if err := os.WriteFile(e.files["lower"], []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.files["evil"]); err != nil {
		t.Fatal(err)
	}
	got := unpack(t, e.download(t, e.exportTicket(t, e.token, `{}`)), "postfach-"+time.Now().UTC().Format("2006-01-02"))
	if _, ok := got.files["Mailstore/Archiv/2020/a.eml"]; ok {
		t.Error("corrupt file exported")
	}
	if got.names[len(got.names)-1] != "ERRORS.txt" || len(got.files) != 4 {
		t.Fatalf("entries = %v", got.names)
	}
	errs := string(got.files["ERRORS.txt"])
	shaOf := func(file string) string { return strings.TrimSuffix(path.Base(file), ".eml") }
	for _, line := range []string{
		"corrupt\t" + shaOf(e.files["lower"]) + "\tMailstore/Archiv/2020/a.eml\n",
		"missing\t" + shaOf(e.files["evil"]) + "\tPrivate/_/_/evil/" + e.imapName("evil") + "\n",
	} {
		if !strings.Contains(errs, line) {
			t.Errorf("ERRORS.txt lacks %q:\n%s", line, errs)
		}
	}
	if len(got.manifest.Messages) != 4 {
		t.Errorf("manifest should still list every message: %+v", got.manifest.Messages)
	}
}

func TestExportLogsNoPrivateData(t *testing.T) {
	logs, logger := captureLogs()
	a := newTestApp(t, withLogger(logger))
	user, token := a.register(t, "canary-user@example.com")
	acc := insertImportAccount(t, a, user.ID, "canary-mailbox")
	a.ingestAt(t, user.ID, archive.Location{AccountID: acc, Folder: "canary-folder", FileName: "canary-file.eml"},
		"From: canary-sender@example.com\r\nSubject: canary-subject\r\n\r\ncanary-body\r\n")

	ticket := a.exportTicket(t, token, `{"accountId":"`+acc+`"}`)
	got := unpack(t, a.download(t, ticket), "postfach-canary-mailbox-"+time.Now().UTC().Format("2006-01-02"))
	if !strings.Contains(string(got.files["canary-mailbox/canary-folder/canary-file.eml"]), "canary-body") {
		t.Fatalf("entries = %v", got.names)
	}
	a.download(t, ticket)

	out := logs.String()
	for _, canary := range []string{"canary", ticket, token} {
		if strings.Contains(out, canary) {
			t.Errorf("logs contain %q:\n%s", canary, out)
		}
	}
	if !strings.Contains(out, "path=/api/v1/export/download") || !strings.Contains(out, "msg=\"export finished\"") {
		t.Errorf("export not logged:\n%s", out)
	}
}
