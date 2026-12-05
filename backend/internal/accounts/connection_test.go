package accounts

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/db"
)

func TestUpdateKeepsPasswordOnlyForSameConnection(t *testing.T) {
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "postfach.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if _, err := sqlDB.Exec("INSERT INTO users (id, email, password_hash, created_at) VALUES ('u1', 'u1@example.com', 'x', 0)"); err != nil {
		t.Fatal(err)
	}
	s := NewStore(sqlDB, []byte("0123456789abcdef0123456789abcdef"), nil)
	in := validInput()
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	a, err := s.Create(t.Context(), "u1", in)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Input){
		"host":         func(in *Input) { in.Host = "evil.example.com" },
		"unicode host": func(in *Input) { in.Host = "imap.example.coᴍ" },
		"port":         func(in *Input) { in.Port = 1993 },
		"security":     func(in *Input) { in.Security = "none" },
		"username":     func(in *Input) { in.Username = "other" },
	} {
		up := validInput()
		up.Password = nil
		change(&up)
		if err := up.Validate(false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update(t.Context(), "u1", a.ID, up); !errors.Is(err, ErrPasswordRequired) {
			t.Errorf("%s changed without password: %v", name, err)
		}
	}
	same := validInput()
	same.Password = nil
	same.Name = "Renamed"
	same.Host = "IMAP.example.com"
	if err := same.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(t.Context(), "u1", a.ID, same); err != nil {
		t.Errorf("unchanged connection: %v", err)
	}
	if p, _ := s.Credentials(t.Context(), "u1", a.ID); p.Password != "secret" {
		t.Error("stored password lost")
	}
}

func TestSameHostFoldsASCIIOnly(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"imap.example.com", "IMAP.Example.COM", true},
		{"imap.kk.example", "imap.KK.example", false},
		{"imap.ss.example", "imap.ſſ.example", false},
		{"münchen.example", "MüNCHEN.example", true},
		{"münchen.example", "MÜNCHEN.example", false},
	} {
		if got := sameHost(tc.a, tc.b); got != tc.want {
			t.Errorf("sameHost(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
