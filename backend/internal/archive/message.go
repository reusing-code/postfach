package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reusing-code/postfach/backend/internal/db"
)

// MessageRow is the stored part of a message the detail view needs; the
// rest is parsed from the file.
type MessageRow struct {
	ID       int64
	SHA256   string
	Size     int64
	SortDate time.Time
}

// LocationDetail is one place a message was seen, with its account.
type LocationDetail struct {
	AccountID   string    `json:"accountId"`
	AccountName string    `json:"accountName"`
	Kind        string    `json:"kind"`
	Folder      string    `json:"folder"`
	UIDValidity uint32    `json:"uidValidity,omitempty"`
	UID         uint32    `json:"uid,omitempty"`
	FileName    string    `json:"fileName,omitempty"`
	FirstSeenAt time.Time `json:"firstSeenAt"`
}

// Message returns a message of the user; another user's is db.ErrNotFound.
func (s *Store) Message(ctx context.Context, userID string, id int64) (MessageRow, error) {
	var m MessageRow
	var sortDate int64
	err := s.db.QueryRowContext(ctx, "SELECT id, sha256, size, sort_date FROM messages WHERE user_id = ? AND id = ?", userID, id).
		Scan(&m.ID, &m.SHA256, &m.Size, &sortDate)
	if errors.Is(err, sql.ErrNoRows) {
		return MessageRow{}, db.ErrNotFound
	}
	if err != nil {
		return MessageRow{}, fmt.Errorf("reading message: %w", err)
	}
	m.SortDate = time.Unix(sortDate, 0).UTC()
	return m, nil
}

// Locations lists where a message was seen, oldest first.
func (s *Store) Locations(ctx context.Context, messageID int64) ([]LocationDetail, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.account_id, a.name, a.kind, l.folder, l.uid_validity, l.uid, l.file_name, l.first_seen_at
		FROM locations l JOIN accounts a ON a.id = l.account_id WHERE l.message_id = ? ORDER BY l.first_seen_at, l.id`, messageID)
	if err != nil {
		return nil, fmt.Errorf("reading locations: %w", err)
	}
	defer rows.Close()
	out := []LocationDetail{}
	for rows.Next() {
		var l LocationDetail
		var seen int64
		if err := rows.Scan(&l.AccountID, &l.AccountName, &l.Kind, &l.Folder, &l.UIDValidity, &l.UID, &l.FileName, &seen); err != nil {
			return nil, err
		}
		l.FirstSeenAt = time.Unix(seen, 0).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}
