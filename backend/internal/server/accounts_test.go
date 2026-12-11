package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/cryptoutil"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

type testAccount struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name"`
	Enabled     bool              `json:"enabled"`
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	Security    string            `json:"security"`
	Username    string            `json:"username"`
	HasPassword bool              `json:"hasPassword"`
	Folders     []imapx.Selection `json:"folders"`
}

// newIMAPApp is a test app whose dialer trusts the fake server, with open
// registration for isolation tests.
func newIMAPApp(t *testing.T, srv *imapfake.Server, opts ...testOption) *testApp {
	t.Helper()
	opts = append([]testOption{
		withServer(WithIMAPDialer(imapx.Dialer{RootCAs: srv.RootCAs(), GreetingTimeout: 2 * time.Second})),
		withConfig(func(c *config.Config) { c.Registration = config.RegistrationOpen }),
	}, opts...)
	return newTestApp(t, opts...)
}

func TestConnectionTestReportsTLSRequired(t *testing.T) {
	srv := imapfake.New(t)
	a := newTestApp(t,
		withServer(WithIMAPDialer(imapx.Dialer{RootCAs: srv.RootCAs(), GreetingTimeout: 2 * time.Second, TLSProbeDelay: 100 * time.Millisecond})),
		withConfig(func(c *config.Config) { c.Registration = config.RegistrationOpen }))
	_, token := a.register(t, "a@example.com")
	for _, path := range []string{"/api/v1/accounts/test", "/api/v1/accounts/folders"} {
		start := time.Now()
		rec := a.request(t, http.MethodPost, path, token, accountBody(srv, "", imapfake.DefaultPassword, `,"security":"none"`))
		expectError(t, rec, http.StatusUnprocessableEntity, "tls_required")
		if !strings.Contains(rec.Body.String(), "the server expects an encrypted connection; set the security to TLS or STARTTLS") {
			t.Errorf("%s message: %s", path, rec.Body.String())
		}
		if el := time.Since(start); el > 2*time.Second {
			t.Errorf("%s took %v", path, el)
		}
	}
}

func accountBody(srv *imapfake.Server, name, password string, extra string) string {
	host, port := srv.Addr()
	pw := ""
	if password != "" {
		pw = fmt.Sprintf(`,"password":%q`, password)
	}
	n := ""
	if name != "" {
		n = fmt.Sprintf(`"name":%q,`, name)
	}
	return fmt.Sprintf(`{%s"host":%q,"port":%d,"username":%q%s%s}`, n, host, port, imapfake.DefaultUser, pw, extra)
}

func (a *testApp) createAccount(t *testing.T, token, body string) testAccount {
	t.Helper()
	rec := a.request(t, http.MethodPost, "/api/v1/accounts", token, body)
	expectStatus(t, rec, http.StatusCreated)
	var acc testAccount
	decode(t, rec, &acc)
	return acc
}

func TestAccountsCRUD(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")

	acc := a.createAccount(t, token, accountBody(srv, "  Private  ", imapfake.DefaultPassword,
		`,"folders":[{"name":"archive","includeSubfolders":true},{"name":"sent"},{"name":"sent","includeSubfolders":true}]`))
	host, port := srv.Addr()
	if acc.Name != "Private" || acc.Kind != "imap" || !acc.Enabled || acc.Host != host || acc.Port != port ||
		acc.Security != "tls" || !acc.HasPassword || len(acc.Folders) != 2 || !acc.Folders[1].IncludeSubfolders {
		t.Fatalf("created = %+v", acc)
	}

	rec := a.request(t, http.MethodGet, "/api/v1/accounts", token, "")
	expectStatus(t, rec, http.StatusOK)
	var list struct {
		Items []testAccount `json:"items"`
	}
	decode(t, rec, &list)
	if len(list.Items) != 1 || list.Items[0].ID != acc.ID {
		t.Fatalf("list = %+v", list)
	}

	rec = a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token,
		`{"name":"Renamed","enabled":false,"host":"imap.example.com","security":"starttls","username":"other@example.com","password":"new-password","folders":[]}`)
	expectStatus(t, rec, http.StatusOK)
	var updated testAccount
	decode(t, rec, &updated)
	if updated.Name != "Renamed" || updated.Enabled || updated.Port != 993 || updated.Security != "starttls" || !updated.HasPassword || len(updated.Folders) != 0 {
		t.Fatalf("updated = %+v", updated)
	}

	rec = a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, token, "")
	expectStatus(t, rec, http.StatusOK)
	var got testAccount
	decode(t, rec, &got)
	if got.Enabled || got.Name != "Renamed" {
		t.Errorf("get after update = %+v", got)
	}

	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusNoContent)
	expectError(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, token, ""), http.StatusNotFound, "not_found")
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/accounts/not-a-uuid", token, ""), http.StatusBadRequest)
}

func TestAccountValidation(t *testing.T) {
	a := newTestApp(t)
	_, token := a.register(t, "max@example.com")
	base := map[string]any{"name": "A", "host": "imap.example.com", "username": "u", "password": "p"}
	tests := map[string]map[string]any{
		"no name":         {"name": " "},
		"long name":       {"name": strings.Repeat("x", 101)},
		"no host":         {"host": ""},
		"host with url":   {"host": "imaps://imap.example.com"},
		"host with space": {"host": "imap example.com"},
		"bad port":        {"port": 70000},
		"bad security":    {"security": "ssl"},
		"no username":     {"username": ""},
		"no password":     {"password": ""},
		"newline in pw":   {"password": "a\r\nb"},
		"bad folder":      {"folders": []map[string]any{{"name": "a\x01b"}}},
		"empty folder":    {"folders": []map[string]any{{"name": ""}}},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			body := map[string]any{}
			for k, v := range base {
				body[k] = v
			}
			for k, v := range change {
				body[k] = v
			}
			raw, _ := json.Marshal(body)
			expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts", token, string(raw)), http.StatusBadRequest, "invalid_input")
		})
	}
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts", token, `{"name":"A","kind":"import"}`), http.StatusBadRequest)
}

func TestAccountPasswordIsEncryptedAndNeverReturned(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")

	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	var enc string
	if err := a.db.QueryRow("SELECT password_enc FROM accounts WHERE id = ?", acc.ID).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if enc == "" || strings.Contains(enc, imapfake.DefaultPassword) {
		t.Fatalf("stored password_enc = %q", enc)
	}
	if plain, err := cryptoutil.DecryptString(enc, testEncryptionKey); err != nil || plain != imapfake.DefaultPassword {
		t.Fatalf("decrypted = %q, %v", plain, err)
	}

	bodies := []string{
		a.request(t, http.MethodGet, "/api/v1/accounts", token, "").Body.String(),
		a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, token, "").Body.String(),
		a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token, accountBody(srv, "Renamed", "", "")).Body.String(),
	}
	for _, b := range bodies {
		if strings.Contains(b, imapfake.DefaultPassword) || strings.Contains(b, `"password"`) || strings.Contains(b, enc) {
			t.Errorf("response leaks the password: %s", b)
		}
	}

	// The PUT above had no password: the stored one must still log in.
	rec := a.request(t, http.MethodPost, "/api/v1/accounts/test", token, accountBody(srv, "", "", `,"accountId":"`+acc.ID+`"`))
	expectStatus(t, rec, http.StatusOK)
	if strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Errorf("test = %s", rec.Body.String())
	}

	// A new password replaces it.
	expectStatus(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token, accountBody(srv, "Renamed", "wrong-now", "")), http.StatusOK)
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, accountBody(srv, "", "", `,"accountId":"`+acc.ID+`"`)),
		http.StatusUnprocessableEntity, imapx.CodeAuthFailed)
}

func TestConnectionTestCodes(t *testing.T) {
	srv := imapfake.New(t)
	plain := imapfake.New(t, imapfake.WithMode(imapfake.Plain))
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	plainHost, plainPort := plain.Addr()

	tests := []struct {
		name, body, code string
	}{
		{"ok", accountBody(srv, "", imapfake.DefaultPassword, ""), ""},
		{"wrong password", accountBody(srv, "", "wrong-password-canary", ""), imapx.CodeAuthFailed},
		{"starttls refused", fmt.Sprintf(`{"host":%q,"port":%d,"security":"starttls","username":"u","password":"p"}`, plainHost, plainPort), imapx.CodeTLSFailed},
		{"plain", fmt.Sprintf(`{"host":%q,"port":%d,"security":"none","username":%q,"password":%q}`, plainHost, plainPort, imapfake.DefaultUser, imapfake.DefaultPassword), ""},
		{"closed port", fmt.Sprintf(`{"host":"127.0.0.1","port":%d,"username":"u","password":"p"}`, closedPort), imapx.CodeConnectFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/accounts/test", "/api/v1/accounts/folders"} {
				rec := a.request(t, http.MethodPost, path, token, tt.body)
				if tt.code == "" {
					expectStatus(t, rec, http.StatusOK)
					continue
				}
				body := rec.Body.String()
				expectError(t, rec, http.StatusUnprocessableEntity, tt.code)
				if strings.Contains(body, imapfake.ServerText) || strings.Contains(body, "wrong-password-canary") || strings.Contains(body, imapfake.DefaultUser) {
					t.Errorf("%s response leaks server text or credentials: %s", path, body)
				}
			}
		})
	}
	expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, accountBody(srv, "", "", "")), http.StatusBadRequest, "invalid_input")
}

func TestFoldersEndpoint(t *testing.T) {
	srv := imapfake.New(t, imapfake.WithListStatus())
	srv.AddFolder("Entwürfe", 2, imap.MailboxAttrDrafts)
	srv.AddFolder("[Gmail]", 3, imap.MailboxAttrNoSelect)
	srv.AddFolder("[Gmail]/Sent Mail", 4, imap.MailboxAttrSent)
	srv.Append("[Gmail]/Sent Mail", []byte("Subject: x\r\n\r\ny\r\n"), time.Now())
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")

	rec := a.request(t, http.MethodPost, "/api/v1/accounts/folders", token, accountBody(srv, "", imapfake.DefaultPassword, ""))
	expectStatus(t, rec, http.StatusOK)
	var resp struct {
		Folders []struct {
			Name       string   `json:"name"`
			Delimiter  string   `json:"delimiter"`
			SpecialUse []string `json:"specialUse"`
			Selectable bool     `json:"selectable"`
			Messages   *int     `json:"messages"`
		} `json:"folders"`
	}
	decode(t, rec, &resp)
	got := map[string]int{}
	for i, f := range resp.Folders {
		got[f.Name] = i
	}
	for _, name := range []string{"INBOX", "Entwürfe", "[Gmail]", "[Gmail]/Sent Mail"} {
		if _, ok := got[name]; !ok {
			t.Fatalf("folder %q missing: %s", name, rec.Body.String())
		}
	}
	sent := resp.Folders[got["[Gmail]/Sent Mail"]]
	if sent.Delimiter != "/" || len(sent.SpecialUse) != 1 || sent.SpecialUse[0] != "sent" || !sent.Selectable || sent.Messages == nil || *sent.Messages != 1 {
		t.Errorf("sent = %+v", sent)
	}
	if resp.Folders[got["[Gmail]"]].Selectable {
		t.Error("\\Noselect folder is selectable")
	}
}

func TestAccountsAreIsolatedPerUser(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	_, tokenA := a.register(t, "a@example.com")
	_, tokenB := a.register(t, "b@example.com")
	acc := a.createAccount(t, tokenA, accountBody(srv, "A's mail", imapfake.DefaultPassword, ""))

	rec := a.request(t, http.MethodGet, "/api/v1/accounts", tokenB, "")
	if strings.Contains(rec.Body.String(), acc.ID) {
		t.Errorf("B lists A's account: %s", rec.Body.String())
	}
	expectError(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, tokenB, ""), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, tokenB, accountBody(srv, "x", "", "")), http.StatusNotFound, "not_found")
	expectError(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+acc.ID, tokenB, ""), http.StatusNotFound, "not_found")
	for _, path := range []string{"/api/v1/accounts/test", "/api/v1/accounts/folders"} {
		expectError(t, a.request(t, http.MethodPost, path, tokenB, accountBody(srv, "", "", `,"accountId":"`+acc.ID+`"`)), http.StatusNotFound, "not_found")
	}
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, tokenA, ""), http.StatusOK)
}

// insertImportAccount creates an import account the way the import CLI does.
func insertImportAccount(t *testing.T, a *testApp, userID, name string) string {
	t.Helper()
	acc, err := accounts.NewStore(a.db, nil, nil).FindOrCreateImport(t.Context(), userID, name)
	if err != nil {
		t.Fatal(err)
	}
	return acc.ID
}

func TestImportAccountsHaveNoConnection(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, token := a.register(t, "max@example.com")
	id := insertImportAccount(t, a, user.ID, "Mailstore")

	rec := a.request(t, http.MethodGet, "/api/v1/accounts/"+id, token, "")
	expectStatus(t, rec, http.StatusOK)
	var acc testAccount
	decode(t, rec, &acc)
	if acc.Kind != "import" || acc.HasPassword || acc.Folders == nil {
		t.Fatalf("import account = %+v", acc)
	}

	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+id, token, accountBody(srv, "x", "p", "")), http.StatusConflict, "not_imap")
	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+id, token, `{"name":"x","folders":[]}`), http.StatusConflict, "not_imap")
	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+id, token, `{"name":" "}`), http.StatusBadRequest, "invalid_input")
	rec = a.request(t, http.MethodPut, "/api/v1/accounts/"+id, token, `{"name":"Mailstore 2020","enabled":false}`)
	expectStatus(t, rec, http.StatusOK)
	decode(t, rec, &acc)
	if acc.Name != "Mailstore 2020" || acc.Enabled || acc.Kind != "import" {
		t.Errorf("updated import account = %+v", acc)
	}
	for _, path := range []string{"/api/v1/accounts/test", "/api/v1/accounts/folders"} {
		expectError(t, a.request(t, http.MethodPost, path, token, accountBody(srv, "", "", `,"accountId":"`+id+`"`)), http.StatusConflict, "not_imap")
	}
	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+id, token, ""), http.StatusNoContent)
}

func TestAccountLogsNoCredentials(t *testing.T) {
	const username, password = "canary-username@example.com", "canary-mailbox-password"
	srv := imapfake.New(t, imapfake.WithUser(username, password))
	logs, logger := captureLogs()
	a := newIMAPApp(t, srv, withLogger(logger))
	_, token := a.register(t, "max@example.com")
	host, port := srv.Addr()
	body := fmt.Sprintf(`{"name":"canary-account-name","host":%q,"port":%d,"username":%q,"password":%q,"folders":[{"name":"canary-folder"}]}`, host, port, username, password)
	conn := fmt.Sprintf(`{"host":%q,"port":%d,"username":%q,"password":%q}`, host, port, username, password)

	acc := a.createAccount(t, token, body)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, conn), http.StatusOK)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/folders", token, conn), http.StatusOK)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, strings.Replace(conn, password, "wrong-canary-password", 1)), http.StatusUnprocessableEntity)
	expectStatus(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token, body), http.StatusOK)

	out := logs.String()
	if !strings.Contains(out, acc.ID) {
		t.Errorf("logs do not mention the account ID:\n%s", out)
	}
	for _, canary := range []string{"canary-username", password, "wrong-canary-password", "canary-account-name", "canary-folder", imapfake.ServerText, host + ":"} {
		if strings.Contains(out, canary) {
			t.Errorf("logs contain %q:\n%s", canary, out)
		}
	}
}

// TestStoredPasswordStaysWithItsServer: a session token alone must not be
// able to send the stored password to another server, port, user or over a
// weaker connection, neither through a connection test nor by editing the
// account.
func TestStoredPasswordStaysWithItsServer(t *testing.T) {
	srv := imapfake.New(t)
	attacker := imapfake.New(t, imapfake.WithMode(imapfake.Plain))
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")
	acc := a.createAccount(t, token, accountBody(srv, "Mail", imapfake.DefaultPassword, ""))
	host, port := srv.Addr()
	evilHost, evilPort := attacker.Addr()

	conn := func(h string, p int, security, user string) string {
		return fmt.Sprintf(`{"accountId":%q,"host":%q,"port":%d,"security":%q,"username":%q}`, acc.ID, h, p, security, user)
	}
	for name, body := range map[string]string{
		"other host":     conn(evilHost, evilPort, "none", imapfake.DefaultUser),
		"other port":     conn(host, evilPort, "tls", imapfake.DefaultUser),
		"downgrade":      conn(host, port, "none", imapfake.DefaultUser),
		"starttls":       conn(host, port, "starttls", imapfake.DefaultUser),
		"other username": conn(host, port, "tls", "someone-else@example.com"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/accounts/test", "/api/v1/accounts/folders"} {
				expectError(t, a.request(t, http.MethodPost, path, token, body), http.StatusBadRequest, "password_required")
			}
		})
	}
	if cmds := attacker.Commands(); len(cmds) != 0 {
		t.Errorf("the other server was contacted: %v", cmds)
	}
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, conn(strings.ToUpper(host), port, "tls", imapfake.DefaultUser)), http.StatusOK)
	withPassword := fmt.Sprintf(`{"accountId":%q,"host":%q,"port":%d,"security":"none","username":%q,"password":%q}`,
		acc.ID, evilHost, evilPort, imapfake.DefaultUser, imapfake.DefaultPassword)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/accounts/test", token, withPassword), http.StatusOK)

	for name, body := range map[string]string{
		"other host": fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"security":"none","username":%q}`, evilHost, evilPort, imapfake.DefaultUser),
		"downgrade":  fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"security":"none","username":%q}`, host, port, imapfake.DefaultUser),
		"other user": fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"username":"x@example.com"}`, host, port),
		"other port": fmt.Sprintf(`{"name":"Mail","host":%q,"port":%d,"username":%q}`, host, port+1, imapfake.DefaultUser),
	} {
		t.Run("PUT "+name, func(t *testing.T) {
			expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token, body), http.StatusBadRequest, "password_required")
		})
	}
	rec := a.request(t, http.MethodGet, "/api/v1/accounts/"+acc.ID, token, "")
	var got testAccount
	decode(t, rec, &got)
	if got.Host != host || got.Security != "tls" {
		t.Errorf("refused update changed the account: %+v", got)
	}
	expectStatus(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token,
		fmt.Sprintf(`{"name":"Renamed","host":%q,"port":%d,"username":%q}`, host, port, imapfake.DefaultUser)), http.StatusOK)
	expectStatus(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+acc.ID, token,
		fmt.Sprintf(`{"name":"Moved","host":"imap.example.org","username":%q,"password":"new-one"}`, imapfake.DefaultUser)), http.StatusOK)
	if cmds := attacker.Commands(); len(cmds) != 1 || cmds[0] != "LOGIN" {
		t.Errorf("attacker commands = %v, want only the login with the typed password", cmds)
	}
}

func TestAccountTriageSettings(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	_, token := a.register(t, "max@example.com")

	type triageAccount struct {
		ID     string `json:"id"`
		Triage *struct {
			PaperlessFolder string `json:"paperlessFolder"`
			KontorFolders   []struct {
				ID     string `json:"id"`
				Label  string `json:"label"`
				Folder string `json:"folder"`
			} `json:"kontorFolders"`
			ArchivePattern string `json:"archivePattern"`
			TrashFolder    string `json:"trashFolder"`
		} `json:"triage"`
	}
	get := func(rec *httptest.ResponseRecorder) triageAccount {
		t.Helper()
		var acc triageAccount
		decode(t, rec, &acc)
		return acc
	}

	created := get(a.request(t, http.MethodPost, "/api/v1/accounts", token, accountBody(srv, "A", imapfake.DefaultPassword, "")))
	if created.Triage == nil || created.Triage.ArchivePattern != "archive/{year}" || created.Triage.KontorFolders == nil {
		t.Fatalf("default triage = %+v", created.Triage)
	}

	body := accountBody(srv, "A", imapfake.DefaultPassword,
		`,"triage":{"paperlessFolder":"Paperless","kontorFolders":[{"label":"Kontor","folder":"Kontor"}],"archivePattern":"","trashFolder":"Bin"}`)
	rec := a.request(t, http.MethodPut, "/api/v1/accounts/"+created.ID, token, body)
	expectStatus(t, rec, http.StatusOK)
	set := get(rec)
	if set.Triage.PaperlessFolder != "Paperless" || set.Triage.TrashFolder != "Bin" || set.Triage.ArchivePattern != "archive/{year}" ||
		len(set.Triage.KontorFolders) != 1 || len(set.Triage.KontorFolders[0].ID) != 8 {
		t.Fatalf("stored triage = %+v", set.Triage)
	}

	// The enable toggle sends the account without triage and must not wipe it.
	rec = a.request(t, http.MethodPut, "/api/v1/accounts/"+created.ID, token, accountBody(srv, "A", imapfake.DefaultPassword, `,"enabled":false`))
	expectStatus(t, rec, http.StatusOK)
	if kept := get(rec); kept.Triage.PaperlessFolder != "Paperless" || kept.Triage.KontorFolders[0].ID != set.Triage.KontorFolders[0].ID {
		t.Errorf("toggle changed triage: %+v", kept.Triage)
	}

	for name, triage := range map[string]string{
		"INBOX target":  `{"paperlessFolder":"inbox"}`,
		"bad pattern":   `{"archivePattern":"a/{month}"}`,
		"duplicate":     `{"paperlessFolder":"x","kontorFolders":[{"label":"K","folder":"x"}]}`,
		"unknown field": `{"nope":1}`,
	} {
		rec := a.request(t, http.MethodPut, "/api/v1/accounts/"+created.ID, token, accountBody(srv, "A", imapfake.DefaultPassword, `,"triage":`+triage))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, %s", name, rec.Code, rec.Body)
		}
	}

	_, tokenB := a.register(t, "other@example.com")
	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+created.ID, tokenB, body), http.StatusNotFound, "not_found")

	owner, ownerToken := a.register(t, "owner@example.com")
	id := insertImportAccount(t, a, owner.ID, "Mailstore")
	rec = a.request(t, http.MethodGet, "/api/v1/accounts/"+id, ownerToken, "")
	expectStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"triage"`) {
		t.Errorf("import account has triage: %s", rec.Body)
	}
}

func TestAccountCopyAccount(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, token := a.register(t, "max@example.com")
	_, tokenB := a.register(t, "other@example.com")
	src := a.createAccount(t, token, accountBody(srv, "Gmail", imapfake.DefaultPassword, ""))
	dst := a.createAccount(t, token, accountBody(srv, "Plain", imapfake.DefaultPassword, ""))
	foreign := a.createAccount(t, tokenB, accountBody(srv, "Foreign", imapfake.DefaultPassword, ""))
	imported := insertImportAccount(t, a, user.ID, "Mailstore")

	withCopy := func(id string) string {
		return accountBody(srv, "Gmail", imapfake.DefaultPassword, `,"triage":{"paperlessFolder":"Paperless","copyAccountId":"`+id+`"}`)
	}
	copyAccount := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var acc struct {
			Triage struct {
				CopyAccountID string `json:"copyAccountId"`
			} `json:"triage"`
		}
		decode(t, rec, &acc)
		return acc.Triage.CopyAccountID
	}

	rec := a.request(t, http.MethodPut, "/api/v1/accounts/"+src.ID, token, withCopy(strings.ToUpper(dst.ID)))
	expectStatus(t, rec, http.StatusOK)
	if got := copyAccount(rec); got != dst.ID {
		t.Errorf("copyAccountId = %q, want %q", got, dst.ID)
	}

	for name, id := range map[string]string{
		"itself":         src.ID,
		"another user's": foreign.ID,
		"an import":      imported,
		"unknown":        "6f1c2d3e-4b5a-4c6d-8e7f-8091a2b3c4d5",
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+src.ID, token, withCopy(id)), http.StatusBadRequest, "invalid_copy_account")
			if id != src.ID {
				expectError(t, a.request(t, http.MethodPost, "/api/v1/accounts", token, withCopy(id)), http.StatusBadRequest, "invalid_copy_account")
			}
		})
	}
	rec = a.request(t, http.MethodPost, "/api/v1/accounts", token, withCopy(src.ID))
	expectStatus(t, rec, http.StatusCreated)
	if got := copyAccount(rec); got != src.ID {
		t.Errorf("created with copyAccountId %q", got)
	}
	expectError(t, a.request(t, http.MethodPut, "/api/v1/accounts/"+src.ID, token, withCopy("not-a-uuid")), http.StatusBadRequest, "invalid_input")

	// A deleted copy mailbox stays in the settings and does not block other
	// edits; the triage reports its targets as removed.
	expectStatus(t, a.request(t, http.MethodDelete, "/api/v1/accounts/"+dst.ID, token, ""), http.StatusNoContent)
	rec = a.request(t, http.MethodPut, "/api/v1/accounts/"+src.ID, token, withCopy(dst.ID))
	expectStatus(t, rec, http.StatusOK)
	if got := copyAccount(rec); got != dst.ID {
		t.Errorf("copyAccountId after the delete = %q", got)
	}
	rec = a.request(t, http.MethodPut, "/api/v1/accounts/"+src.ID, token, withCopy(""))
	expectStatus(t, rec, http.StatusOK)
	if got := copyAccount(rec); got != "" {
		t.Errorf("cleared copyAccountId = %q", got)
	}
}
