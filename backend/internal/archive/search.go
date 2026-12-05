package archive

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/reusing-code/postfach/backend/internal/mailparse"
)

type SearchParams struct {
	UserID         string
	Q              string
	AccountID      string
	Folder         string
	From, To       string
	DateFrom       *time.Time
	DateTo         *time.Time
	HasAttachments *bool
	// SortDate orders a full-text search by date instead of relevance.
	SortDate bool
	Page     int
	PageSize int
}

type LocationRef struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Folder      string `json:"folder"`
}

type Hit struct {
	ID             int64               `json:"id"`
	Date           time.Time           `json:"date"`
	From           mailparse.Address   `json:"from"`
	To             []mailparse.Address `json:"to"`
	Subject        string              `json:"subject"`
	Snippet        string              `json:"snippet"`
	HasAttachments bool                `json:"hasAttachments"`
	Size           int64               `json:"size"`
	Locations      []LocationRef       `json:"locations"`
}

// likePattern escapes s for LIKE ... ESCAPE '\' and wraps it in %.
func likePattern(s string) string {
	s = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToLower(strings.TrimSpace(s)))
	return "%" + s + "%"
}

// Search returns one page of the user's messages matching the query and
// filters, and the total. Without a full-text query (or one without terms)
// the newest come first; with one, the most relevant (or the newest with
// SortDate). The user's ID scopes every row.
func (s *Store) Search(ctx context.Context, p SearchParams) ([]Hit, int, error) {
	expr, hasQuery, err := FTSQuery(p.Q)
	if err != nil {
		return nil, 0, err
	}

	var where []string
	var args []any
	from := "messages m"
	rank := "0"
	if hasQuery {
		from = "messages_fts JOIN messages m ON m.id = messages_fts.rowid"
		where = append(where, "messages_fts MATCH ?")
		args = append(args, expr)
		if !p.SortDate {
			rank = "bm25(messages_fts, 5.0, 3.0, 1.0, 2.0)"
		}
	}
	where = append(where, "m.user_id = ?")
	args = append(args, p.UserID)

	if p.AccountID != "" || p.Folder != "" {
		cond := "EXISTS (SELECT 1 FROM locations l WHERE l.message_id = m.id"
		if p.AccountID != "" {
			cond += " AND l.account_id = ?"
			args = append(args, p.AccountID)
		}
		if p.Folder != "" {
			cond += " AND l.folder = ?"
			args = append(args, p.Folder)
		}
		where = append(where, cond+")")
	}
	if strings.TrimSpace(p.From) != "" {
		where = append(where, `m.from_search LIKE ? ESCAPE '\'`)
		args = append(args, likePattern(p.From))
	}
	if strings.TrimSpace(p.To) != "" {
		where = append(where, `m.rcpt_search LIKE ? ESCAPE '\'`)
		args = append(args, likePattern(p.To))
	}
	if p.DateFrom != nil {
		where = append(where, "m.sort_date >= ?")
		args = append(args, p.DateFrom.UTC().Unix())
	}
	if p.DateTo != nil {
		where = append(where, "m.sort_date < ?")
		args = append(args, p.DateTo.UTC().AddDate(0, 0, 1).Unix())
	}
	if p.HasAttachments != nil {
		where = append(where, "m.has_attachments = ?")
		args = append(args, *p.HasAttachments)
	}
	clause := " FROM " + from + " WHERE " + strings.Join(where, " AND ")

	// One pass yields the page and the total; only a page past the end
	// needs a separate count.
	pageArgs := append(append([]any{}, args...), p.PageSize, (p.Page-1)*p.PageSize)
	// bm25() only works next to its MATCH, and not together with a window
	// function, so the rank is computed in the inner query.
	rows, err := s.db.QueryContext(ctx, "SELECT id, count(*) OVER () FROM (SELECT m.id AS id, m.sort_date AS sort_date, "+rank+" AS rank"+clause+
		") ORDER BY rank, sort_date DESC, id DESC LIMIT ? OFFSET ?", pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("searching: %w", err)
	}
	var ids []int64
	total := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id, &total); err != nil {
			rows.Close()
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("searching: %w", err)
	}
	if len(ids) == 0 && p.Page > 1 {
		if err := s.db.QueryRowContext(ctx, "SELECT count(*)"+clause, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("counting search results: %w", err)
		}
	}
	items, err := s.hits(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	if hasQuery {
		if err := s.addSnippets(ctx, expr, items); err != nil {
			return nil, 0, err
		}
	}
	if err := s.addLocations(ctx, items); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func placeholders(n int) string {
	return "(" + strings.TrimSuffix(strings.Repeat("?,", n), ",") + ")"
}

func anyIDs(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// hits loads the result rows of ids, in the order of ids.
func (s *Store) hits(ctx context.Context, ids []int64) ([]Hit, error) {
	items := make([]Hit, len(ids))
	if len(ids) == 0 {
		return items, nil
	}
	index := map[int64]int{}
	for i, id := range ids {
		index[id] = i
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, sort_date, from_name, from_addr, to_json, subject, snippet, has_attachments, size
		FROM messages WHERE id IN `+placeholders(len(ids)), anyIDs(ids)...)
	if err != nil {
		return nil, fmt.Errorf("reading results: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h Hit
		var date int64
		var toJSON string
		if err := rows.Scan(&h.ID, &date, &h.From.Name, &h.From.Address, &toJSON, &h.Subject, &h.Snippet, &h.HasAttachments, &h.Size); err != nil {
			return nil, err
		}
		h.Date = time.Unix(date, 0).UTC()
		if err := json.Unmarshal([]byte(toJSON), &h.To); err != nil || h.To == nil {
			h.To = []mailparse.Address{}
		}
		h.Locations = []LocationRef{}
		items[index[h.ID]] = h
	}
	return items, rows.Err()
}

// addSnippets replaces the stored snippet with the matching passage of the
// body, computed only for the page.
func (s *Store) addSnippets(ctx context.Context, expr string, items []Hit) error {
	if len(items) == 0 {
		return nil
	}
	index := map[int64]int{}
	ids := make([]int64, len(items))
	for i, h := range items {
		index[h.ID] = i
		ids[i] = h.ID
	}
	args := append([]any{expr}, anyIDs(ids)...)
	rows, err := s.db.QueryContext(ctx, `SELECT rowid, snippet(messages_fts, 2, '', '', '…', 16) FROM messages_fts
		WHERE messages_fts MATCH ? AND rowid IN `+placeholders(len(ids)), args...)
	if err != nil {
		return fmt.Errorf("reading snippets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var snip string
		if err := rows.Scan(&id, &snip); err != nil {
			return err
		}
		if strings.TrimSpace(snip) != "" {
			items[index[id]].Snippet = snip
		}
	}
	return rows.Err()
}

func (s *Store) addLocations(ctx context.Context, items []Hit) error {
	if len(items) == 0 {
		return nil
	}
	index := map[int64]int{}
	ids := make([]any, len(items))
	for i, h := range items {
		index[h.ID] = i
		ids[i] = h.ID
	}
	in := placeholders(len(ids))
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT l.message_id, l.account_id, a.name, l.folder FROM locations l
		JOIN accounts a ON a.id = l.account_id WHERE l.message_id IN `+in+` ORDER BY a.name, l.folder`, ids...)
	if err != nil {
		return fmt.Errorf("reading locations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ref LocationRef
		if err := rows.Scan(&id, &ref.AccountID, &ref.AccountName, &ref.Folder); err != nil {
			return err
		}
		items[index[id]].Locations = append(items[index[id]].Locations, ref)
	}
	return rows.Err()
}

type FolderCount struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Folder      string `json:"folder"`
	Messages    int    `json:"messages"`
}

// Folders lists the archived folders of the user with their message counts
// (the folder filter of the search).
func (s *Store) Folders(ctx context.Context, userID string) ([]FolderCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.account_id, a.name, l.folder, count(DISTINCT l.message_id) FROM locations l
		JOIN accounts a ON a.id = l.account_id WHERE a.user_id = ? GROUP BY l.account_id, l.folder ORDER BY a.name, l.account_id, l.folder`, userID)
	if err != nil {
		return nil, fmt.Errorf("listing folders: %w", err)
	}
	defer rows.Close()
	out := []FolderCount{}
	for rows.Next() {
		var f FolderCount
		if err := rows.Scan(&f.AccountID, &f.AccountName, &f.Folder, &f.Messages); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
