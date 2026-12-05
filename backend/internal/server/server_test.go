package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestReadyzFailsWhenDataDirIsAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t, withConfig(func(c *config.Config) { c.DataDir = file }))
	expectStatus(t, a.request(t, http.MethodGet, "/readyz", "", ""), http.StatusServiceUnavailable)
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
