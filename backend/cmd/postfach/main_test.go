package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/db"
)

func TestRunUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"bogus"}, &stdout, &stderr); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "usage: postfach") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestServeConfigErrorExitsOne(t *testing.T) {
	t.Setenv("PORT", "not-a-port")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"serve"}, &stdout, &stderr); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "PORT") || strings.Contains(stderr.String(), "not-a-port") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func setEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	return dir
}

func TestImportEMLUsage(t *testing.T) {
	setEnv(t)
	for _, args := range [][]string{
		{"import-eml"},
		{"import-eml", "--user", "a@example.com", "dir"},
		{"import-eml", "--account-label", "M", "dir"},
		{"import-eml", "--user", "a@example.com", "--account-label", "M"},
		{"import-eml", "--user", "a@example.com", "--account-label", "M", "one", "two"},
		{"import-eml", "--bogus"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "import-eml") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}

func TestImportEML(t *testing.T) {
	data := setEnv(t)
	sqlDB, err := db.Open(t.Context(), filepath.Join(data, "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	// The handle stays open during the import, like a running server.
	defer sqlDB.Close()
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('u1', 'max@example.com', 'x', 0)"); err != nil {
		t.Fatal(err)
	}
	export := t.TempDir()
	os.MkdirAll(filepath.Join(export, "Inbox"), 0o700)
	os.WriteFile(filepath.Join(export, "Inbox", "a.eml"), []byte("From: a@example.com\r\nSubject: canary-subject\r\n\r\nbody\r\n"), 0o600)

	var stdout, stderr bytes.Buffer
	code := run([]string{"import-eml", "--user", "max@example.com", "--account-label", "Mailstore", export}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "summary: files=1 stored=1") || strings.Contains(stdout.String(), "canary-subject") {
		t.Fatalf("exit %d\nstdout %q\nstderr %q", code, stdout.String(), stderr.String())
	}
	var n int
	sqlDB.QueryRow("SELECT count(*) FROM messages").Scan(&n)
	if n != 1 {
		t.Errorf("messages = %d", n)
	}

	stdout.Reset()
	code = run([]string{"import-eml", export, "--user", "max@example.com", "--account-label", "Mailstore"}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "duplicates=1") {
		t.Errorf("second run: exit %d, %q", code, stdout.String())
	}

	stderr.Reset()
	if code := run([]string{"import-eml", "--user", "nobody@example.com", "--account-label", "M", export}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "no Postfach user") {
		t.Errorf("unknown user: exit %d, %q", code, stderr.String())
	}
	stderr.Reset()
	if code := run([]string{"import-eml", "--user", "max@example.com", "--account-label", "M", filepath.Join(export, "missing")}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "missing or not readable") {
		t.Errorf("missing dir: exit %d, %q", code, stderr.String())
	}
}
