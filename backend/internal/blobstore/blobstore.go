// Package blobstore keeps raw messages as content-addressed files:
// DATA_DIR/messages/ab/cd/<sha256>.eml, staged in DATA_DIR/tmp (same
// filesystem, so the final step is an atomic rename).
package blobstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrTooLarge = errors.New("message too large")
	ErrCorrupt  = errors.New("message file does not match its hash")
	ErrBadHash  = errors.New("invalid message hash")
)

type Store struct {
	messages string
	tmp      string
	sync     bool
}

type Option func(*Store)

// WithoutSync skips fsync (performance tests only).
func WithoutSync() Option { return func(s *Store) { s.sync = false } }

// New creates the messages and tmp directories below dataDir.
func New(dataDir string, opts ...Option) (*Store, error) {
	s := &Store{messages: filepath.Join(dataDir, "messages"), tmp: filepath.Join(dataDir, "tmp"), sync: true}
	for _, o := range opts {
		o(s)
	}
	for _, dir := range []string{s.messages, s.tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("creating %s: %w", dir, err)
		}
	}
	return s, nil
}

// Staged is a message written to the staging directory and hashed.
type Staged struct {
	Path   string
	SHA256 string
	Size   int64
}

// Stage streams r into a temp file while hashing it. More than max bytes is
// ErrTooLarge (nothing is kept). The file is fsynced.
func (s *Store) Stage(r io.Reader, max int64) (*Staged, error) {
	f, err := os.CreateTemp(s.tmp, "stage-*.eml")
	if err != nil {
		return nil, fmt.Errorf("creating staging file: %w", err)
	}
	discard := func(err error) (*Staged, error) {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, max+1))
	if err != nil {
		return discard(fmt.Errorf("staging message: %w", err))
	}
	if n > max {
		return discard(ErrTooLarge)
	}
	if s.sync {
		if err := f.Sync(); err != nil {
			return discard(fmt.Errorf("syncing staged message: %w", err))
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return nil, fmt.Errorf("closing staged message: %w", err)
	}
	return &Staged{Path: f.Name(), SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, nil
}

// Commit moves a staged file to its final place. If the file exists already
// (same content), the staged copy is removed.
func (s *Store) Commit(st *Staged) error {
	final, err := s.Path(st.SHA256)
	if err != nil {
		return err
	}
	if _, err := os.Stat(final); err == nil {
		os.Remove(st.Path)
		return nil
	}
	dir := filepath.Dir(final)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating message dir: %w", err)
	}
	if err := os.Rename(st.Path, final); err != nil {
		return fmt.Errorf("committing message: %w", err)
	}
	if s.sync {
		if err := syncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("syncing %s: %w", dir, err)
	}
	return nil
}

// Discard removes a staged file; errors are ignored.
func (s *Store) Discard(st *Staged) {
	if st != nil {
		os.Remove(st.Path)
	}
}

func validHash(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	return !strings.ContainsFunc(sha, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// Path is the final path of a message; sha must be 64 lower-case hex chars.
func (s *Store) Path(sha string) (string, error) {
	if !validHash(sha) {
		return "", ErrBadHash
	}
	return filepath.Join(s.messages, sha[0:2], sha[2:4], sha+".eml"), nil
}

// Open opens a message after checking it against its hash (it reads the
// whole file once); a mismatch is ErrCorrupt.
func (s *Store) Open(sha string) (*os.File, error) {
	p, err := s.Path(sha)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		f.Close()
		return nil, fmt.Errorf("reading message: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		f.Close()
		return nil, ErrCorrupt
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Remove deletes a message file; a missing file is not an error.
func (s *Store) Remove(sha string) error {
	p, err := s.Path(sha)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// CleanStale removes staging files older than maxAge (left behind by a
// crash). Younger ones may belong to a running import.
func (s *Store) CleanStale(maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(s.tmp)
	if err != nil {
		return 0, err
	}
	removed := 0
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "stage-") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(s.tmp, e.Name())) == nil {
			removed++
		}
	}
	return removed, nil
}
