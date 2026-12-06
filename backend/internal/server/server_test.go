package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/config"
)

func TestHealthAndVersion(t *testing.T) {
	a := newTestApp(t)
	for _, path := range []string{"/healthz", "/readyz", "/api/version", "/metrics"} {
		rec := a.request(t, http.MethodGet, path, "", "")
		expectStatus(t, rec, http.StatusOK)
	}
	rec := a.request(t, http.MethodGet, "/api/version", "", "")
	var v map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil || v["version"] == "" {
		t.Errorf("version body = %v (%v)", v, err)
	}
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	a := newTestApp(t)
	rec := a.request(t, http.MethodGet, "/healthz", "", "")
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers = %v", rec.Header())
	}
}

func TestReadyzFailsWhenDataDirIsNotWritable(t *testing.T) {
	a := newTestApp(t)
	tmp := filepath.Join(a.cfg.DataDir, "tmp")
	if err := os.RemoveAll(tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, a.request(t, http.MethodGet, "/readyz", "", ""), http.StatusServiceUnavailable)
}

func TestStartupFailsWhenDataDirIsAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(config.Config{DataDir: file}, slog.New(slog.DiscardHandler), nil).buildApp(); err == nil {
		t.Error("buildApp accepted a file as data dir")
	}
}

func TestStartupRemovesStaleStagingFiles(t *testing.T) {
	data := t.TempDir()
	tmp := filepath.Join(data, "tmp")
	os.MkdirAll(tmp, 0o700)
	old, fresh := filepath.Join(tmp, "stage-old.eml"), filepath.Join(tmp, "stage-fresh.eml")
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	past := time.Now().Add(-25 * time.Hour)
	os.Chtimes(old, past, past)

	newTestApp(t, withConfig(func(c *config.Config) { c.DataDir = data }))
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("stale staging file kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("fresh staging file removed")
	}
}

func TestSPAFallbackServesIndexWithCSP(t *testing.T) {
	static := t.TempDir()
	if err := os.WriteFile(filepath.Join(static, "index.html"), []byte("<html>postfach</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(static, "app.js"), []byte("console.log(1)"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t, withConfig(func(c *config.Config) { c.StaticDir = static }))

	rec := a.request(t, http.MethodGet, "/messages/42", "", "")
	expectStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "postfach") {
		t.Errorf("fallback body = %q", rec.Body.String())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP = %q", csp)
	}

	rec = a.request(t, http.MethodGet, "/app.js", "", "")
	expectStatus(t, rec, http.StatusOK)
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("static file served without CSP")
	}
}

func TestReadyzFailsWhenDatabaseIsClosed(t *testing.T) {
	logs, logger := captureLogs()
	a := newTestApp(t, withLogger(logger))
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	rec := a.request(t, http.MethodGet, "/readyz", "", "")
	expectStatus(t, rec, http.StatusServiceUnavailable)
	if body := strings.TrimSpace(rec.Body.String()); body != `{"status":"unavailable"}` {
		t.Errorf("body = %s", body)
	}
	out := logs.String()
	if !strings.Contains(out, "check=database") {
		t.Errorf("logs lack the failed check: %s", out)
	}
	if strings.Contains(out, "database is closed") {
		t.Errorf("logs contain the raw error: %s", out)
	}
}
