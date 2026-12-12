package triage

import (
	"context"
	"errors"
	"io"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
)

// Stager stages a mail body for an APPEND into the copy mailbox
// (blobstore.Store).
type Stager interface {
	Stage(r io.Reader, max int64) (*blobstore.Staged, error)
	Discard(st *blobstore.Staged)
}

// CopyAccountInfo names the copy mailbox in a proposal.
type CopyAccountInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// copyMailbox is where the copy targets of a mailbox live.
type copyMailbox struct {
	// account is the copy mailbox; nil when the targets are folders of the
	// triaged mailbox itself.
	account *accounts.Account
	// targets are the usable copy targets: none when the configured copy
	// mailbox is gone, so they count as removed targets.
	targets []accounts.Target
	// missing: a copy mailbox is configured but no longer exists or is no
	// longer an IMAP mailbox.
	missing bool
}

// copyMailboxOf resolves the copy mailbox of the settings. A disabled copy
// mailbox is fine: it only receives copies.
func (s *Service) copyMailboxOf(ctx context.Context, userID, accountID string, cfg accounts.TriageConfig) (copyMailbox, error) {
	if cfg.CopyAccountID == "" {
		return copyMailbox{targets: cfg.Targets()}, nil
	}
	acc, err := s.Accounts.Get(ctx, userID, cfg.CopyAccountID)
	switch {
	case errors.Is(err, db.ErrNotFound):
		return copyMailbox{targets: []accounts.Target{}, missing: true}, nil
	case err != nil:
		return copyMailbox{}, err
	case acc.Kind != accounts.KindIMAP || acc.ID == accountID:
		return copyMailbox{targets: []accounts.Target{}, missing: true}, nil
	}
	return copyMailbox{account: &acc, targets: cfg.Targets()}, nil
}

func (c copyMailbox) remote() bool { return c.account != nil }

func (c copyMailbox) info() *CopyAccountInfo {
	if c.account == nil {
		return nil
	}
	return &CopyAccountInfo{ID: c.account.ID, Name: c.account.Name}
}
