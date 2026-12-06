package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"
)

func openTemp(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "postfach.db")
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenAppliesMigrationsIdempotently(t *testing.T) {
	db, path := openTemp(t)
	files, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, db); got != len(files) {
		t.Errorf("user_version = %d, want %d", got, len(files))
	}

	again, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer again.Close()
	if got := userVersion(t, again); got != len(files) {
		t.Errorf("user_version after reopen = %d", got)
	}
}

func TestOpenSetsPragmas(t *testing.T) {
	db, _ := openTemp(t)
	var mode string
	var fk, timeout int
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" || fk != 1 || timeout != 30000 {
		t.Errorf("journal_mode=%s foreign_keys=%d busy_timeout=%d", mode, fk, timeout)
	}
}

func TestSecondHandleWaitsForWriteLock(t *testing.T) {
	first, path := openTemp(t)
	second, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	tx, err := first.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('a', 'a@example.com', 'x', 0)"); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		done <- InTx(context.Background(), second, func(tx *sql.Tx) error {
			_, err := tx.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('b', 'b@example.com', 'x', 0)")
			return err
		})
	}()

	select {
	case err := <-done:
		t.Fatalf("second writer finished while the lock was held: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("second writer failed instead of waiting: %v", err)
	}
	var n int
	if err := first.QueryRow("SELECT count(*) FROM users").Scan(&n); err != nil || n != 2 {
		t.Errorf("users = %d (%v)", n, err)
	}
}

func TestMigrateBrokenFileKeepsVersion(t *testing.T) {
	db, _ := openTemp(t)
	before := userVersion(t, db)
	files := fstest.MapFS{}
	entries, _ := fs.ReadDir(migrationFiles, "migrations")
	for _, e := range entries {
		body, _ := fs.ReadFile(migrationFiles, "migrations/"+e.Name())
		files[e.Name()] = &fstest.MapFile{Data: body}
	}
	next := len(entries) + 1
	files[fmtName(next, "good")] = &fstest.MapFile{Data: []byte("CREATE TABLE extra (x INTEGER) STRICT;")}
	files[fmtName(next+1, "broken")] = &fstest.MapFile{Data: []byte("CREATE TABLE nope (")}

	if err := migrate(t.Context(), db, files); err == nil {
		t.Fatal("migrate accepted a broken file")
	}
	if got := userVersion(t, db); got != before {
		t.Errorf("user_version = %d, want %d", got, before)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'extra'").Scan(&n); err != nil || n != 0 {
		t.Errorf("the good migration before the broken one was kept: %d (%v)", n, err)
	}
}

func TestMigrateRejectsGapsAndBadNames(t *testing.T) {
	db, _ := openTemp(t)
	for name, files := range map[string]fstest.MapFS{
		"gap":      {"0001_a.sql": {Data: []byte("")}, "0003_c.sql": {Data: []byte("")}},
		"bad name": {"1_a.sql": {Data: []byte("")}},
	} {
		if err := migrate(t.Context(), db, files); err == nil {
			t.Errorf("%s: migrate accepted it", name)
		}
	}
}

func TestInTxRollsBackOnError(t *testing.T) {
	db, _ := openTemp(t)
	boom := errors.New("boom")
	err := InTx(t.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('a', 'a@example.com', 'x', 0)"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM users").Scan(&n); err != nil || n != 0 {
		t.Errorf("users = %d (%v), want 0", n, err)
	}
}

func TestIsUniqueViolation(t *testing.T) {
	db, _ := openTemp(t)
	insert := "INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', 0)"
	if _, err := db.Exec(insert, "a", "a@example.com"); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(insert, "b", "A@EXAMPLE.COM")
	if !IsUniqueViolation(err) {
		t.Errorf("case-insensitive duplicate email: %v", err)
	}
	if IsUniqueViolation(errors.New("other")) {
		t.Error("plain error counted as unique violation")
	}
}

func fmtName(n int, name string) string {
	return fmt.Sprintf("%04d_%s.sql", n, name)
}

func TestMigration0005KeepsExistingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	all, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	upTo4 := fstest.MapFS{}
	for i := 1; i <= 4; i++ {
		names, _ := fs.Glob(all, fmt.Sprintf("%04d_*.sql", i))
		if len(names) != 1 {
			t.Fatalf("migration %d: %v", i, names)
		}
		body, _ := fs.ReadFile(all, names[0])
		upTo4[names[0]] = &fstest.MapFile{Data: body}
	}
	if err := migrate(t.Context(), old, upTo4); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO users (id, email, password_hash, created_at) VALUES ('u', 'a@example.com', 'x', 0)",
		"INSERT INTO accounts (id, user_id, kind, name, created_at, updated_at) VALUES ('a', 'u', 'imap', 'A', 0, 0)",
		"INSERT INTO runs (id, account_id, user_id, trigger, state, started_at) VALUES ('r', 'a', 'u', 'manual', 'succeeded', 0)",
		"INSERT INTO run_issues (run_id, folder, uid, code) VALUES ('r', 'f', 2, 'too_large')",
		"INSERT INTO folder_state (account_id, folder, uid_validity, last_uid, updated_at) VALUES ('a', 'f', 1, 5, 0)",
		"INSERT INTO sync_failures (account_id, folder, uid_validity, uid, attempts, code, given_up) VALUES ('a', 'f', 1, 3, 2, 'fetch_refused', 0)",
		"INSERT INTO sync_failures (account_id, folder, uid_validity, uid, attempts, code, given_up) VALUES ('a', 'f', 1, 4, 3, 'fetch_refused', 1)",
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	if err := migrate(t.Context(), old, all); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(all, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, old); got != len(files) {
		t.Errorf("user_version = %d, want %d", got, len(files))
	}
	var triage string
	if err := old.QueryRow("SELECT triage_json FROM accounts WHERE id = 'a'").Scan(&triage); err != nil || triage != "{}" {
		t.Errorf("triage_json of an existing account = %q (%v)", triage, err)
	}
	rows, err := old.Query("SELECT uid, attempts, code, given_up, size FROM sync_failures ORDER BY uid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var uid, attempts, givenUp, size int
		var code string
		if err := rows.Scan(&uid, &attempts, &code, &givenUp, &size); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d %d %s %d %d", uid, attempts, code, givenUp, size))
	}
	if want := []string{"3 2 fetch_refused 0 0", "4 3 fetch_refused 1 0"}; !slices.Equal(got, want) {
		t.Errorf("sync_failures = %v, want %v", got, want)
	}
	for table, want := range map[string]int{"run_issues": 1, "folder_state": 1, "runs": 1} {
		var n int
		if err := old.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s rows = %d (%v), want %d", table, n, err, want)
		}
	}
	if _, err := old.Exec("INSERT INTO sync_failures (account_id, folder, uid_validity, uid, attempts, code) VALUES ('a', 'f', 1, 9, 0, 'too_large')"); err != nil {
		t.Fatal(err)
	}
	var size int
	if err := old.QueryRow("SELECT size FROM sync_failures WHERE uid = 9").Scan(&size); err != nil || size != 0 {
		t.Errorf("default size = %d (%v)", size, err)
	}
}
