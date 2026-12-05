package archive

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/db"
)

var vocabulary = strings.Fields(`rechnung angebot vertrag urlaub termin meeting projekt bericht bestellung lieferung
	versicherung steuer konto zahlung erinnerung einladung newsletter update release server backup archiv postfach
	müller schmidt meier weber fischer wagner becker hoffmann schäfer koch richter klein wolf schröder neumann
	invoice order shipping delivery account payment reminder invitation report project schedule budget review`)

// seed inserts n messages with index rows directly, in one transaction. The
// text mixes the common words above with a few thousand generated ones in a
// skewed distribution, roughly like mail.
func seed(t testing.TB, sqlDB *sql.DB, n int) {
	t.Helper()
	r := rand.New(rand.NewPCG(7, 11))
	generated := make([]string, 5000)
	for i := range generated {
		b := make([]byte, 4+r.IntN(6))
		for j := range b {
			b[j] = byte('a' + r.IntN(26))
		}
		generated[i] = string(b)
	}
	word := func() string {
		if r.IntN(10) == 0 {
			return vocabulary[r.IntN(len(vocabulary))]
		}
		// Zipf-like: low indexes are much more frequent.
		return generated[int(float64(len(generated))*r.Float64()*r.Float64()*r.Float64())]
	}
	words := func(k int) string {
		out := make([]string, k)
		for i := range out {
			out[i] = word()
		}
		return strings.Join(out, " ")
	}
	err := db.InTx(t.Context(), sqlDB, func(tx *sql.Tx) error {
		msg, err := tx.Prepare(`INSERT INTO messages (user_id, sha256, size, sort_date, from_name, from_addr, subject, snippet, from_search, rcpt_search, created_at)
			VALUES ('u1', ?, 1000, ?, ?, ?, ?, ?, ?, 'max@example.com', 0) RETURNING id`)
		if err != nil {
			return err
		}
		fts, err := tx.Prepare("INSERT INTO messages_fts (rowid, subject, addresses, body, attachments) VALUES (?, ?, ?, ?, '')")
		if err != nil {
			return err
		}
		loc, err := tx.Prepare("INSERT INTO locations (message_id, account_id, folder, uid_validity, uid, first_seen_at) VALUES (?, 'a1', ?, 1, ?, 0)")
		if err != nil {
			return err
		}
		base := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
		for i := range n {
			name := vocabulary[r.IntN(len(vocabulary))]
			addr := fmt.Sprintf("%s%d@example.com", name, i%500)
			subject := words(5)
			body := words(150)
			var id int64
			if err := msg.QueryRow(fmt.Sprintf("%064x", i), base+int64(i)*3600, name, addr, subject, body[:min(200, len(body))],
				name+" "+addr).Scan(&id); err != nil {
				return err
			}
			if _, err := fts.Exec(id, subject, name+" "+addr+" max@example.com", body); err != nil {
				return err
			}
			if _, err := loc.Exec(id, fmt.Sprintf("archive/%d", 2015+i%10), i+1); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var perfQueries = []SearchParams{
	{Q: "rechnung"},
	{Q: "rechnung müller", SortDate: true},
	{Q: "ver*"},
	{Q: `"invoice order"`, AccountID: "a1", Folder: "archive/2019"},
	{From: "schmidt", HasAttachments: new(bool)},
	{},
}

func TestSearchPerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	if raceEnabled {
		// The race detector slows SQLite down 20-50x: the bound means
		// nothing and seeding alone takes minutes.
		t.Skip("timing bound does not apply under -race")
	}
	e := newEnv(t)
	seed(t, e.db, 20000)
	for _, p := range perfQueries {
		p.UserID, p.Page, p.PageSize = "u1", 3, 50
		start := time.Now()
		items, total, err := e.store.Search(t.Context(), p)
		d := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%+v: %v", p, d)
		if d > 500*time.Millisecond {
			t.Errorf("%+v took %v", p, d)
		}
		if p.Q == "rechnung" && (total < 1000 || len(items) != 50) {
			t.Errorf("rechnung: total %d, items %d", total, len(items))
		}
	}
}

func BenchmarkSearch(b *testing.B) {
	e := newEnv(b)
	seed(b, e.db, 20000)
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		p := perfQueries[i%len(perfQueries)]
		p.UserID, p.Page, p.PageSize = "u1", 1, 50
		if _, _, err := e.store.Search(b.Context(), p); err != nil {
			b.Fatal(err)
		}
	}
}
