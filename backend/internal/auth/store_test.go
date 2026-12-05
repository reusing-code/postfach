package auth

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return NewStore(sqlDB)
}

func TestStore(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()

	if has, err := s.HasUsers(ctx); err != nil || has {
		t.Fatalf("HasUsers on empty db = %v, %v", has, err)
	}
	u := User{ID: "u1", Email: "Max@Example.com", PasswordHash: "h", CreatedAt: time.Unix(1700000000, 0).UTC()}
	if err := s.Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, User{ID: "u2", Email: "max@example.COM", PasswordHash: "h"}); !errors.Is(err, db.ErrConflict) {
		t.Errorf("duplicate email: %v", err)
	}
	if has, _ := s.HasUsers(ctx); !has {
		t.Error("HasUsers = false after create")
	}

	got, err := s.ByEmail(ctx, "max@example.com")
	if err != nil || got != u {
		t.Errorf("ByEmail = %+v, %v; want %+v", got, err, u)
	}
	if _, err := s.ByID(ctx, "nope"); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("ByID unknown: %v", err)
	}
	if _, err := s.TokenVersion(ctx, "nope"); !errors.Is(err, middleware.ErrUnknownUser) {
		t.Errorf("TokenVersion unknown: %v", err)
	}

	v, err := s.SetPassword(ctx, "u1", "h2")
	if err != nil || v != 1 {
		t.Fatalf("SetPassword = %d, %v", v, err)
	}
	if tv, _ := s.TokenVersion(ctx, "u1"); tv != 1 {
		t.Errorf("TokenVersion = %d, want 1", tv)
	}
	if got, _ := s.ByID(ctx, "u1"); got.PasswordHash != "h2" {
		t.Errorf("hash = %q", got.PasswordHash)
	}
	if _, err := s.SetPassword(ctx, "nope", "h"); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("SetPassword unknown: %v", err)
	}
}

func TestCheckEmailAndPassword(t *testing.T) {
	for email, ok := range map[string]bool{
		"a@b": true, "max@example.com": true, "ab": false, "a@@b": false, "@ab": false, "ab@": false,
		"a b@c": false, "a@b\n": false, string(make([]byte, 255)) + "@x": false,
	} {
		if got := checkEmail(email) == ""; got != ok {
			t.Errorf("checkEmail(%q) ok = %v, want %v", email, got, ok)
		}
	}
	for pw, ok := range map[string]bool{"1234567": false, "12345678": true, string(make([]byte, 72)): true, string(make([]byte, 73)): false} {
		if got := checkNewPassword(pw) == ""; got != ok {
			t.Errorf("checkNewPassword(len %d) ok = %v, want %v", len(pw), got, ok)
		}
	}
}
