package backup

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

type hookCleaner struct {
	accounts.MessageCleaner
	onDelete func()
}

func (c hookCleaner) DeleteAccountMessages(ctx context.Context, tx *sql.Tx, userID, accountID string) ([]string, error) {
	if c.onDelete != nil {
		c.onDelete()
	}
	return c.MessageCleaner.DeleteAccountMessages(ctx, tx, userID, accountID)
}

type deleteEnv struct {
	*env
	m        *Manager
	wg       *sync.WaitGroup
	handler  *accounts.Handler
	onDelete func()
}

func newDeleteEnv(t *testing.T) (*deleteEnv, string) {
	srv := imapfake.New(t)
	srv.AddFolder("INBOX", 1)
	srv.Append("INBOX", mail("1"), time.Now())
	e := newEnv(t, srv, 1<<20)
	acc := e.account(srv, sel("INBOX"))
	d := &deleteEnv{env: e, wg: &sync.WaitGroup{}}
	d.m = NewManager(e.engine, e.accounts, e.runs, slog.New(slog.DiscardHandler))
	d.m.Bind(t.Context(), d.wg)
	store := accounts.NewStore(e.db, []byte("0123456789abcdef0123456789abcdef"),
		hookCleaner{MessageCleaner: archive.NewStore(e.db, e.blobs), onDelete: func() {
			if d.onDelete != nil {
				d.onDelete()
			}
		}})
	d.handler = accounts.NewHandler(store, e.engine.Dialer, slog.New(slog.DiscardHandler))
	d.handler.SetBackupInfo(NewDecorator(d.m, e.runs))
	return d, acc
}

func (d *deleteEnv) delete(acc string) int {
	r := httptest.NewRequest(http.MethodDelete, "/accounts/"+acc, nil)
	r.SetPathValue("id", acc)
	r = r.WithContext(middleware.SetUserID(r.Context(), userID))
	w := httptest.NewRecorder()
	d.handler.Delete(w, r)
	return w.Code
}

func TestStartRefusedWhileDeleting(t *testing.T) {
	d, acc := newDeleteEnv(t)
	d.onDelete = func() {
		if _, err := d.m.Start(t.Context(), userID, acc, TriggerManual); !errors.Is(err, ErrRunning) {
			t.Errorf("Start during delete = %v, want ErrRunning", err)
		}
		if queued, err := d.m.StartAll(t.Context(), userID, TriggerAll); err != nil || len(queued) != 0 {
			t.Errorf("StartAll during delete = %v, %v", queued, err)
		}
		if n := d.count("SELECT count(*) FROM runs WHERE account_id = ?", acc); n != 0 {
			t.Errorf("runs during delete = %d", n)
		}
		if !d.m.Busy(acc) {
			t.Error("account not reserved during delete")
		}
	}
	if code := d.delete(acc); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if d.m.Busy(acc) {
		t.Error("reservation kept after delete")
	}
	if _, err := d.m.Start(t.Context(), userID, acc, TriggerManual); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("Start after delete = %v, want not found", err)
	}
}

func TestDeleteRefusedWhileStarting(t *testing.T) {
	d, acc := newDeleteEnv(t)
	inStart, proceed := make(chan struct{}), make(chan struct{})
	d.m.afterNewRun = func() {
		close(inStart)
		<-proceed
	}
	started := make(chan error, 1)
	go func() {
		_, err := d.m.Start(context.WithoutCancel(t.Context()), userID, acc, TriggerManual)
		started <- err
	}()
	<-inStart
	if code := d.delete(acc); code != http.StatusConflict {
		t.Errorf("delete while starting = %d, want 409", code)
	}
	if n := d.count("SELECT count(*) FROM accounts WHERE id = ?", acc); n != 1 {
		t.Errorf("account rows = %d, the refused delete removed it", n)
	}
	close(proceed)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	d.wg.Wait()
	if n := d.count("SELECT count(*) FROM runs WHERE account_id = ? AND state = 'succeeded'", acc); n != 1 {
		t.Errorf("succeeded runs = %d", n)
	}
	if code := d.delete(acc); code != http.StatusNoContent {
		t.Errorf("delete after the run = %d", code)
	}
}

func TestStartAfterConcurrentDeleteIsNotFound(t *testing.T) {
	d, acc := newDeleteEnv(t)
	d.m.afterPreCheck = func() {
		if err := d.accounts.Delete(t.Context(), userID, acc); err != nil {
			t.Errorf("delete: %v", err)
		}
	}
	_, err := d.m.Start(t.Context(), userID, acc, TriggerManual)
	if !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("Start = %v, want not found", err)
	}
	if n := d.count("SELECT count(*) FROM runs"); n != 0 {
		t.Errorf("runs = %d", n)
	}
	if d.m.Busy(acc) {
		t.Error("account left reserved")
	}
}
