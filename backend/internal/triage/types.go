// Package triage proposes actions for the mails of a live inbox from the
// mailbox's rules and, for the rest, the operator's LLM when one is
// configured. Proposing reads the mailbox without changing it and keeps
// nothing about the mails: excerpts and metadata live in local variables of
// one request.
package triage

import (
	"errors"
	"time"

	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/mailparse"
)

// Limits of one proposal.
const (
	MaxProposalMails = 200
	BatchSize        = 40
	// ExcerptRunes is the most body text of one mail the LLM sees.
	ExcerptRunes = 2000
	// ProposeTimeout bounds the whole propose request (IMAP and LLM calls).
	ProposeTimeout = 5 * time.Minute
	// maxAttempts is how often the mails of a batch the model left
	// unresolved are sent to it.
	maxAttempts = 2

	textExcerptBytes = 16 << 10
	htmlExcerptBytes = 48 << 10
)

// Dispositions: what happens to a mail in the inbox after its copies.
const (
	DispKeep    = "keep"
	DispArchive = "archive"
	DispTrash   = "trash"
)

// Reasons: a closed set, so the UI can translate them. Those after
// ReasonOther are set by the server, never by the model.
const (
	ReasonSpam               = "spam"
	ReasonAdvertising        = "advertising"
	ReasonNotification       = "notification"
	ReasonLoginCode          = "login_code"
	ReasonDocument           = "document"
	ReasonInvoice            = "invoice"
	ReasonPersonal           = "personal"
	ReasonOther              = "other"
	ReasonLLMFailed          = "llm_failed"
	ReasonLLMUnusable        = "llm_unusable"
	ReasonArchiveUnavailable = "archive_unavailable"
	// ReasonRule: a rule made the proposal. ReasonTrashUnavailable: a rule
	// said trash, but no Trash folder is known.
	ReasonRule             = "rule"
	ReasonTrashUnavailable = "trash_unavailable"
	// ReasonNoRule: no rule matched and no LLM is configured.
	ReasonNoRule = "no_rule"
	// ReasonGmailCopyTrash: on Gmail a copy is a label of the same message,
	// and Trash removes every label, so trash with copies became archive
	// (keep when no archive folder resolves).
	ReasonGmailCopyTrash = "gmail_copy_trash"
)

// Sources of a proposal item.
const (
	SourceRule = "rule"
	SourceLLM  = "llm"
	// SourceNone: no rule matched and no LLM is configured.
	SourceNone = "none"
)

var modelReasons = []string{ReasonSpam, ReasonAdvertising, ReasonNotification, ReasonLoginCode, ReasonDocument, ReasonInvoice, ReasonPersonal, ReasonOther}

// LLM error codes of a proposal.
const (
	LLMFailed  = "llm_failed"
	LLMTimeout = "llm_timeout"
)

var (
	// ErrBusy: a backup or another triage holds the mailbox.
	ErrBusy = errors.New("the mailbox is busy")
	// ErrAccountDisabled: the mailbox is disabled.
	ErrAccountDisabled = errors.New("account is disabled")
)

type TargetInfo struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Folder string `json:"folder"`
}

// Destination is a folder an apply may write to. Remote: a target folder of
// the copy mailbox, created there if missing (Exists is then always false).
type Destination struct {
	Folder string `json:"folder"`
	Exists bool   `json:"exists"`
	Remote bool   `json:"remote"`
}

type Item struct {
	UID            uint32                 `json:"uid"`
	From           mailparse.Address      `json:"from"`
	Subject        string                 `json:"subject"`
	Date           time.Time              `json:"date"`
	HasAttachments bool                   `json:"hasAttachments"`
	Attachments    []imapx.AttachmentInfo `json:"attachments"`
	CopyTo         []string               `json:"copyTo"`
	// CopiedBefore: an earlier apply copied the mail to a target (those
	// targets are not in CopyTo again).
	CopiedBefore bool `json:"copiedBefore"`
	// CopiedInMailbox: one of those earlier copies is in this mailbox (not
	// the copy mailbox); on Gmail it is a label that Trash would remove.
	CopiedInMailbox bool   `json:"copiedInMailbox"`
	Disposition     string `json:"disposition"`
	ArchiveFolder   string `json:"archiveFolder"`
	Reason          string `json:"reason"`
	Source          string `json:"source"`
	RuleID          string `json:"ruleId,omitempty"`
}

type Proposal struct {
	UIDValidity uint32 `json:"uidValidity"`
	CanApply    bool   `json:"canApply"`
	Gmail       bool   `json:"gmail"`
	// CopyAccount is the copy mailbox that holds the targets (nil: this
	// mailbox). CopyAccountMissing: the configured copy mailbox is gone, so
	// no targets are offered.
	CopyAccount        *CopyAccountInfo `json:"copyAccount"`
	CopyAccountMissing bool             `json:"copyAccountMissing"`
	LLMError           string           `json:"llmError,omitempty"`
	Targets            []TargetInfo     `json:"targets"`
	TrashFolder        *string          `json:"trashFolder"`
	TrashInBackup      bool             `json:"trashInBackup"`
	Destinations       []Destination    `json:"destinations"`
	Items              []Item           `json:"items"`
	HasMore            bool             `json:"hasMore"`
	NextAfterUID       uint32           `json:"nextAfterUid"`
}
