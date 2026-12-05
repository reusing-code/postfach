package archive

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func (e *env) search(t *testing.T, p SearchParams) ([]Hit, int) {
	t.Helper()
	if p.UserID == "" {
		p.UserID = "u1"
	}
	if p.Page == 0 {
		p.Page = 1
	}
	if p.PageSize == 0 {
		p.PageSize = 50
	}
	items, total, err := e.store.Search(t.Context(), p)
	if err != nil {
		t.Fatalf("Search(%+v): %v", p, err)
	}
	return items, total
}

func subjects(items []Hit) string {
	var out []string
	for _, h := range items {
		out = append(out, h.Subject)
	}
	return strings.Join(out, ",")
}

func searchFixture(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	raw := func(subject, from, to, cc, date, body string, extra string) string {
		return fmt.Sprintf("From: %s\r\nTo: %s\r\nCc: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@x>\r\n%s\r\n%s\r\n", from, to, cc, subject, date, subject, extra, body)
	}
	plain := "Content-Type: text/plain; charset=utf-8\r\n"
	e.ingest(t, "u1", raw("Rechnung November", `"Max Müller" <max@example.com>`, "erika@example.org", `"Carla Copy" <carla@example.net>`,
		"Mon, 03 Nov 2025 10:00:00 +0000", "Bitte überweisen Sie bodyword alpha.", plain), imapLoc("a1", "archive/2025", 1), IngestOptions{})
	e.ingest(t, "u1", raw("Urlaub", "anna@example.com", "max@example.com", "", "Sat, 01 Feb 2025 10:00:00 +0000", "Strand und Meer alpha beta.", plain),
		imapLoc("a1", "archive/2025", 2), IngestOptions{})
	e.ingest(t, "u1", raw("Newsletter", "news@example.com", "max@example.com", "", "Mon, 05 Jan 2026 10:00:00 +0000",
		"<p>htmlonlyword <b>and</b> more</p>", "Content-Type: text/html; charset=utf-8\r\n"), imapLoc("a2", "INBOX", 1), IngestOptions{})
	mixed := "From: billing@example.com\r\nTo: max@example.com\r\nSubject: Vertrag\r\nDate: Tue, 06 Jan 2026 10:00:00 +0000\r\n" +
		"Content-Type: multipart/mixed; boundary=B\r\n\r\n--B\r\nContent-Type: text/plain\r\n\r\nsiehe Anhang\r\n" +
		"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"Kaufvertrag-2026.pdf\"\r\n\r\nPDF\r\n--B--\r\n"
	e.ingest(t, "u1", mixed, imapLoc("a2", "INBOX", 2), IngestOptions{})
	e.ingest(t, "u1", raw("<b>Bold</b> subject", "x@example.com", "max@example.com", "", "Wed, 07 Jan 2026 10:00:00 +0000", "word order matters here", plain),
		imapLoc("a2", "INBOX", 3), IngestOptions{})
	e.ingest(t, "u2", raw("Rechnung fremd", "max@example.com", "other@example.com", "", "Mon, 03 Nov 2025 10:00:00 +0000", "bodyword alpha", plain),
		imapLoc("b1", "INBOX", 1), IngestOptions{})
	return e
}

func TestSearchFields(t *testing.T) {
	e := searchFixture(t)
	for q, want := range map[string]string{
		"rechnung":             "Rechnung November",
		"Max Müller":           "Rechnung November",
		"max@example.com":      "",
		"erika@example.org":    "Rechnung November",
		"carla":                "Rechnung November",
		"bodyword":             "Rechnung November",
		"htmlonlyword":         "Newsletter",
		"Kaufvertrag-2026.pdf": "Vertrag",
		"kaufvertrag":          "Vertrag",
		"muller":               "Rechnung November",
		"MÜLLER":               "Rechnung November",
		"überweisen":           "Rechnung November",
		"uberweisen":           "Rechnung November",
		"rechn*":               "Rechnung November",
		`"word order matters"`: "<b>Bold</b> subject",
		`"order word matters"`: "",
		"alpha beta":           "Urlaub",
	} {
		items, total := e.search(t, SearchParams{Q: q})
		if want == "" {
			if q == "max@example.com" && total != 5 {
				t.Errorf("%q matched %d, want all 5 of the user", q, total)
			}
			if q != "max@example.com" && total != 0 {
				t.Errorf("%q matched %s", q, subjects(items))
			}
			continue
		}
		if total != 1 || items[0].Subject != want {
			t.Errorf("%q = %d [%s], want %q", q, total, subjects(items), want)
		}
	}
}

func TestSearchHitShape(t *testing.T) {
	e := searchFixture(t)
	items, _ := e.search(t, SearchParams{Q: "bodyword"})
	h := items[0]
	if h.From.Name != "Max Müller" || h.From.Address != "max@example.com" || len(h.To) != 1 || h.To[0].Address != "erika@example.org" ||
		!strings.Contains(h.Snippet, "bodyword") || h.HasAttachments || h.Size == 0 || !h.Date.Equal(time.Date(2025, 11, 3, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("hit = %+v", h)
	}
	if len(h.Locations) != 1 || h.Locations[0] != (LocationRef{AccountID: "a1", AccountName: "a1", Folder: "archive/2025"}) {
		t.Errorf("locations = %+v", h.Locations)
	}
	items, _ = e.search(t, SearchParams{Q: "kaufvertrag"})
	if !items[0].HasAttachments || items[0].Snippet != "siehe Anhang" {
		t.Errorf("attachment hit = %+v", items[0])
	}
}

func TestSearchFiltersAndPaging(t *testing.T) {
	e := searchFixture(t)
	yes, no := true, false
	day := func(s string) *time.Time { d, _ := time.Parse(time.DateOnly, s); return &d }
	tests := []struct {
		name string
		p    SearchParams
		want string
	}{
		{"no query newest first", SearchParams{}, "<b>Bold</b> subject,Vertrag,Newsletter,Rechnung November,Urlaub"},
		{"account", SearchParams{AccountID: "a1"}, "Rechnung November,Urlaub"},
		{"account and folder", SearchParams{AccountID: "a2", Folder: "INBOX"}, "<b>Bold</b> subject,Vertrag,Newsletter"},
		{"folder of another account", SearchParams{AccountID: "a1", Folder: "INBOX"}, ""},
		{"from", SearchParams{From: "MÜLLER"}, "Rechnung November"},
		{"from address", SearchParams{From: "billing@"}, "Vertrag"},
		{"from like wildcards are literal", SearchParams{From: "%"}, ""},
		{"to", SearchParams{To: "erika"}, "Rechnung November"},
		{"cc counts as recipient", SearchParams{To: "carla@example.net"}, "Rechnung November"},
		{"date range", SearchParams{DateFrom: day("2026-01-05"), DateTo: day("2026-01-06")}, "Vertrag,Newsletter"},
		{"attachments", SearchParams{HasAttachments: &yes}, "Vertrag"},
		{"no attachments", SearchParams{HasAttachments: &no, AccountID: "a1"}, "Rechnung November,Urlaub"},
		{"query and account", SearchParams{Q: "alpha", AccountID: "a1"}, ""},
		{"query and filters", SearchParams{Q: "max", From: "anna", DateTo: day("2025-12-31")}, "Urlaub"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, total := e.search(t, tt.p)
			got := subjects(items)
			if tt.name == "query and account" {
				// alpha is in two messages of a1
				if total != 2 {
					t.Errorf("total = %d (%s)", total, got)
				}
				return
			}
			if got != tt.want || total != len(items) {
				t.Errorf("got %q (total %d), want %q", got, total, tt.want)
			}
		})
	}

	items, total := e.search(t, SearchParams{PageSize: 2, Page: 2})
	if total != 5 || subjects(items) != "Newsletter,Rechnung November" {
		t.Errorf("page 2 = %q, total %d", subjects(items), total)
	}
	items, _ = e.search(t, SearchParams{PageSize: 2, Page: 4})
	if len(items) != 0 {
		t.Errorf("page past the end = %q", subjects(items))
	}
	items, _ = e.search(t, SearchParams{Q: "max", SortDate: true})
	if subjects(items) != "<b>Bold</b> subject,Vertrag,Newsletter,Rechnung November,Urlaub" {
		t.Errorf("sort by date with a query = %q", subjects(items))
	}
}

func TestSearchIsolation(t *testing.T) {
	e := searchFixture(t)
	for _, q := range []string{"", "rechnung", "bodyword", "fremd"} {
		items, _ := e.search(t, SearchParams{Q: q})
		if strings.Contains(subjects(items), "fremd") {
			t.Errorf("%q returned another user's message", q)
		}
	}
	items, total := e.search(t, SearchParams{UserID: "u2", Q: "rechnung"})
	if total != 1 || items[0].Subject != "Rechnung fremd" {
		t.Errorf("u2 = %q", subjects(items))
	}
	folders, err := e.store.Folders(t.Context(), "u1")
	if err != nil || len(folders) != 2 || folders[0] != (FolderCount{AccountID: "a1", AccountName: "a1", Folder: "archive/2025", Messages: 2}) {
		t.Errorf("folders = %+v, %v", folders, err)
	}
	other, _ := e.store.Folders(t.Context(), "u2")
	if len(other) != 1 || other[0].AccountID != "b1" {
		t.Errorf("u2 folders = %+v", other)
	}
}

func TestSearchHostileQueries(t *testing.T) {
	e := searchFixture(t)
	inputs := []string{`"`, `*`, `(`, `)`, `-`, `NEAR`, `NEAR(`, `a OR b`, `foo"bar`, `"unterminated`, `NOT x`, `^x`, `subject:x`,
		`'`, `''`, `\`, `%`, `_`, `;DROP TABLE messages;--`, `a AND`, `AND OR NOT`, `"*"`, `**`, `rech**`, `{subject}:x`, `col:"x"`,
		`a + b`, `x"*`, "\x00", "é*", "日本語", "😀", strings.Repeat("(", 100), strings.Repeat(`"a" `, 60)}
	for _, q := range inputs {
		if _, _, err := e.store.Search(t.Context(), SearchParams{UserID: "u1", Q: q, Page: 1, PageSize: 10}); err != nil {
			t.Errorf("Search(%q): %v", q, err)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	alphabet := []rune(`abc "*()-:^{}+NEARORANDNOT\'%_` + "\t\n")
	for range 500 {
		n := r.IntN(30)
		q := make([]rune, n)
		for i := range q {
			q[i] = alphabet[r.IntN(len(alphabet))]
		}
		if _, _, err := e.store.Search(t.Context(), SearchParams{UserID: "u1", Q: string(q), Page: 1, PageSize: 10}); err != nil {
			t.Errorf("Search(%q): %v", string(q), err)
		}
	}
}
