package triage

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/db"
)

// Sender kinds of a rule.
const (
	SenderAddress = "address"
	SenderDomain  = "domain"
)

// Limits of the rules of one mailbox.
const (
	MaxRules        = 500
	maxSubjectRunes = 200
	maxAddressBytes = 254
	maxDomainBytes  = 253
)

var (
	// ErrRuleExists: the mailbox has a rule with the same match.
	ErrRuleExists = errors.New("a rule with this match exists")
	// ErrRuleLimit: the mailbox has MaxRules rules.
	ErrRuleLimit = errors.New("too many rules")
	// ErrUnknownTarget: a copy key is not a configured target of the mailbox.
	ErrUnknownTarget = errors.New("unknown copy target")
)

// Rule maps a sender and an optional subject substring to a proposal. It
// holds private data (addresses, subject patterns): never log its fields.
type Rule struct {
	ID          string     `json:"id"`
	SenderKind  string     `json:"senderKind"`
	Sender      string     `json:"sender"`
	Subject     string     `json:"subject"`
	CopyTo      []string   `json:"copyTo"`
	Disposition string     `json:"disposition"`
	Enabled     bool       `json:"enabled"`
	Hits        int64      `json:"hits"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`

	// seq orders rules created in the same second (newest wins a tie).
	seq int64
}

// RuleInput is the body of create and update. A nil Enabled means true on
// create and keeps the current state on update.
type RuleInput struct {
	SenderKind  string   `json:"senderKind"`
	Sender      string   `json:"sender"`
	Subject     string   `json:"subject"`
	CopyTo      []string `json:"copyTo"`
	Disposition string   `json:"disposition"`
	Enabled     *bool    `json:"enabled"`
}

func hasControlRune(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }

func hasSpaceRune(s string) bool { return strings.IndexFunc(s, unicode.IsSpace) >= 0 }

// Validate normalises the input in place: trimmed values, a lower-cased
// sender, a domain without a leading "@", no duplicate keys. Error texts are
// fixed and never echo a value.
func (in *RuleInput) Validate() error {
	in.Sender = strings.ToLower(strings.TrimSpace(in.Sender))
	in.Subject = strings.TrimSpace(in.Subject)
	switch in.SenderKind {
	case SenderAddress:
		local, domain, ok := strings.Cut(in.Sender, "@")
		if !ok || local == "" || domain == "" || strings.Contains(domain, "@") || len(in.Sender) > maxAddressBytes ||
			!utf8.ValidString(in.Sender) || hasControlRune(in.Sender) || hasSpaceRune(in.Sender) {
			return errors.New("sender must be a mail address")
		}
	case SenderDomain:
		in.Sender = strings.TrimPrefix(in.Sender, "@")
		if !validDomain(in.Sender) {
			return errors.New("sender must be a domain such as example.com")
		}
	default:
		return errors.New("senderKind must be address or domain")
	}
	if utf8.RuneCountInString(in.Subject) > maxSubjectRunes || !utf8.ValidString(in.Subject) || hasControlRune(in.Subject) {
		return fmt.Errorf("subject must be at most %d characters without control characters", maxSubjectRunes)
	}
	switch in.Disposition {
	case DispKeep, DispArchive, DispTrash:
	default:
		return errors.New("disposition must be keep, archive or trash")
	}
	keys := []string{}
	for _, k := range in.CopyTo {
		if k == "" || strings.Contains(k, ",") {
			return errors.New("copyTo keys are invalid")
		}
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if len(keys) > maxCopyKeys {
		return fmt.Errorf("at most %d copyTo keys", maxCopyKeys)
	}
	in.CopyTo = keys
	return nil
}

func validDomain(d string) bool {
	if d == "" || len(d) > maxDomainBytes || !utf8.ValidString(d) || hasControlRune(d) || hasSpaceRune(d) || strings.Contains(d, "@") {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	return !slices.Contains(labels, "")
}

// specificity ranks rules: address before domain, more domain labels before
// fewer, with a subject before without, a longer subject before a shorter
// one, then the newest. compareRules sorts the most specific first.
func compareRules(a, b Rule) int {
	if c := cmp.Compare(kindRank(b), kindRank(a)); c != 0 {
		return c
	}
	if a.SenderKind == SenderDomain {
		if c := cmp.Compare(strings.Count(b.Sender, "."), strings.Count(a.Sender, ".")); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(utf8.RuneCountInString(b.Subject), utf8.RuneCountInString(a.Subject)); c != 0 {
		return c
	}
	if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
		return c
	}
	return cmp.Compare(b.seq, a.seq)
}

func kindRank(r Rule) int {
	if r.SenderKind == SenderAddress {
		return 1
	}
	return 0
}

// sameMatch: two rules match exactly the same mails.
func sameMatch(r Rule, in RuleInput) bool {
	return r.SenderKind == in.SenderKind && r.Sender == in.Sender && strings.EqualFold(r.Subject, in.Subject)
}

// RuleStore keeps the triage rules; every method is scoped by user and
// mailbox, so another user's rule is db.ErrNotFound.
type RuleStore struct{ db *sql.DB }

func NewRuleStore(sqlDB *sql.DB) *RuleStore { return &RuleStore{db: sqlDB} }

const ruleColumns = "rowid, id, sender_kind, sender, subject, copy_to, disposition, enabled, hits, last_used_at, created_at, updated_at"

type rowScanner interface{ Scan(...any) error }

func scanRule(row rowScanner) (Rule, error) {
	var r Rule
	var copyTo string
	var enabled int
	var lastUsed sql.NullInt64
	var created, updated int64
	err := row.Scan(&r.seq, &r.ID, &r.SenderKind, &r.Sender, &r.Subject, &copyTo, &r.Disposition, &enabled, &r.Hits, &lastUsed, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, db.ErrNotFound
	}
	if err != nil {
		return Rule{}, fmt.Errorf("reading triage rule: %w", err)
	}
	r.CopyTo = splitKeys(copyTo)
	r.Enabled = enabled != 0
	if lastUsed.Valid {
		t := time.Unix(lastUsed.Int64, 0).UTC()
		r.LastUsedAt = &t
	}
	r.CreatedAt = time.Unix(created, 0).UTC()
	r.UpdatedAt = time.Unix(updated, 0).UTC()
	return r, nil
}

func splitKeys(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listRules(ctx context.Context, q querier, userID, accountID string) ([]Rule, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+ruleColumns+" FROM triage_rules WHERE user_id = ? AND account_id = ?", userID, accountID)
	if err != nil {
		return nil, fmt.Errorf("listing triage rules: %w", err)
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing triage rules: %w", err)
	}
	slices.SortFunc(out, compareRules)
	return out, nil
}

// List returns the rules of a mailbox, the most specific first.
func (s *RuleStore) List(ctx context.Context, userID, accountID string) ([]Rule, error) {
	return listRules(ctx, s.db, userID, accountID)
}

func (s *RuleStore) Get(ctx context.Context, userID, accountID, id string) (Rule, error) {
	return scanRule(s.db.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM triage_rules WHERE user_id = ? AND account_id = ? AND id = ?", userID, accountID, id))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Create stores a validated rule. The caller has checked the mailbox and the
// copy keys.
func (s *RuleStore) Create(ctx context.Context, userID, accountID string, in RuleInput, now time.Time) (Rule, error) {
	id := uuid.NewString()
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		existing, err := listRules(ctx, tx, userID, accountID)
		if err != nil {
			return err
		}
		if len(existing) >= MaxRules {
			return ErrRuleLimit
		}
		if slices.ContainsFunc(existing, func(r Rule) bool { return sameMatch(r, in) }) {
			return ErrRuleExists
		}
		enabled := in.Enabled == nil || *in.Enabled
		_, err = tx.ExecContext(ctx, `INSERT INTO triage_rules (id, account_id, user_id, sender_kind, sender, subject, copy_to, disposition, enabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, accountID, userID, in.SenderKind, in.Sender, in.Subject, strings.Join(in.CopyTo, ","), in.Disposition, boolInt(enabled), now.Unix(), now.Unix())
		return ruleWriteError(err)
	})
	if err != nil {
		return Rule{}, err
	}
	return s.Get(ctx, userID, accountID, id)
}

// Update replaces the match, the action and (when given) the enabled state;
// hits and the last use stay.
func (s *RuleStore) Update(ctx context.Context, userID, accountID, id string, in RuleInput, now time.Time) (Rule, error) {
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		existing, err := listRules(ctx, tx, userID, accountID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(existing, func(r Rule) bool { return r.ID == id })
		if i < 0 {
			return db.ErrNotFound
		}
		if slices.ContainsFunc(existing, func(r Rule) bool { return r.ID != id && sameMatch(r, in) }) {
			return ErrRuleExists
		}
		enabled := existing[i].Enabled
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		_, err = tx.ExecContext(ctx, `UPDATE triage_rules SET sender_kind = ?, sender = ?, subject = ?, copy_to = ?, disposition = ?, enabled = ?, updated_at = ?
			WHERE user_id = ? AND account_id = ? AND id = ?`,
			in.SenderKind, in.Sender, in.Subject, strings.Join(in.CopyTo, ","), in.Disposition, boolInt(enabled), now.Unix(), userID, accountID, id)
		return ruleWriteError(err)
	})
	if err != nil {
		return Rule{}, err
	}
	return s.Get(ctx, userID, accountID, id)
}

func ruleWriteError(err error) error {
	switch {
	case err == nil:
		return nil
	case db.IsUniqueViolation(err):
		return ErrRuleExists
	default:
		return fmt.Errorf("storing triage rule: %w", err)
	}
}

func (s *RuleStore) Delete(ctx context.Context, userID, accountID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM triage_rules WHERE user_id = ? AND account_id = ? AND id = ?", userID, accountID, id)
	if err != nil {
		return fmt.Errorf("deleting triage rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return db.ErrNotFound
	}
	return nil
}

// matches reports whether the rule applies to a mail from the lower-cased
// address with the subject.
func (r Rule) matches(address, subject string) bool {
	switch r.SenderKind {
	case SenderAddress:
		if address != r.Sender {
			return false
		}
	case SenderDomain:
		_, domain, ok := strings.Cut(address, "@")
		if !ok || (domain != r.Sender && !strings.HasSuffix(domain, "."+r.Sender)) {
			return false
		}
	default:
		return false
	}
	return r.Subject == "" || strings.Contains(strings.ToLower(subject), strings.ToLower(r.Subject))
}

// matchRule returns the first rule of the sorted list that applies.
func matchRule(rules []Rule, address, subject string) (Rule, bool) {
	for _, r := range rules {
		if r.Enabled && r.matches(address, subject) {
			return r, true
		}
	}
	return Rule{}, false
}

// Enabled returns the enabled rules of a mailbox, the most specific first.
func (s *RuleStore) Enabled(ctx context.Context, userID, accountID string) ([]Rule, error) {
	all, err := s.List(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(r Rule) bool { return !r.Enabled }), nil
}

// RecordHits adds the number of mails each rule matched in a proposal and
// sets its last use.
func (s *RuleStore) RecordHits(ctx context.Context, accountID string, hits map[string]int, now time.Time) error {
	if len(hits) == 0 {
		return nil
	}
	return db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		for id, n := range hits {
			if _, err := tx.ExecContext(ctx, "UPDATE triage_rules SET hits = hits + ?, last_used_at = ? WHERE account_id = ? AND id = ?", n, now.Unix(), accountID, id); err != nil {
				return fmt.Errorf("recording triage rule hits: %w", err)
			}
		}
		return nil
	})
}
