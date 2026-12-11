package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/cryptoutil"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

// MessageCleaner removes an account's messages when the account goes
// (implemented by archive.Store; accounts does not import archive).
type MessageCleaner interface {
	// DeleteAccountMessages deletes, inside the delete transaction, the
	// messages found only in the account and returns their hashes.
	DeleteAccountMessages(ctx context.Context, tx *sql.Tx, userID, accountID string) ([]string, error)
	// RemoveUnreferencedBlobs removes the files no message refers to any more.
	RemoveUnreferencedBlobs(ctx context.Context, hashes []string) error
}

// Store keeps accounts; every method is scoped to one user, so another
// user's account is db.ErrNotFound.
type Store struct {
	db      *sql.DB
	key     []byte
	cleaner MessageCleaner
}

// NewStore builds the store; cleaner may be nil when no messages exist
// (tests).
func NewStore(sqlDB *sql.DB, key []byte, cleaner MessageCleaner) *Store {
	return &Store{db: sqlDB, key: key, cleaner: cleaner}
}

const columns = "id, kind, name, enabled, host, port, security, username, password_enc, folders_json, triage_json, created_at, updated_at"

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Account, error) {
	var a Account
	var foldersJSON string
	var created, updated int64
	err := row.Scan(&a.ID, &a.Kind, &a.Name, &a.Enabled, &a.Host, &a.Port, &a.Security, &a.Username,
		&a.passwordEnc, &foldersJSON, &a.triageJSON, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, db.ErrNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("reading account: %w", err)
	}
	if err := json.Unmarshal([]byte(foldersJSON), &a.Folders); err != nil {
		return Account{}, fmt.Errorf("decoding folders of account %s: %w", a.ID, err)
	}
	if a.Folders == nil {
		a.Folders = []imapx.Selection{}
	}
	if a.Kind == KindIMAP {
		var t TriageConfig
		if err := json.Unmarshal([]byte(a.triageJSON), &t); err != nil {
			return Account{}, fmt.Errorf("decoding triage settings of account %s: %w", a.ID, err)
		}
		t = t.withDefaults()
		a.Triage = &t
	}
	a.HasPassword = a.passwordEnc != ""
	a.CreatedAt = time.Unix(created, 0).UTC()
	a.UpdatedAt = time.Unix(updated, 0).UTC()
	return a, nil
}

func (s *Store) List(ctx context.Context, userID string) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM accounts WHERE user_id = ? ORDER BY name COLLATE NOCASE, id", userID)
	if err != nil {
		return nil, fmt.Errorf("listing accounts: %w", err)
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, userID, id string) (Account, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM accounts WHERE user_id = ? AND id = ?", userID, id))
}

func (s *Store) encrypt(password string) (string, error) {
	enc, err := cryptoutil.EncryptString(password, s.key)
	if err != nil {
		return "", errors.New("encrypting password failed")
	}
	return enc, nil
}

// marshalTriage returns the stored form: "{}" (defaults) for nil.
func marshalTriage(t *TriageConfig) (string, error) {
	if t == nil {
		return "{}", nil
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("encoding triage settings: %w", err)
	}
	return string(b), nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// checkCopyAccount accepts a copy mailbox that is another IMAP mailbox of
// the user. An unchanged ID is not checked again: a copy mailbox deleted
// later is resolved when triage runs, and must not block other edits.
func checkCopyAccount(ctx context.Context, q querier, userID, selfID, stored string, t *TriageConfig) error {
	if t == nil || t.CopyAccountID == "" || t.CopyAccountID == stored {
		return nil
	}
	if t.CopyAccountID == selfID {
		return ErrInvalidCopyAccount
	}
	var ok bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM accounts WHERE user_id = ? AND id = ? AND kind = ?)", userID, t.CopyAccountID, KindIMAP).Scan(&ok)
	if err != nil {
		return fmt.Errorf("checking the copy mailbox: %w", err)
	}
	if !ok {
		return ErrInvalidCopyAccount
	}
	return nil
}

// Create stores a new IMAP account from a validated input.
func (s *Store) Create(ctx context.Context, userID string, in Input) (Account, error) {
	if err := checkCopyAccount(ctx, s.db, userID, "", "", in.Triage); err != nil {
		return Account{}, err
	}
	enc, err := s.encrypt(*in.Password)
	if err != nil {
		return Account{}, err
	}
	folders, err := json.Marshal(in.Folders)
	if err != nil {
		return Account{}, err
	}
	triage, err := marshalTriage(in.Triage)
	if err != nil {
		return Account{}, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	now := time.Now().Unix()
	id := uuid.NewString()
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO accounts (id, user_id, kind, name, enabled, host, port, security, username, password_enc, folders_json, triage_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		id, userID, KindIMAP, in.Name, enabled, in.Host, in.Port, in.Security, in.Username, enc, string(folders), triage, now, now)
	if err != nil {
		return Account{}, fmt.Errorf("creating account: %w", err)
	}
	return s.Get(ctx, userID, id)
}

// Update changes an account. For an IMAP account in must be validated; a
// nil password keeps the stored one, which is allowed only when host, port,
// security and username stay the same (else ErrPasswordRequired). An import account only takes a name
// and the enabled flag; anything else is ErrNotIMAP.
func (s *Store) Update(ctx context.Context, userID, id string, in Input) (Account, error) {
	var out Account
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM accounts WHERE user_id = ? AND id = ?", userID, id))
		if err != nil {
			return err
		}
		enabled := cur.Enabled
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		now := time.Now().Unix()
		if cur.Kind == KindImport {
			if !in.onlyNameAndEnabled() {
				return ErrNotIMAP
			}
			name, err := validName(in.Name)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "UPDATE accounts SET name = ?, enabled = ?, updated_at = ? WHERE id = ?", name, enabled, now, id)
			return err
		}
		enc := cur.passwordEnc
		if in.Password == nil && !sameConnection(cur, in.Host, in.Port, in.Security, in.Username) {
			return ErrPasswordRequired
		}
		if in.Password != nil {
			if enc, err = s.encrypt(*in.Password); err != nil {
				return err
			}
		}
		folders, err := json.Marshal(in.Folders)
		if err != nil {
			return err
		}
		triage := cur.triageJSON
		if in.Triage != nil {
			if err := checkCopyAccount(ctx, tx, userID, id, cur.Triage.CopyAccountID, in.Triage); err != nil {
				return err
			}
			if triage, err = marshalTriage(in.Triage); err != nil {
				return err
			}
		}
		// Another server or user is another mailbox: its UIDs mean nothing
		// to the stored sync state (messages and their locations stay), and
		// its folders are not the configured triage folders.
		if !sameHost(cur.Host, in.Host) || cur.Port != in.Port || cur.Username != in.Username {
			if in.Triage == nil {
				triage = "{}"
			}
			for _, table := range []string{"folder_state", "sync_failures"} {
				if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE account_id = ?", id); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx,
			"UPDATE accounts SET name = ?, enabled = ?, host = ?, port = ?, security = ?, username = ?, password_enc = ?, folders_json = ?, triage_json = ?, updated_at = ? WHERE id = ?",
			in.Name, enabled, in.Host, in.Port, in.Security, in.Username, enc, string(folders), triage, now, id)
		return err
	})
	if err != nil {
		return Account{}, err
	}
	out, err = s.Get(ctx, userID, id)
	return out, err
}

// Delete removes an account with its credentials and locations (FK
// cascade) and, in the same transaction, the messages no other account of
// the user holds. Their files are removed after the commit when no message
// of any user refers to them any more.
func (s *Store) Delete(ctx context.Context, userID, id string) error {
	var hashes []string
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM accounts WHERE user_id = ? AND id = ?)", userID, id).Scan(&exists); err != nil {
			return fmt.Errorf("deleting account: %w", err)
		}
		if !exists {
			return db.ErrNotFound
		}
		if s.cleaner != nil {
			var err error
			if hashes, err = s.cleaner.DeleteAccountMessages(ctx, tx, userID, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM accounts WHERE user_id = ? AND id = ?", userID, id); err != nil {
			return fmt.Errorf("deleting account: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if s.cleaner != nil && len(hashes) > 0 {
		if err := s.cleaner.RemoveUnreferencedBlobs(ctx, hashes); err != nil {
			return fmt.Errorf("removing message files: %w", err)
		}
	}
	return nil
}

// FindOrCreateImport returns the user's import account with this label,
// creating it on first use.
func (s *Store) FindOrCreateImport(ctx context.Context, userID, label string) (Account, error) {
	name, err := validName(label)
	if err != nil {
		return Account{}, err
	}
	var id string
	err = db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT id FROM accounts WHERE user_id = ? AND kind = 'import' AND name = ? ORDER BY created_at, id LIMIT 1", userID, name).Scan(&id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("finding import account: %w", err)
		}
		id = uuid.NewString()
		now := time.Now().Unix()
		_, err = tx.ExecContext(ctx, "INSERT INTO accounts (id, user_id, kind, name, created_at, updated_at) VALUES (?, ?, 'import', ?, ?, ?)", id, userID, name, now, now)
		return err
	})
	if err != nil {
		return Account{}, err
	}
	return s.Get(ctx, userID, id)
}

// Credentials returns the decrypted connection of an IMAP account. Errors
// never contain the password.
func (s *Store) Credentials(ctx context.Context, userID, id string) (imapx.ConnParams, error) {
	a, err := s.Get(ctx, userID, id)
	if err != nil {
		return imapx.ConnParams{}, err
	}
	if a.Kind != KindIMAP {
		return imapx.ConnParams{}, ErrNotIMAP
	}
	password, err := s.password(a)
	if err != nil {
		return imapx.ConnParams{}, err
	}
	return imapx.ConnParams{Host: a.Host, Port: a.Port, Security: a.Security, Username: a.Username, Password: password}, nil
}

// ErrUndecryptable means the stored password cannot be decrypted with the
// configured key (ENCRYPTION_KEY changed).
var ErrUndecryptable = errors.New("stored password cannot be decrypted")

func (s *Store) password(a Account) (string, error) {
	p, err := cryptoutil.DecryptString(a.passwordEnc, s.key)
	if err != nil {
		return "", ErrUndecryptable
	}
	return p, nil
}
