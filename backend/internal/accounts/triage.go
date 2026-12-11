package accounts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	DefaultArchivePattern = "archive/{year}"
	KeyPaperless          = "paperless"

	maxKontorTargets   = 10
	maxTargetLabelRune = 50
	maxArchivePattern  = 255
	yearPlaceholder    = "{year}"
)

var targetIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// KontorTarget is a labelled folder the user can copy mail to. The ID is
// assigned by the server and stays stable when the label or folder changes.
type KontorTarget struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Folder string `json:"folder"`
}

// TriageConfig holds the per-mailbox settings of inbox triage.
type TriageConfig struct {
	PaperlessFolder string         `json:"paperlessFolder"`
	KontorFolders   []KontorTarget `json:"kontorFolders"`
	ArchivePattern  string         `json:"archivePattern"`
	TrashFolder     string         `json:"trashFolder"`
	// CopyAccountID names another IMAP mailbox of the user that holds the
	// copy-target folders; "" means this mailbox.
	CopyAccountID string `json:"copyAccountId"`
}

// ErrInvalidCopyAccount means the copy mailbox is not another IMAP mailbox
// of the same user.
var ErrInvalidCopyAccount = errors.New("copyAccountId must name another IMAP mailbox of yours")

// Target is a copy target by key: KeyPaperless or the ID of a KontorTarget.
type Target struct{ Key, Label, Folder string }

func (c TriageConfig) withDefaults() TriageConfig {
	if c.ArchivePattern == "" {
		c.ArchivePattern = DefaultArchivePattern
	}
	if c.KontorFolders == nil {
		c.KontorFolders = []KontorTarget{}
	}
	return c
}

func validTriageFolder(field, name string) error {
	if len(name) > maxFolderBytes || hasControl(name) || !utf8.ValidString(name) || strings.EqualFold(name, "INBOX") {
		return fmt.Errorf("%s must be at most %d bytes without control characters and not INBOX", field, maxFolderBytes)
	}
	return nil
}

func newTargetID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("generating a target ID failed")
	}
	return hex.EncodeToString(b[:]), nil
}

// Validate checks the settings and normalises them in place: trimmed
// values, the default archive pattern and server-assigned target IDs.
func (c *TriageConfig) Validate() error {
	c.PaperlessFolder = strings.TrimSpace(c.PaperlessFolder)
	c.TrashFolder = strings.TrimSpace(c.TrashFolder)
	c.ArchivePattern = strings.TrimSpace(c.ArchivePattern)
	if c.CopyAccountID = strings.TrimSpace(c.CopyAccountID); c.CopyAccountID != "" {
		id, err := uuid.Parse(c.CopyAccountID)
		if err != nil {
			return errors.New("copyAccountId must be a mailbox ID")
		}
		c.CopyAccountID = id.String()
	}
	if err := validTriageFolder("paperlessFolder", c.PaperlessFolder); err != nil {
		return err
	}
	if err := validTriageFolder("trashFolder", c.TrashFolder); err != nil {
		return err
	}
	if len(c.KontorFolders) > maxKontorTargets {
		return fmt.Errorf("at most %d kontorFolders", maxKontorTargets)
	}
	if len(c.ArchivePattern) > maxArchivePattern {
		return fmt.Errorf("archivePattern must be at most %d bytes", maxArchivePattern)
	}
	if c.ArchivePattern == "" {
		c.ArchivePattern = DefaultArchivePattern
	}
	if rest := strings.ReplaceAll(c.ArchivePattern, yearPlaceholder, ""); strings.ContainsAny(rest, "{}") {
		return errors.New("archivePattern may only use the {year} placeholder")
	}
	if _, err := ArchiveFolder(c.ArchivePattern, 2000, "/"); err != nil {
		return errors.New("archivePattern must produce a valid folder name")
	}

	folders := map[string]bool{}
	if c.PaperlessFolder != "" {
		folders[c.PaperlessFolder] = true
	}
	labels := map[string]bool{}
	ids := map[string]bool{}
	targets := make([]KontorTarget, len(c.KontorFolders))
	for i, t := range c.KontorFolders {
		t.Label = strings.TrimSpace(t.Label)
		t.Folder = strings.TrimSpace(t.Folder)
		if n := utf8.RuneCountInString(t.Label); n < 1 || n > maxTargetLabelRune || hasControl(t.Label) {
			return fmt.Errorf("kontorFolders labels must be 1 to %d characters without control characters", maxTargetLabelRune)
		}
		key := strings.ToLower(t.Label)
		if labels[key] {
			return errors.New("kontorFolders labels must be unique")
		}
		labels[key] = true
		if err := validTriageFolder("kontorFolders folder", t.Folder); err != nil {
			return err
		}
		if t.Folder != "" {
			if folders[t.Folder] {
				return errors.New("each target must use its own folder")
			}
			folders[t.Folder] = true
		}
		if t.ID != "" {
			if !targetIDPattern.MatchString(t.ID) || t.ID == KeyPaperless {
				return errors.New("kontorFolders id is invalid")
			}
			if ids[t.ID] {
				return errors.New("kontorFolders ids must be unique")
			}
			ids[t.ID] = true
		}
		targets[i] = t
	}
	for i := range targets {
		if targets[i].ID != "" {
			continue
		}
		for {
			id, err := newTargetID()
			if err != nil {
				return err
			}
			if !ids[id] {
				ids[id] = true
				targets[i].ID = id
				break
			}
		}
	}
	c.KontorFolders = targets
	return nil
}

// Targets lists the copy targets (paperless first) that have a folder.
func (c TriageConfig) Targets() []Target {
	out := []Target{}
	if c.PaperlessFolder != "" {
		out = append(out, Target{Key: KeyPaperless, Label: "Paperless", Folder: c.PaperlessFolder})
	}
	for _, t := range c.KontorFolders {
		if t.Folder != "" {
			out = append(out, Target{Key: t.ID, Label: t.Label, Folder: t.Folder})
		}
	}
	return out
}

// ArchiveFolder resolves the archive pattern for a year with the server's
// hierarchy delimiter: {year} becomes the four-digit year and "/" the
// delimiter (when there is one and it differs).
func ArchiveFolder(pattern string, year int, delimiter string) (string, error) {
	if year < 0 || year > 9999 {
		return "", errors.New("year out of range")
	}
	name := strings.ReplaceAll(pattern, yearPlaceholder, fmt.Sprintf("%04d", year))
	sep := "/"
	if delimiter != "" && delimiter != "/" {
		name = strings.ReplaceAll(name, "/", delimiter)
		sep = delimiter
	}
	if name == "" || len(name) > maxFolderBytes || hasControl(name) || !utf8.ValidString(name) || strings.ContainsAny(name, "*%") {
		return "", errors.New("invalid archive folder")
	}
	if strings.EqualFold(name, "INBOX") {
		return "", errors.New("the archive folder must not be INBOX")
	}
	for _, seg := range strings.Split(name, sep) {
		if seg == "" {
			return "", errors.New("the archive folder has an empty segment")
		}
	}
	return name, nil
}
