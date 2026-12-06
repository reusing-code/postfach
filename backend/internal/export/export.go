// Package export streams a user's archive, or one mailbox of it, as a
// .tar.gz: every message once as an .eml file, a manifest.json with all its
// locations, and an ERRORS.txt for message files that could not be read.
// Nothing is written to disk.
package export

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
)

const (
	Format        = "postfach-export"
	FormatVersion = 1
)

// Snapshot is what an export contains, read once before the first byte is
// sent. It is also the manifest.
type Snapshot struct {
	Format    string    `json:"format"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
	// Scope is "all" or "mailbox".
	Scope     string    `json:"scope"`
	Mailboxes []Mailbox `json:"mailboxes"`
	Messages  []Message `json:"messages"`

	root string
}

type Mailbox struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Directory string `json:"directory"`
}

// Message is stored once in the archive, at Path (relative to the root
// directory), and lists every location in the scope.
type Message struct {
	Path      string     `json:"path"`
	SHA256    string     `json:"sha256"`
	Size      int64      `json:"size"`
	Date      time.Time  `json:"date"`
	Locations []Location `json:"locations"`

	id    int64
	first Location
}

type Location struct {
	MailboxID   string `json:"mailboxId"`
	Folder      string `json:"folder"`
	UIDValidity uint32 `json:"uidValidity,omitempty"`
	UID         uint32 `json:"uid,omitempty"`
	FileName    string `json:"fileName,omitempty"`
}

// Root is the top directory of the archive and the file name without
// extension: postfach-<date> or postfach-<mailbox>-<date>.
func (s *Snapshot) Root() string { return s.root }

// FileName is the download name of the archive.
func (s *Snapshot) FileName() string { return s.root + ".tar.gz" }

// reservedRoot are the names of the archive's own files; no mailbox
// directory may take them.
var reservedRoot = []string{"manifest.json", "errors.txt"}

// Load reads the messages of the user, or of one mailbox when accountID is
// set (db.ErrNotFound when it is not the user's), and assigns their paths.
func Load(ctx context.Context, sqlDB *sql.DB, userID, accountID string, now time.Time) (*Snapshot, error) {
	s := &Snapshot{Format: Format, Version: FormatVersion, CreatedAt: now.UTC().Truncate(time.Second), Scope: "all",
		Mailboxes: []Mailbox{}, Messages: []Message{}}
	if accountID != "" {
		s.Scope = "mailbox"
	}
	if err := s.loadMailboxes(ctx, sqlDB, userID, accountID); err != nil {
		return nil, err
	}
	if accountID != "" && len(s.Mailboxes) == 0 {
		return nil, db.ErrNotFound
	}
	if err := s.loadMessages(ctx, sqlDB, userID, accountID); err != nil {
		return nil, err
	}

	date := s.CreatedAt.Format("2006-01-02")
	s.root = "postfach-" + date
	if accountID != "" {
		s.root = "postfach-" + segment(s.Mailboxes[0].Name, 60) + "-" + date
	}
	s.assignPaths()
	return s, nil
}

func (s *Snapshot) loadMailboxes(ctx context.Context, sqlDB *sql.DB, userID, accountID string) error {
	q := "SELECT id, name, kind FROM accounts WHERE user_id = ?"
	args := []any{userID}
	if accountID != "" {
		q += " AND id = ?"
		args = append(args, accountID)
	}
	rows, err := sqlDB.QueryContext(ctx, q+" ORDER BY name, id", args...)
	if err != nil {
		return fmt.Errorf("reading mailboxes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Mailbox
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind); err != nil {
			return err
		}
		s.Mailboxes = append(s.Mailboxes, m)
	}
	return rows.Err()
}

// loadMessages reads every location in the scope in one statement, so the
// list is consistent; the first location (oldest row) places the file.
func (s *Snapshot) loadMessages(ctx context.Context, sqlDB *sql.DB, userID, accountID string) error {
	q := `SELECT m.id, m.sha256, m.size, m.sort_date, l.account_id, l.folder, l.uid_validity, l.uid, l.file_name
		FROM messages m JOIN locations l ON l.message_id = m.id JOIN accounts a ON a.id = l.account_id AND a.user_id = m.user_id
		WHERE m.user_id = ?`
	args := []any{userID}
	if accountID != "" {
		q += " AND l.account_id = ?"
		args = append(args, accountID)
	}
	rows, err := sqlDB.QueryContext(ctx, q+" ORDER BY m.id, l.id", args...)
	if err != nil {
		return fmt.Errorf("reading messages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, size, sortDate int64
			sha                string
			l                  Location
		)
		if err := rows.Scan(&id, &sha, &size, &sortDate, &l.MailboxID, &l.Folder, &l.UIDValidity, &l.UID, &l.FileName); err != nil {
			return err
		}
		if n := len(s.Messages); n > 0 && s.Messages[n-1].id == id {
			s.Messages[n-1].Locations = append(s.Messages[n-1].Locations, l)
			continue
		}
		s.Messages = append(s.Messages, Message{SHA256: sha, Size: size, Date: time.Unix(sortDate, 0).UTC(),
			Locations: []Location{l}, id: id, first: l})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading messages: %w", err)
	}
	return nil
}

func (s *Snapshot) assignPaths() {
	used := names{}
	for _, r := range reservedRoot {
		used.claim(r)
	}
	dirs := map[string]string{}
	for i, m := range s.Mailboxes {
		s.Mailboxes[i].Directory = used.unique(dirSegment(m.Name), "", "mailbox")
		dirs[m.ID] = s.Mailboxes[i].Directory
	}
	for i, m := range s.Messages {
		parts := append([]string{dirs[m.first.MailboxID]}, dirSegments(m.first.Folder)...)
		p := path.Join(append(parts, fileName(m))...)
		s.Messages[i].Path = used.unique(p, ".eml", fmt.Sprint(m.id))
	}
}

// Problem is a message whose file is not in the archive.
type Problem struct {
	Code   string
	SHA256 string
	Path   string
}

// Result counts what Write sent.
type Result struct {
	Messages int
	Problems []Problem
	Bytes    int64
}

// Write streams the archive to w. A message whose file is missing or does
// not match its hash is left out and listed in ERRORS.txt; any other error
// ends the stream (the client sees a truncated archive).
func Write(ctx context.Context, w io.Writer, s *Snapshot, blobs *blobstore.Store) (Result, error) {
	cw := &countingWriter{w: w}
	gz := gzip.NewWriter(cw)
	tw := tar.NewWriter(gz)
	res := Result{}

	if err := writeManifest(tw, s); err != nil {
		return res, err
	}
	for _, m := range s.Messages {
		if err := ctx.Err(); err != nil {
			res.Bytes = cw.n
			return res, err
		}
		problem, err := writeMessage(tw, s, m, blobs)
		if err != nil {
			res.Bytes = cw.n
			return res, err
		}
		if problem != "" {
			res.Problems = append(res.Problems, Problem{Code: problem, SHA256: m.SHA256, Path: m.Path})
			continue
		}
		res.Messages++
	}
	if len(res.Problems) > 0 {
		if err := writeFile(tw, path.Join(s.root, "ERRORS.txt"), s.CreatedAt, errorsText(res.Problems)); err != nil {
			return res, err
		}
	}
	if err := tw.Close(); err != nil {
		return res, err
	}
	err := gz.Close()
	res.Bytes = cw.n
	return res, err
}

// writeMessage adds one message file after checking it against its hash.
// A file that cannot be used is reported as a problem code; an error ends
// the archive.
func writeMessage(tw *tar.Writer, s *Snapshot, m Message, blobs *blobstore.Store) (string, error) {
	f, err := blobs.Open(m.SHA256)
	switch {
	case errors.Is(err, blobstore.ErrCorrupt):
		return "corrupt", nil
	case errors.Is(err, fs.ErrNotExist):
		return "missing", nil
	case err != nil:
		return "unreadable", nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "unreadable", nil
	}
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: path.Join(s.root, m.Path), Size: info.Size(), Mode: 0o644, ModTime: m.Date}
	if err := tw.WriteHeader(hdr); err != nil {
		return "", err
	}
	if _, err := io.CopyN(tw, f, info.Size()); err != nil {
		return "", fmt.Errorf("copying message file: %w", err)
	}
	return "", nil
}

func errorsText(problems []Problem) []byte {
	var b strings.Builder
	b.WriteString("# Messages missing from this archive: code, SHA-256, path they would have had.\n")
	b.WriteString("# missing: the stored file is gone; corrupt: it does not match its hash; unreadable: it could not be read.\n")
	for _, p := range problems {
		fmt.Fprintf(&b, "%s\t%s\t%s\n", p.Code, p.SHA256, p.Path)
	}
	return []byte(b.String())
}

func writeFile(tw *tar.Writer, name string, mod time.Time, data []byte) error {
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(data)), Mode: 0o644, ModTime: mod}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// writeManifest streams manifest.json, one mailbox and one message per
// line. It is encoded twice, first only to learn the size for the tar
// header, so it never has to be held in memory.
func writeManifest(tw *tar.Writer, s *Snapshot) error {
	size := &countingWriter{w: io.Discard}
	if err := encodeManifest(size, s); err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: path.Join(s.root, "manifest.json"), Size: size.n, Mode: 0o644, ModTime: s.CreatedAt}); err != nil {
		return err
	}
	return encodeManifest(tw, s)
}

func encodeManifest(w io.Writer, s *Snapshot) error {
	ew := &errWriter{w: w}
	head, err := json.Marshal(struct {
		Format    string    `json:"format"`
		Version   int       `json:"version"`
		CreatedAt time.Time `json:"createdAt"`
		Scope     string    `json:"scope"`
	}{s.Format, s.Version, s.CreatedAt, s.Scope})
	if err != nil {
		return err
	}
	ew.write(head[:len(head)-1])
	ew.write([]byte(`,` + "\n" + `"mailboxes":[`))
	for i, m := range s.Mailboxes {
		ew.line(i, m)
	}
	ew.write([]byte("\n],\n" + `"messages":[`))
	for i, m := range s.Messages {
		ew.line(i, m)
	}
	ew.write([]byte("\n]}\n"))
	return ew.err
}

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) write(b []byte) {
	if e.err == nil {
		_, e.err = e.w.Write(b)
	}
}

func (e *errWriter) line(i int, v any) {
	if e.err != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		e.err = err
		return
	}
	if i > 0 {
		e.write([]byte(","))
	}
	e.write([]byte("\n"))
	e.write(b)
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
