package accounts

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

func ptr[T any](v T) *T { return &v }

func validInput() Input {
	return Input{Name: " Mail ", Host: " imap.example.com ", Username: "u", Password: ptr("secret")}
}

func TestValidateDefaultsAndNormalises(t *testing.T) {
	in := validInput()
	in.Folders = []imapx.Selection{{Name: "archive"}, {Name: "sent"}, {Name: "archive", IncludeSubfolders: true}}
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	if in.Name != "Mail" || in.Host != "imap.example.com" || in.Port != 993 || in.Security != "tls" {
		t.Errorf("normalised = %+v", in)
	}
	if len(in.Folders) != 2 || !in.Folders[0].IncludeSubfolders {
		t.Errorf("folders = %+v", in.Folders)
	}

	update := validInput()
	update.Password = ptr("")
	if err := update.Validate(false); err != nil || update.Password != nil {
		t.Errorf("update without password: %v, %v", err, update.Password)
	}
	create := validInput()
	create.Password = nil
	if err := create.Validate(true); err == nil {
		t.Error("create without password accepted")
	}
}

func TestValidateRejects(t *testing.T) {
	for name, change := range map[string]func(*Input){
		"control in name": func(in *Input) { in.Name = "a\x00b" },
		"port":            func(in *Input) { in.Port = -1 },
		"host slash":      func(in *Input) { in.Host = "imap.example.com/x" },
		"long password":   func(in *Input) { in.Password = ptr(strings.Repeat("x", 1025)) },
		"too many folders": func(in *Input) {
			for i := range 201 {
				in.Folders = append(in.Folders, imapx.Selection{Name: strings.Repeat("f", i+1)})
			}
		},
		"invalid utf8 folder": func(in *Input) { in.Folders = []imapx.Selection{{Name: "\xff"}} },
	} {
		in := validInput()
		change(&in)
		if err := in.Validate(true); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestConnInputValidate(t *testing.T) {
	in := ConnInput{Host: "h", Username: "u"}
	if err := in.Validate(); err == nil {
		t.Error("no password and no account accepted")
	}
	in = ConnInput{Host: "h", Username: "u", AccountID: "x", Password: ptr("")}
	if err := in.Validate(); err != nil || in.Password != nil {
		t.Errorf("account without password: %v %v", err, in.Password)
	}
}

func TestStoreScopesAndEncrypts(t *testing.T) {
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	for _, u := range []string{"u1", "u2"} {
		if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', 0)", u, u+"@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	s := NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), nil)
	ctx := t.Context()

	in := validInput()
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	a, err := s.Create(ctx, "u1", in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "u2", a.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("other user's Get = %v", err)
	}
	if _, err := s.Credentials(ctx, "u2", a.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("other user's Credentials = %v", err)
	}
	if err := s.Delete(ctx, "u2", a.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("other user's Delete = %v", err)
	}
	p, err := s.Credentials(ctx, "u1", a.ID)
	if err != nil || p.Password != "secret" || p.Host != "imap.example.com" {
		t.Fatalf("Credentials = %+v, %v", p, err)
	}

	other := NewStore(sqlDB, []byte("fedcba9876543210fedcba9876543210"), nil)
	_, err = other.Credentials(ctx, "u1", a.ID)
	if !errors.Is(err, ErrUndecryptable) || strings.Contains(err.Error(), "secret") {
		t.Errorf("wrong key: %v", err)
	}
}

func TestFindOrCreateImport(t *testing.T) {
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	for _, u := range []string{"u1", "u2"} {
		sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', 0)", u, u+"@example.com")
	}
	s := NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), nil)
	a, err := s.FindOrCreateImport(t.Context(), "u1", " Mailstore ")
	if err != nil || a.Kind != KindImport || a.Name != "Mailstore" || a.HasPassword || !a.Enabled {
		t.Fatalf("created = %+v, %v", a, err)
	}
	again, err := s.FindOrCreateImport(t.Context(), "u1", "Mailstore")
	if err != nil || again.ID != a.ID {
		t.Errorf("second call = %+v, %v", again, err)
	}
	other, _ := s.FindOrCreateImport(t.Context(), "u2", "Mailstore")
	if other.ID == a.ID {
		t.Error("another user reuses the account")
	}
	if _, err := s.FindOrCreateImport(t.Context(), "u1", " "); err == nil {
		t.Error("empty label accepted")
	}
	if _, err := s.Credentials(t.Context(), "u1", a.ID); !errors.Is(err, ErrNotIMAP) {
		t.Errorf("Credentials of an import account = %v", err)
	}
}
