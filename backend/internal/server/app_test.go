package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/db"
)

const testJWTSecret = "test-jwt-secret-0123456789abcdef0123"

type testApp struct {
	*app
	cfg config.Config
}

// newTestApp wires the server on a temp data dir and database; opts adjust
// the config.
func newTestApp(t *testing.T, opts ...func(*config.Config)) *testApp {
	t.Helper()
	cfg := config.Config{
		DataDir:        t.TempDir(),
		LogFormat:      "text",
		LogLevel:       "info",
		Environment:    "test",
		JWTSecret:      testJWTSecret,
		AuthRateLimit:  0,
		AuthRateWindow: time.Minute,
	}
	for _, o := range opts {
		o(&cfg)
	}
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatalf("opening db: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	a, err := New(cfg, slog.New(slog.DiscardHandler), sqlDB).buildApp()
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

type testUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

const testPassword = "correct horse battery"

// register creates a user with testPassword and returns it with its token.
func (a *testApp) register(t *testing.T, email string) (testUser, string) {
	t.Helper()
	rec := a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"`+email+`","password":"`+testPassword+`"}`)
	expectStatus(t, rec, http.StatusCreated)
	var resp struct {
		Token string   `json:"token"`
		User  testUser `json:"user"`
	}
	decode(t, rec, &resp)
	if resp.Token == "" || resp.User.ID == "" {
		t.Fatalf("register response = %s", rec.Body.String())
	}
	return resp.User, resp.Token
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, want, rec.Body.String())
	}
}

// expectError checks status and error code.
func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	expectStatus(t, rec, status)
	var resp map[string]string
	decode(t, rec, &resp)
	if resp["code"] != code {
		t.Fatalf("code = %q, want %q; body: %s", resp["code"], code, rec.Body.String())
	}
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
}
