package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

type searchResult struct {
	Items []struct {
		ID        int64  `json:"id"`
		Subject   string `json:"subject"`
		Snippet   string `json:"snippet"`
		Locations []struct {
			AccountID   string `json:"accountId"`
			AccountName string `json:"accountName"`
			Folder      string `json:"folder"`
		} `json:"locations"`
	} `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
}

func (a *testApp) search(t *testing.T, token string, params url.Values) searchResult {
	t.Helper()
	rec := a.request(t, http.MethodGet, "/api/v1/messages?"+params.Encode(), token, "")
	expectStatus(t, rec, http.StatusOK)
	var r searchResult
	decode(t, rec, &r)
	return r
}

func TestSearchAPI(t *testing.T) {
	srv := imapfake.New(t)
	a := newIMAPApp(t, srv)
	user, tokenA := a.register(t, "a@example.com")
	other, tokenB := a.register(t, "b@example.com")
	acc := a.createAccount(t, tokenA, accountBody(srv, "Private", imapfake.DefaultPassword, ""))
	accB := a.createAccount(t, tokenB, accountBody(srv, "B", imapfake.DefaultPassword, ""))
	a.ingest(t, user.ID, acc.ID, "archive", 1, testMessage("rechnung-1", "Die Rechnung von Müller"))
	a.ingest(t, user.ID, acc.ID, "Sent", 2, testMessage("urlaub", "Strand"))
	a.ingest(t, other.ID, accB.ID, "INBOX", 1, testMessage("rechnung-b", "Rechnung von B"))

	r := a.search(t, tokenA, url.Values{"q": {"muller"}})
	if r.Total != 1 || r.Items[0].Subject != "rechnung-1" || r.Page != 1 || r.PageSize != 50 ||
		len(r.Items[0].Locations) != 1 || r.Items[0].Locations[0].AccountName != "Private" || r.Items[0].Locations[0].Folder != "archive" {
		t.Errorf("search = %+v", r)
	}
	r = a.search(t, tokenA, url.Values{})
	if r.Total != 2 {
		t.Errorf("all = %+v", r)
	}
	r = a.search(t, tokenA, url.Values{"accountId": {acc.ID}, "folder": {"Sent"}, "pageSize": {"1"}})
	if r.Total != 1 || r.Items[0].Subject != "urlaub" {
		t.Errorf("filtered = %+v", r)
	}
	r = a.search(t, tokenB, url.Values{"q": {"rechnung"}})
	if r.Total != 1 || r.Items[0].Subject != "rechnung-b" {
		t.Errorf("B sees %+v", r)
	}
	r = a.search(t, tokenA, url.Values{"accountId": {accB.ID}})
	if r.Total != 0 {
		t.Errorf("A filtering by B's account sees %+v", r)
	}

	rec := a.request(t, http.MethodGet, "/api/v1/archive/folders", tokenA, "")
	expectStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"folder":"archive"`) || !strings.Contains(body, `"folder":"Sent"`) || strings.Contains(body, accB.ID) {
		t.Errorf("folders = %s", body)
	}
}

func TestSearchAPIValidation(t *testing.T) {
	a := newTestApp(t)
	_, token := a.register(t, "a@example.com")
	for _, q := range []string{"page=0", "page=x", "pageSize=0", "pageSize=201", "accountId=nope", "dateFrom=2025-13-01", "dateTo=yesterday",
		"hasAttachments=maybe", "sort=size"} {
		expectError(t, a.request(t, http.MethodGet, "/api/v1/messages?"+q, token, ""), http.StatusBadRequest, "invalid_query")
	}
	long := url.Values{"q": {strings.Repeat("a", 513)}}
	expectError(t, a.request(t, http.MethodGet, "/api/v1/messages?"+long.Encode(), token, ""), http.StatusBadRequest, "query_too_long")
	long = url.Values{"from": {strings.Repeat("a", 513)}}
	expectError(t, a.request(t, http.MethodGet, "/api/v1/messages?"+long.Encode(), token, ""), http.StatusBadRequest, "query_too_long")

	ok := url.Values{"q": {"x"}, "page": {"2"}, "pageSize": {"200"}, "dateFrom": {"2025-01-01"}, "dateTo": {"2025-12-31"}, "hasAttachments": {"true"}, "sort": {"date"}}
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/messages?"+ok.Encode(), token, ""), http.StatusOK)
}

func TestSearchAPIHostileQueries(t *testing.T) {
	a := newTestApp(t)
	user, token := a.register(t, "a@example.com")
	acc := insertImportAccount(t, a, user.ID, "M")
	a.ingest(t, user.ID, acc, "/", 0, testMessage("hello", "world"))
	for _, q := range []string{`"`, `*`, `(`, `)`, `-`, `NEAR`, `NEAR(a b)`, `a OR b`, `foo"bar`, `"unterminated`, `NOT x`, `^x`, `subject:x`,
		`'; DROP TABLE messages; --`, `%`, `_`, `\`, `{a b}: c`, "\x00", `😀*`} {
		for _, field := range []string{"q", "from", "to", "folder"} {
			rec := a.request(t, http.MethodGet, "/api/v1/messages?"+url.Values{field: {q}}.Encode(), token, "")
			expectStatus(t, rec, http.StatusOK)
		}
	}
	if a.search(t, token, url.Values{}).Total != 1 {
		t.Error("archive damaged")
	}
}

func TestSearchLogsNoQuery(t *testing.T) {
	logs, logger := captureLogs()
	a := newTestApp(t, withLogger(logger))
	_, token := a.register(t, "a@example.com")
	a.search(t, token, url.Values{"q": {"canary-query"}, "from": {"canary-from"}, "to": {"canary-to"}, "folder": {"canary-folder"}})
	a.request(t, http.MethodGet, "/api/v1/messages?q="+url.QueryEscape(`canary-bad"(`)+"&page=0", token, "")
	if strings.Contains(logs.String(), "canary") {
		t.Errorf("logs contain the query:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "path=/api/v1/messages") {
		t.Error("access log missing")
	}
}
