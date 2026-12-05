package middleware

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var testSecret = []byte("test-secret-0123456789abcdef0123")

func sign(t *testing.T, claims jwt.Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func signJWT(t *testing.T, sub string) string {
	return sign(t, jwt.RegisteredClaims{Subject: sub, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))})
}

func signVersioned(t *testing.T, sub string, version int) string {
	return sign(t, JWTClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: sub, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
		TokenVersion:     version,
	})
}

func probe(t *testing.T, mw Middleware, auth string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var got string
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = GetUserID(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest("GET", "/x", nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, got
}

func TestAuthJWT(t *testing.T) {
	mw := Auth(testSecret)

	rec, user := probe(t, mw, "Bearer "+signJWT(t, "u1"))
	if rec.Code != http.StatusNoContent || user != "u1" {
		t.Fatalf("valid jwt: %d %q", rec.Code, user)
	}

	algNone := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ1MSJ9."
	for name, header := range map[string]string{
		"missing":    "",
		"not bearer": "Basic abc",
		"lowercase":  "bearer " + signJWT(t, "u1"),
		"garbage":    "Bearer nope",
		"alg none":   "Bearer " + algNone,
		"wrong secret": "Bearer " + func() string {
			s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{Subject: "u1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}).SignedString([]byte("other"))
			return s
		}(),
		"empty subject": "Bearer " + signJWT(t, ""),
		"expired":       "Bearer " + sign(t, jwt.RegisteredClaims{Subject: "u1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute))}),
		"no expiry":     "Bearer " + sign(t, jwt.RegisteredClaims{Subject: "u1"}),
	} {
		t.Run(name, func(t *testing.T) {
			rec, user := probe(t, mw, header)
			if rec.Code != http.StatusUnauthorized || user != "" {
				t.Fatalf("status = %d, user = %q", rec.Code, user)
			}
		})
	}
}

type fakeVersions map[string]int

func (f fakeVersions) TokenVersion(_ context.Context, userID string) (int, error) {
	if userID == "broken" {
		return 0, errors.New("db down")
	}
	v, ok := f[userID]
	if !ok {
		return 0, ErrUnknownUser
	}
	return v, nil
}

func TestAuth_TokenVersions(t *testing.T) {
	mw := Auth(testSecret, WithTokenVersions(fakeVersions{"u0": 0, "u2": 2}), WithAuthLogger(slog.New(slog.DiscardHandler)))
	tests := []struct {
		name  string
		token string
		want  int
	}{
		{"current version", signVersioned(t, "u2", 2), http.StatusNoContent},
		{"old version", signVersioned(t, "u2", 1), http.StatusUnauthorized},
		{"no version claim counts as 0", signJWT(t, "u0"), http.StatusNoContent},
		{"no version claim after a bump", signJWT(t, "u2"), http.StatusUnauthorized},
		{"unknown user", signVersioned(t, "gone", 0), http.StatusUnauthorized},
		{"store error", signVersioned(t, "broken", 0), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec, _ := probe(t, mw, "Bearer "+tt.token); rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestAuthLogsNeverContainToken(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), Logging(logger), Auth(testSecret, WithAuthLogger(logger)))

	token := signJWT(t, "u1")
	for _, tok := range []string{token, "garbage-token-canary"} {
		req := httptest.NewRequest("GET", "/api/v1/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if strings.Contains(buf.String(), token) || strings.Contains(buf.String(), "garbage-token-canary") {
		t.Fatalf("log contains a token: %s", buf.String())
	}
	if buf.Len() == 0 {
		t.Fatal("expected request logs")
	}
}
