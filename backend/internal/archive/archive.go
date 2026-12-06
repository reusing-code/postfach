// Package archive stores messages: one row per distinct raw message and
// user (identity = SHA-256 of the bytes), its full-text index row, and the
// locations (account, folder, UID or file) where it was seen.
package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/mailparse"
)

// Location is one place a message was seen: an IMAP folder with UIDVALIDITY
// and UID, or for imports a directory (Folder) and file (FileName).
type Location struct {
	AccountID   string
	Folder      string
	UIDValidity uint32
	UID         uint32
	FileName    string
}

type Outcome int

const (
	Stored Outcome = iota + 1
	Duplicate
)

type IngestOptions struct {
	// InternalDate is the IMAP INTERNALDATE or the file's mtime; it orders a
	// message without a usable Date header.
	InternalDate time.Time
	// ImportRule also treats a message as known when its non-empty
	// Message-ID, Date and From address equal a stored one (import-eml only).
	ImportRule bool
	// InTx runs the caller's writes (watermark, counters) in the same
	// transaction as the message.
	InTx func(tx *sql.Tx, o Outcome) error
}

// IndexTextBytes caps the body text indexed per message.
const IndexTextBytes = 1 << 20

const snippetRunes = 200

type Ingester struct {
	db    *sql.DB
	blobs *blobstore.Store
}

func NewIngester(sqlDB *sql.DB, blobs *blobstore.Store) *Ingester {
	return &Ingester{db: sqlDB, blobs: blobs}
}

// Ingest commits a staged message for a user. A message whose bytes are
// already stored (or, with ImportRule, whose Message-ID, Date and From
// match) only gets the location. Otherwise the file is moved to its final
// place and the row, index row and location are written in one transaction
// that holds the write lock, so a concurrent account delete cannot remove
// the file in between. The staged file is always consumed.
func (in *Ingester) Ingest(ctx context.Context, userID string, st *blobstore.Staged, loc Location, opts IngestOptions) (Outcome, error) {
	defer in.blobs.Discard(st)

	var parsed *mailparse.Parsed
	if _, found, err := messageBySHA(ctx, in.db, userID, st.SHA256); err != nil {
		return 0, err
	} else if !found {
		p, err := parseFile(st.Path)
		if err != nil {
			return 0, err
		}
		parsed = &p
	}

	var outcome Outcome
	err := db.InTx(ctx, in.db, func(tx *sql.Tx) error {
		id, found, err := messageBySHA(ctx, tx, userID, st.SHA256)
		if err != nil {
			return err
		}
		if !found {
			if parsed == nil {
				p, err := parseFile(st.Path)
				if err != nil {
					return err
				}
				parsed = &p
			}
			if opts.ImportRule {
				id, found, err = importMatch(ctx, tx, userID, *parsed)
				if err != nil {
					return err
				}
			}
		}
		if found {
			outcome = Duplicate
			if err := addLocation(ctx, tx, id, loc); err != nil {
				return err
			}
			return runInTx(opts, tx, Duplicate)
		}

		if err := in.blobs.Commit(st); err != nil {
			return err
		}
		id, err = insertMessage(ctx, tx, userID, st, *parsed, opts.InternalDate)
		if err != nil {
			return err
		}
		if err := addLocation(ctx, tx, id, loc); err != nil {
			return err
		}
		outcome = Stored
		return runInTx(opts, tx, Stored)
	})
	if err != nil {
		return 0, err
	}
	return outcome, nil
}

func runInTx(opts IngestOptions, tx *sql.Tx, o Outcome) error {
	if opts.InTx == nil {
		return nil
	}
	return opts.InTx(tx, o)
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func messageBySHA(ctx context.Context, q querier, userID, sha string) (int64, bool, error) {
	var id int64
	err := q.QueryRowContext(ctx, "SELECT id FROM messages WHERE user_id = ? AND sha256 = ?", userID, sha).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("looking up message: %w", err)
	}
	return id, true, nil
}

// importMatch applies the import-only duplicate rule.
func importMatch(ctx context.Context, tx *sql.Tx, userID string, p mailparse.Parsed) (int64, bool, error) {
	if p.MessageID == "" || p.Date.IsZero() || p.From.Address == "" {
		return 0, false, nil
	}
	var id int64
	err := tx.QueryRowContext(ctx,
		"SELECT id FROM messages WHERE user_id = ? AND message_id = ? AND date = ? AND from_addr = ? ORDER BY id LIMIT 1",
		userID, p.MessageID, p.Date.Unix(), p.From.Address).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("matching import duplicate: %w", err)
	}
	return id, true, nil
}

func parseFile(path string) (mailparse.Parsed, error) {
	f, err := os.Open(path)
	if err != nil {
		return mailparse.Parsed{}, fmt.Errorf("opening staged message: %w", err)
	}
	defer f.Close()
	return mailparse.Parse(f, mailparse.IndexLimits), nil
}

func addLocation(ctx context.Context, tx *sql.Tx, messageID int64, loc Location) error {
	_, err := tx.ExecContext(ctx,
		"INSERT OR IGNORE INTO locations (message_id, account_id, folder, uid_validity, uid, file_name, first_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		messageID, loc.AccountID, loc.Folder, loc.UIDValidity, loc.UID, loc.FileName, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("adding location: %w", err)
	}
	return nil
}

// SortDate is the date a message is sorted by: the Date header, else the
// internal date, else fallback; a zero time means absent. Triage uses the
// same rule to pick the year of an archive folder.
func SortDate(date, internal, fallback time.Time) time.Time {
	switch {
	case !date.IsZero():
		return date
	case !internal.IsZero():
		return internal
	}
	return fallback
}

func insertMessage(ctx context.Context, tx *sql.Tx, userID string, st *blobstore.Staged, p mailparse.Parsed, internalDate time.Time) (int64, error) {
	now := time.Now().Unix()
	var date, internal sql.NullInt64
	if !p.Date.IsZero() {
		date = sql.NullInt64{Int64: p.Date.Unix(), Valid: true}
	}
	if !internalDate.IsZero() {
		internal = sql.NullInt64{Int64: internalDate.Unix(), Valid: true}
	}
	sortDate := SortDate(p.Date, internalDate, time.Unix(now, 0)).Unix()

	to, cc := nonNil(p.To), nonNil(p.Cc)
	toJSON, _ := json.Marshal(to)
	ccJSON, _ := json.Marshal(cc)
	attJSON, _ := json.Marshal(p.Attachments)
	hasAttachments := false
	var names []string
	for _, a := range p.Attachments {
		if !a.Inline {
			hasAttachments = true
		}
		if a.FileName != "" {
			names = append(names, a.FileName)
		}
	}
	body := mailparse.IndexText(p, IndexTextBytes)
	recipients := append(append([]mailparse.Address{}, to...), cc...)

	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO messages (user_id, sha256, size, message_id, date, internal_date, sort_date,
		from_name, from_addr, to_json, cc_json, subject, snippet, has_attachments, attachments_json, from_search, rcpt_search,
		parse_error, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, sha256) DO NOTHING RETURNING id`,
		userID, st.SHA256, st.Size, p.MessageID, date, internal, sortDate,
		p.From.Name, p.From.Address, string(toJSON), string(ccJSON), p.Subject, snippet(body), hasAttachments, string(attJSON),
		strings.ToLower(joinAddresses([]mailparse.Address{p.From})), strings.ToLower(joinAddresses(recipients)),
		p.Broken, now).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("inserting message: %w", err)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO messages_fts (rowid, subject, addresses, body, attachments) VALUES (?, ?, ?, ?, ?)",
		id, p.Subject, joinAddresses(append([]mailparse.Address{p.From}, recipients...)), body, strings.Join(names, " "))
	if err != nil {
		return 0, fmt.Errorf("indexing message: %w", err)
	}
	return id, nil
}

func nonNil(a []mailparse.Address) []mailparse.Address {
	if a == nil {
		return []mailparse.Address{}
	}
	return a
}

func joinAddresses(list []mailparse.Address) string {
	parts := make([]string, 0, 2*len(list))
	for _, a := range list {
		for _, s := range []string{a.Name, a.Address} {
			if s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, " ")
}

func snippet(text string) string {
	s := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(s) <= snippetRunes {
		return s
	}
	return string([]rune(s)[:snippetRunes])
}

// Store reads and deletes archived messages.
type Store struct {
	db    *sql.DB
	blobs *blobstore.Store
}

func NewStore(sqlDB *sql.DB, blobs *blobstore.Store) *Store { return &Store{db: sqlDB, blobs: blobs} }

// Count is the number of stored messages of all users.
func (s *Store) Count(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&n); err != nil {
		return 0, fmt.Errorf("counting messages: %w", err)
	}
	return n, nil
}

const deleteChunk = 500

// DeleteAccountMessages runs inside the account delete transaction: it
// deletes the index rows and messages whose only locations are in the
// account (the account's locations go with the account row) and returns
// their hashes. After the commit the caller passes them to
// RemoveUnreferencedBlobs.
func (s *Store) DeleteAccountMessages(ctx context.Context, tx *sql.Tx, userID, accountID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.id, m.sha256 FROM messages m
		WHERE m.user_id = ?
		AND EXISTS (SELECT 1 FROM locations l WHERE l.message_id = m.id AND l.account_id = ?)
		AND NOT EXISTS (SELECT 1 FROM locations l WHERE l.message_id = m.id AND l.account_id <> ?)`,
		userID, accountID, accountID)
	if err != nil {
		return nil, fmt.Errorf("finding account messages: %w", err)
	}
	var ids []any
	var hashes []string
	for rows.Next() {
		var id int64
		var sha string
		if err := rows.Scan(&id, &sha); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		hashes = append(hashes, sha)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for start := 0; start < len(ids); start += deleteChunk {
		chunk := ids[start:min(start+deleteChunk, len(ids))]
		in := "(" + strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + ")"
		if _, err := tx.ExecContext(ctx, "DELETE FROM messages_fts WHERE rowid IN "+in, chunk...); err != nil {
			return nil, fmt.Errorf("deleting index rows: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM messages WHERE id IN "+in, chunk...); err != nil {
			return nil, fmt.Errorf("deleting messages: %w", err)
		}
	}
	return hashes, nil
}

// RemoveUnreferencedBlobs deletes the files of hashes no message row of any
// user refers to. The check and the removal run under the write lock, so an
// ingest of the same content waits and then writes the file again.
func (s *Store) RemoveUnreferencedBlobs(ctx context.Context, hashes []string) error {
	for start := 0; start < len(hashes); start += deleteChunk {
		chunk := hashes[start:min(start+deleteChunk, len(hashes))]
		err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
			for _, sha := range chunk {
				var used bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM messages WHERE sha256 = ?)", sha).Scan(&used); err != nil {
					return err
				}
				if used {
					continue
				}
				if err := s.blobs.Remove(sha); err != nil {
					return fmt.Errorf("removing message file: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
