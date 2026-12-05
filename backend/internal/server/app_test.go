package server

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/config"
)

type testApp struct {
	*app
	cfg config.Config
}

// newTestApp wires the server on a temp data dir; opts adjust the config.
func newTestApp(t *testing.T, opts ...func(*config.Config)) *testApp {
	t.Helper()
	cfg := config.Config{
		Port:        0,
		DataDir:     t.TempDir(),
		LogFormat:   "text",
		LogLevel:    "info",
		Environment: "test",
	}
	for _, o := range opts {
		o(&cfg)
	}
	a, err := New(cfg, slog.New(slog.DiscardHandler)).buildApp()
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	return &testApp{app: a, cfg: cfg}
}

// request runs one request through the full handler chain.
func (a *testApp) request(t *testing.T, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	return rec
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, want, rec.Body.String())
	}
}
