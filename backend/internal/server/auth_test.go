package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

func TestRegistrationOnlyForFirstUser(t *testing.T) {
	a := newTestApp(t)
	rec := a.request(t, http.MethodGet, "/api/v1/auth/config", "", "")
	expectStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"registrationOpen":true`) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("config before = %s %v", rec.Body.String(), rec.Header())
	}

	user, _ := a.register(t, "first@example.com")
	if user.Email != "first@example.com" {
		t.Errorf("user = %+v", user)
	}
	expectError(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"second@example.com","password":"`+testPassword+`"}`),
		http.StatusForbidden, "registration_closed")

	rec = a.request(t, http.MethodGet, "/api/v1/auth/config", "", "")
	if !strings.Contains(rec.Body.String(), `"registrationOpen":false`) {
		t.Errorf("config after = %s", rec.Body.String())
	}
}

func TestRegistrationEnabledAllowsMore(t *testing.T) {
	a := newTestApp(t, func(c *config.Config) { c.Registration = config.RegistrationOpen })
	a.register(t, "one@example.com")
	a.register(t, "two@example.com")
	expectError(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"ONE@example.com","password":"`+testPassword+`"}`),
		http.StatusConflict, "email_taken")
}

func TestRegistrationClosed(t *testing.T) {
	a := newTestApp(t, func(c *config.Config) { c.Registration = config.RegistrationClosed })
	expectError(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"one@example.com","password":"`+testPassword+`"}`),
		http.StatusForbidden, "registration_closed")
}

func TestRegisterValidation(t *testing.T) {
	a := newTestApp(t)
	for name, body := range map[string]string{
		"short password": `{"email":"a@example.com","password":"short"}`,
		"long password":  `{"email":"a@example.com","password":"` + strings.Repeat("x", 73) + `"}`,
		"bad email":      `{"email":"nope","password":"` + testPassword + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", body), http.StatusBadRequest, "invalid_input")
		})
	}
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"a@example.com","password":"x","extra":1}`), http.StatusBadRequest)
}

func TestLogin(t *testing.T) {
	a := newTestApp(t)
	user, _ := a.register(t, "max@example.com")

	rec := a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":" MAX@example.com ","password":"`+testPassword+`"}`)
	expectStatus(t, rec, http.StatusOK)
	var resp struct {
		Token string   `json:"token"`
		User  testUser `json:"user"`
	}
	decode(t, rec, &resp)
	if resp.User.ID != user.ID || resp.Token == "" {
		t.Fatalf("login = %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "$2a$") {
		t.Errorf("login response leaks the hash: %s", rec.Body.String())
	}

	wrong := a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":"max@example.com","password":"wrong password"}`)
	expectError(t, wrong, http.StatusUnauthorized, "invalid_credentials")
	unknown := a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":"who@example.com","password":"wrong password"}`)
	expectError(t, unknown, http.StatusUnauthorized, "invalid_credentials")
	if wrong.Body.String() != unknown.Body.String() {
		t.Errorf("unknown email and wrong password answer differently: %q vs %q", wrong.Body, unknown.Body)
	}

	me := a.request(t, http.MethodGet, "/api/v1/auth/me", resp.Token, "")
	expectStatus(t, me, http.StatusOK)
	if !strings.Contains(me.Body.String(), user.ID) {
		t.Errorf("me = %s", me.Body.String())
	}
}

func signToken(t *testing.T, secret, sub string, expires time.Time, version int) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, middleware.JWTClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: sub, ExpiresAt: jwt.NewNumericDate(expires)},
		TokenVersion:     version,
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestProtectedRoutesNeedAValidToken(t *testing.T) {
	a := newTestApp(t)
	user, token := a.register(t, "max@example.com")
	for name, tok := range map[string]string{
		"missing":      "",
		"garbage":      "not-a-jwt",
		"expired":      signToken(t, testJWTSecret, user.ID, time.Now().Add(-time.Minute), 0),
		"wrong secret": signToken(t, "another-secret-0123456789abcdef0123", user.ID, time.Now().Add(time.Hour), 0),
		"unknown user": signToken(t, testJWTSecret, uuid.NewString(), time.Now().Add(time.Hour), 0),
	} {
		t.Run(name, func(t *testing.T) {
			expectStatus(t, a.request(t, http.MethodGet, "/api/v1/auth/me", tok, ""), http.StatusUnauthorized)
		})
	}
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/auth/me", token, ""), http.StatusOK)
}

func TestTokenLifetimeIsSevenDays(t *testing.T) {
	a := newTestApp(t)
	_, token := a.register(t, "max@example.com")
	var claims middleware.JWTClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &claims); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(claims.ExpiresAt.Time); d < 7*24*time.Hour-time.Minute || d > 7*24*time.Hour {
		t.Errorf("token lifetime = %v", d)
	}
}

func TestChangePasswordEndsOtherSessions(t *testing.T) {
	a := newTestApp(t)
	_, oldToken := a.register(t, "max@example.com")

	expectError(t, a.request(t, http.MethodPut, "/api/v1/settings/password", oldToken,
		`{"currentPassword":"wrong password","newPassword":"another password"}`), http.StatusForbidden, "wrong_password")
	expectError(t, a.request(t, http.MethodPut, "/api/v1/settings/password", oldToken,
		`{"currentPassword":"`+testPassword+`","newPassword":"short"}`), http.StatusBadRequest, "invalid_input")

	rec := a.request(t, http.MethodPut, "/api/v1/settings/password", oldToken,
		`{"currentPassword":"`+testPassword+`","newPassword":"another password"}`)
	expectStatus(t, rec, http.StatusOK)
	var resp struct {
		Token string `json:"token"`
	}
	decode(t, rec, &resp)

	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/auth/me", oldToken, ""), http.StatusUnauthorized)
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/auth/me", resp.Token, ""), http.StatusOK)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":"max@example.com","password":"`+testPassword+`"}`), http.StatusUnauthorized)
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":"max@example.com","password":"another password"}`), http.StatusOK)
}

func TestAuthRateLimit(t *testing.T) {
	a := newTestApp(t, func(c *config.Config) { c.AuthRateLimit = 3 })
	body := `{"email":"max@example.com","password":"wrong password"}`
	for range 3 {
		expectStatus(t, a.request(t, http.MethodPost, "/api/v1/auth/login", "", body), http.StatusUnauthorized)
	}
	expectError(t, a.request(t, http.MethodPost, "/api/v1/auth/login", "", body), http.StatusTooManyRequests, "rate_limited")
	expectStatus(t, a.request(t, http.MethodPost, "/api/v1/auth/register", "", body), http.StatusTooManyRequests)
	expectStatus(t, a.request(t, http.MethodGet, "/api/v1/auth/config", "", ""), http.StatusOK)
}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// TestEveryAPIRouteRequiresAuth walks every protected route and expects 401
// without a token. It covers new routes automatically.
func TestEveryAPIRouteRequiresAuth(t *testing.T) {
	a := newTestApp(t)
	if len(a.patterns) == 0 {
		t.Fatal("no protected routes recorded")
	}
	for _, pattern := range a.patterns {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok {
			t.Fatalf("pattern %q has no method", pattern)
		}
		path = pathParam.ReplaceAllStringFunc(path, func(string) string { return uuid.NewString() })
		t.Run(pattern, func(t *testing.T) {
			rec := a.request(t, method, path, "", "")
			expectStatus(t, rec, http.StatusUnauthorized)
		})
	}
}

func TestAuthLogsNoCredentials(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	cfg := config.Config{DataDir: t.TempDir(), JWTSecret: testJWTSecret, AuthRateWindow: time.Minute}
	app, err := New(cfg, logger, sqlDB).buildApp()
	if err != nil {
		t.Fatal(err)
	}
	a := &testApp{app: app, cfg: cfg}

	const email, password = "canary-user@example.com", "canary-password-1"
	rec := a.request(t, http.MethodPost, "/api/v1/auth/register", "", `{"email":"`+email+`","password":"`+password+`"}`)
	expectStatus(t, rec, http.StatusCreated)
	var resp struct {
		Token string `json:"token"`
	}
	decode(t, rec, &resp)
	a.request(t, http.MethodPost, "/api/v1/auth/login", "", `{"email":"`+email+`","password":"wrong-canary-password"}`)
	a.request(t, http.MethodPut, "/api/v1/settings/password", resp.Token, `{"currentPassword":"`+password+`","newPassword":"canary-new-password"}`)

	logs := buf.String()
	for _, canary := range []string{"canary-user", password, "wrong-canary-password", "canary-new-password", resp.Token} {
		if strings.Contains(logs, canary) {
			t.Errorf("logs contain %q:\n%s", canary, logs)
		}
	}
}
