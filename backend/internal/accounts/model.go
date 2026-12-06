package accounts

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reusing-code/postfach/backend/internal/imapx"
)

type Kind string

const (
	KindIMAP   Kind = "imap"
	KindImport Kind = "import"
)

// Account is a mailbox. The password never leaves the store in plaintext and
// is never serialised; HasPassword tells the UI whether one is stored.
type Account struct {
	ID          string            `json:"id"`
	Kind        Kind              `json:"kind"`
	Name        string            `json:"name"`
	Enabled     bool              `json:"enabled"`
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	Security    imapx.Security    `json:"security"`
	Username    string            `json:"username"`
	HasPassword bool              `json:"hasPassword"`
	Folders     []imapx.Selection `json:"folders"`
	// Triage is set for IMAP accounts only.
	Triage    *TriageConfig `json:"triage,omitempty"`
	CreatedAt time.Time     `json:"createdAt"`
	UpdatedAt time.Time     `json:"updatedAt"`
	// Set by the BackupInfo of the handler.
	Backup  *BackupStatus `json:"backup,omitempty"`
	LastRun any           `json:"lastRun"`

	passwordEnc string
	triageJSON  string
}

// BackupStatus is what the account is doing: idle, queued or running.
type BackupStatus struct {
	State string `json:"state"`
	RunID string `json:"runId,omitempty"`
}

// Input is the body of create and update. A nil Password on update keeps the
// stored one; a nil Enabled keeps the current state (true on create).
type Input struct {
	Name     string            `json:"name"`
	Enabled  *bool             `json:"enabled"`
	Host     string            `json:"host"`
	Port     int               `json:"port"`
	Security string            `json:"security"`
	Username string            `json:"username"`
	Password *string           `json:"password"`
	Folders  []imapx.Selection `json:"folders"`
	// Triage nil keeps the stored settings on update (defaults on create).
	Triage *TriageConfig `json:"triage"`
}

const (
	maxNameRunes     = 100
	maxHostBytes     = 253
	maxUsernameBytes = 320
	maxPasswordBytes = 1024
	maxFolders       = 200
	maxFolderBytes   = 1024
	DefaultPort      = 993
)

var ErrNotIMAP = errors.New("not an IMAP account")

// ErrPasswordRequired means the stored password may not be used because the
// connection differs from the stored one.
var ErrPasswordRequired = errors.New("the connection changed; enter the password again")

// sameConnection reports whether the stored password may be used for this
// connection: only when host, port, security and username equal the stored
// ones, so a session token alone can never send it to another server or
// over a weaker connection.
func sameConnection(a Account, host string, port int, security, username string) bool {
	return a.Kind == KindIMAP && sameHost(a.Host, host) && a.Port == port && string(a.Security) == security && a.Username == username
}

// sameHost compares host names case-insensitively for ASCII letters only;
// Unicode folding (e.g. KELVIN SIGN = k) must not let another name match.
func sameHost(a, b string) bool {
	return asciiLower(a) == asciiLower(b)
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes || hasControl(name) {
		return "", fmt.Errorf("name must be 1 to %d characters", maxNameRunes)
	}
	return name, nil
}

// validateConnection checks and normalises the connection fields in place.
func validateConnection(host *string, port *int, security *string, username string) error {
	*host = strings.TrimSpace(*host)
	switch {
	case *host == "" || len(*host) > maxHostBytes || strings.Contains(*host, "://") ||
		strings.ContainsFunc(*host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' }):
		return errors.New("host must be a host name or IP address")
	}
	if *port == 0 {
		*port = DefaultPort
	}
	if *port < 1 || *port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if *security == "" {
		*security = string(imapx.SecurityTLS)
	}
	if !imapx.Security(*security).Valid() {
		return errors.New("security must be tls, starttls or none")
	}
	if username == "" || len(username) > maxUsernameBytes || hasControl(username) {
		return fmt.Errorf("username must be 1 to %d bytes", maxUsernameBytes)
	}
	return nil
}

func validPassword(p string) error {
	if len(p) > maxPasswordBytes || strings.ContainsAny(p, "\r\n\x00") {
		return fmt.Errorf("password must be at most %d bytes without line breaks", maxPasswordBytes)
	}
	return nil
}

// Validate checks an IMAP account input and normalises it in place. On
// create a password is required.
func (in *Input) Validate(create bool) error {
	name, err := validName(in.Name)
	if err != nil {
		return err
	}
	in.Name = name
	if err := validateConnection(&in.Host, &in.Port, &in.Security, in.Username); err != nil {
		return err
	}
	if in.Password == nil || *in.Password == "" {
		if create {
			return errors.New("password is required")
		}
		in.Password = nil
	} else if err := validPassword(*in.Password); err != nil {
		return err
	}
	folders, err := validFolders(in.Folders)
	if err != nil {
		return err
	}
	in.Folders = folders
	if in.Triage != nil {
		if err := in.Triage.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// validFolders checks the selections and drops duplicates (a later entry
// with includeSubfolders wins over an earlier one without).
func validFolders(sel []imapx.Selection) ([]imapx.Selection, error) {
	if len(sel) > maxFolders {
		return nil, fmt.Errorf("at most %d folders", maxFolders)
	}
	out := make([]imapx.Selection, 0, len(sel))
	index := map[string]int{}
	for _, s := range sel {
		if s.Name == "" || len(s.Name) > maxFolderBytes || hasControl(s.Name) || !utf8.ValidString(s.Name) {
			return nil, fmt.Errorf("folder names must be 1 to %d bytes without control characters", maxFolderBytes)
		}
		if i, ok := index[s.Name]; ok {
			out[i].IncludeSubfolders = out[i].IncludeSubfolders || s.IncludeSubfolders
			continue
		}
		index[s.Name] = len(out)
		out = append(out, s)
	}
	return out, nil
}

// onlyNameAndEnabled reports whether an update touches nothing an import
// account does not have.
func (in Input) onlyNameAndEnabled() bool {
	return in.Host == "" && in.Port == 0 && in.Security == "" && in.Username == "" && in.Password == nil && in.Folders == nil && in.Triage == nil
}

// ConnInput is the body of the connection test and folder list: the
// connection as entered, optionally with the ID of a stored account whose
// password is used when none is given.
type ConnInput struct {
	AccountID string  `json:"accountId"`
	Host      string  `json:"host"`
	Port      int     `json:"port"`
	Security  string  `json:"security"`
	Username  string  `json:"username"`
	Password  *string `json:"password"`
}

func (in *ConnInput) Validate() error {
	if err := validateConnection(&in.Host, &in.Port, &in.Security, in.Username); err != nil {
		return err
	}
	if in.Password != nil && *in.Password != "" {
		return validPassword(*in.Password)
	}
	in.Password = nil
	if in.AccountID == "" {
		return errors.New("password is required")
	}
	return nil
}
