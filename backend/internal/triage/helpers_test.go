package triage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
)

var testNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type env struct {
	t       *testing.T
	srv     *imapfake.Server
	fake    *llmtest.Fake
	svc     *Service
	acc     accounts.Account
	userID  string
	logs    *bytes.Buffer
	reserve *reserver
	db      *sql.DB
	cancel  context.CancelFunc
}

type reserver struct {
	mu   sync.Mutex
	held map[string]bool
}

func (r *reserver) Reserve(id string) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held[id] {
		return nil, false
	}
	r.held[id] = true
	return func() { r.mu.Lock(); delete(r.held, id); r.mu.Unlock() }, true
}

func ptr[T any](v T) *T { return &v }

// newEnv builds a service over a fake IMAP server and a scripted LLM, with
// one mailbox that has a paperless folder and one Kontor target.
func newEnv(t *testing.T, mutate func(*accounts.Input), opts ...imapfake.Option) *env {
	t.Helper()
	srv := imapfake.New(t, opts...)
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('u1', 'u1@example.com', 'x', 0)"); err != nil {
		t.Fatal(err)
	}
	store := accounts.NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), nil)
	host, port := srv.Addr()
	in := accounts.Input{
		Name: "Mail", Host: host, Port: port, Username: imapfake.DefaultUser, Password: ptr(imapfake.DefaultPassword),
		Triage: &accounts.TriageConfig{PaperlessFolder: "Paperless", KontorFolders: []accounts.KontorTarget{{Label: "Kontor", Folder: "Kontor"}}},
	}
	if mutate != nil {
		mutate(&in)
	}
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	acc, err := store.Create(t.Context(), "u1", in)
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	fake := llmtest.New()
	r := &reserver{held: map[string]bool{}}
	svc := &Service{
		Accounts: store, Dialer: imapx.Dialer{RootCAs: srv.RootCAs()}, LLM: fake, Reserve: r.Reserve,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now:    func() time.Time { return testNow },
	}
	runs := NewRunStore(sqlDB)
	svc.Runs, svc.Guard = runs, runs
	bg, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	svc.Bind(bg, wg)
	t.Cleanup(func() { cancel(); wg.Wait() })
	return &env{t: t, srv: srv, fake: fake, svc: svc, acc: acc, userID: "u1", logs: logs, reserve: r, db: sqlDB, cancel: cancel}
}

func (e *env) propose(after uint32) Proposal {
	e.t.Helper()
	p, err := e.svc.Propose(e.t.Context(), e.userID, e.acc.ID, after)
	if err != nil {
		e.t.Fatalf("Propose: %v", err)
	}
	return p
}

func (e *env) kontorKey() string { return e.acc.Triage.KontorFolders[0].ID }

func rawMail(from, subject, date, body string) []byte {
	h := "From: " + from + "\r\nSubject: " + subject + "\r\n"
	if date != "" {
		h += "Date: " + date + "\r\n"
	}
	return []byte(h + "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n")
}

func (e *env) addMails(n int) {
	for i := range n {
		e.srv.Append("INBOX", rawMail(fmt.Sprintf("s%d@example.com", i), fmt.Sprintf("subject %d", i), "Mon, 02 Jun 2025 10:00:00 +0000", fmt.Sprintf("body %d", i)), testNow)
	}
}

type decideFunc func(m mailInput) llmItem

// answer scripts the LLM: every request is answered by decide for each mail.
func (e *env) answer(decide decideFunc) {
	e.fake.Func = func(req llm.Request) (json.RawMessage, error) {
		var in input
		if err := json.Unmarshal([]byte(req.Input), &in); err != nil {
			return nil, err
		}
		a := llmAnswer{Items: []llmItem{}}
		for _, m := range in.Mails {
			it := decide(m)
			it.ID = m.ID
			a.Items = append(a.Items, it)
		}
		return json.Marshal(a)
	}
}

func always(disposition string, keys ...string) decideFunc {
	return func(mailInput) llmItem {
		return llmItem{CopyTo: append([]string{}, keys...), Disposition: disposition, Reason: ReasonOther}
	}
}

func requestInputs(t *testing.T, f *llmtest.Fake) []input {
	t.Helper()
	var out []input
	for _, r := range f.Requests() {
		var in input
		if err := json.Unmarshal([]byte(r.Input), &in); err != nil {
			t.Fatal(err)
		}
		out = append(out, in)
	}
	return out
}

func trashAttr() imap.MailboxAttr { return imap.MailboxAttrTrash }

func selection(s string) imapx.Selection {
	if name, ok := strings.CutSuffix(s, "+"); ok {
		return imapx.Selection{Name: name, IncludeSubfolders: true}
	}
	return imapx.Selection{Name: s}
}
