package blobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestStageAndCommit(t *testing.T) {
	s, dir := newStore(t)
	body := []byte("Subject: hi\r\n\r\nhello\r\n")
	st, err := s.Stage(bytes.NewReader(body), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if st.SHA256 != hashOf(body) || st.Size != int64(len(body)) || filepath.Dir(st.Path) != filepath.Join(dir, "tmp") {
		t.Fatalf("staged = %+v", st)
	}
	if err := s.Commit(st); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "messages", st.SHA256[:2], st.SHA256[2:4], st.SHA256+".eml")
	got, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("committed file = %q, %v", got, err)
	}
	if _, err := os.Stat(st.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("staged file left behind")
	}

	again, _ := s.Stage(bytes.NewReader(body), 1024)
	if err := s.Commit(again); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(again.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("second staged copy left behind")
	}
	entries, _ := os.ReadDir(filepath.Dir(want))
	if len(entries) != 1 {
		t.Errorf("files = %d, want 1", len(entries))
	}

	f, err := s.Open(st.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); !bytes.Equal(b, body) {
		t.Errorf("Open read %q", b)
	}
}

func TestStageTooLarge(t *testing.T) {
	s, dir := newStore(t)
	if _, err := s.Stage(strings.NewReader("12345"), 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Stage(strings.NewReader("1234"), 4); err != nil {
		t.Fatalf("exact size: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "tmp"))
	if len(entries) != 1 {
		t.Errorf("staging files = %d, want only the accepted one", len(entries))
	}
}

func TestOpenDetectsCorruption(t *testing.T) {
	s, _ := newStore(t)
	st, _ := s.Stage(strings.NewReader("original"), 100)
	if err := s.Commit(st); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Path(st.SHA256)
	if err := os.WriteFile(p, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(st.SHA256); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if err := s.Remove(st.SHA256); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(st.SHA256); err != nil {
		t.Errorf("removing a missing file: %v", err)
	}
}

func TestPathValidation(t *testing.T) {
	s, _ := newStore(t)
	for _, bad := range []string{"", "../../etc/passwd", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61)} {
		if _, err := s.Path(bad); !errors.Is(err, ErrBadHash) {
			t.Errorf("Path(%q) err = %v", bad, err)
		}
	}
	if _, err := s.Open("../x"); !errors.Is(err, ErrBadHash) {
		t.Errorf("Open with a bad hash: %v", err)
	}
}

func TestCleanStale(t *testing.T) {
	s, dir := newStore(t)
	old, _ := s.Stage(strings.NewReader("old"), 100)
	fresh, _ := s.Stage(strings.NewReader("fresh"), 100)
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old.Path, past, past); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "tmp", "readyz-1")
	os.WriteFile(other, nil, 0o600)
	os.Chtimes(other, past, past)

	n, err := s.CleanStale(24 * time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("CleanStale = %d, %v", n, err)
	}
	if _, err := os.Stat(old.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("old staging file kept")
	}
	if _, err := os.Stat(fresh.Path); err != nil {
		t.Error("fresh staging file removed")
	}
}
