// Package imapx wraps the go-imap v2 client for Postfach: connecting with
// TLS, STARTTLS or plain TCP and dial/greeting timeouts, listing folders, and
// turning every failure into a fixed error code that never carries server
// text or credentials.
package imapx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

type Security string

const (
	SecurityTLS      Security = "tls"
	SecurityStartTLS Security = "starttls"
	SecurityNone     Security = "none"
)

func (s Security) Valid() bool {
	return s == SecurityTLS || s == SecurityStartTLS || s == SecurityNone
}

// ConnParams is a mailbox connection. Password is a secret: never log it or
// put it into an error.
type ConnParams struct {
	Host     string
	Port     int
	Security Security
	Username string
	Password string
}

// Fixed error codes. They are the only thing about a failure that reaches
// API responses and logs.
const (
	CodeAuthFailed    = "auth_failed"
	CodeConnectFailed = "connect_failed"
	CodeTLSFailed     = "tls_failed"
	CodeTimeout       = "timeout"
	CodeProtocolError = "protocol_error"
	CodeFolderMissing = "folder_missing"
)

// Error is a failure with its fixed code. Its message is the code only; the
// cause is kept for errors.Is/As but must not be logged.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return "imap: " + e.Code }
func (e *Error) Unwrap() error { return e.Err }

// Code returns the fixed code of err (protocol_error when it has none).
func Code(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code
	}
	return classify(err)
}

func classify(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return CodeTimeout
	}
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return CodeTimeout
	}
	if isTLSError(err) {
		return CodeTLSFailed
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return CodeConnectFailed
	}
	if oe, ok := errors.AsType[*net.OpError](err); ok && oe.Op == "dial" {
		return CodeConnectFailed
	}
	return CodeProtocolError
}

func isTLSError(err error) bool {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		return true
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return true
	}
	if _, ok := errors.AsType[tls.AlertError](err); ok {
		return true
	}
	return false
}

func coded(code string, err error) *Error { return &Error{Code: code, Err: err} }

// Dialer opens sessions. The zero value uses the system roots and the
// default timeouts.
type Dialer struct {
	// RootCAs replaces the system roots (tests). Certificates are always
	// verified.
	RootCAs         *x509.CertPool
	DialTimeout     time.Duration
	GreetingTimeout time.Duration
}

const (
	defaultDialTimeout     = 15 * time.Second
	defaultGreetingTimeout = 15 * time.Second
)

// Session is a logged-in connection.
type Session struct {
	client    *imapclient.Client
	stop      func() bool
	closeOnce sync.Once
}

// Connect dials, secures the connection, waits for the greeting and logs in.
// GreetingTimeout bounds everything after the dial up to the login. Cancelling
// ctx aborts any blocking read, also after Connect returned.
func (d Dialer) Connect(ctx context.Context, p ConnParams) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, coded(CodeTimeout, err)
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	nd := net.Dialer{Timeout: orDefault(d.DialTimeout, defaultDialTimeout)}
	conn, err := nd.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil || isTimeout(err) {
			return nil, coded(CodeTimeout, err)
		}
		return nil, coded(CodeConnectFailed, err)
	}

	// The client's read loop manages its own deadlines, so the timeout and
	// the context close the connection instead.
	var expired atomic.Bool
	timer := time.AfterFunc(orDefault(d.GreetingTimeout, defaultGreetingTimeout), func() {
		expired.Store(true)
		conn.Close()
	})
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	fail := func(code string, err error) (*Session, error) {
		timer.Stop()
		stop()
		conn.Close()
		if expired.Load() || ctx.Err() != nil {
			code = CodeTimeout
		}
		return nil, coded(code, err)
	}

	tlsConfig := &tls.Config{ServerName: p.Host, MinVersion: tls.VersionTLS12, RootCAs: d.RootCAs}
	client, code, err := open(conn, p.Security, tlsConfig)
	if err != nil {
		return fail(code, err)
	}
	if err := client.Login(p.Username, p.Password).Wait(); err != nil {
		client.Close()
		if _, ok := errors.AsType[*imap.Error](err); ok {
			return fail(CodeAuthFailed, err)
		}
		return fail(CodeProtocolError, err)
	}
	if !timer.Stop() {
		client.Close()
		return fail(CodeTimeout, context.DeadlineExceeded)
	}
	return &Session{client: client, stop: stop}, nil
}

// open sets up the client on conn and waits for the greeting; on failure it
// returns the error code.
func open(conn net.Conn, sec Security, tlsConfig *tls.Config) (*imapclient.Client, string, error) {
	var client *imapclient.Client
	switch sec {
	case SecurityTLS:
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return nil, CodeTLSFailed, err
		}
		client = imapclient.New(tlsConn, nil)
	case SecurityStartTLS:
		c, err := imapclient.NewStartTLS(conn, &imapclient.Options{TLSConfig: tlsConfig})
		if err != nil {
			return nil, CodeTLSFailed, err
		}
		return c, "", nil
	case SecurityNone:
		client = imapclient.New(conn, nil)
	default:
		return nil, CodeProtocolError, fmt.Errorf("unknown security %q", sec)
	}
	if err := client.WaitGreeting(); err != nil {
		client.Close()
		return nil, CodeProtocolError, err
	}
	return client, "", nil
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	ne, ok := errors.AsType[net.Error](err)
	return ok && ne.Timeout()
}

func orDefault(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

// Close logs out (best effort) and closes the connection. It is idempotent.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		if s.stop != nil {
			s.stop()
		}
		done := make(chan struct{})
		go func() {
			s.client.Logout().Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		s.client.Close()
	})
	return nil
}

// Folder is one LIST entry. Name is decoded (UTF-8); SpecialUse holds the
// lower-cased special-use attributes without the backslash ("sent").
type Folder struct {
	Name       string   `json:"name"`
	Delimiter  string   `json:"delimiter"`
	SpecialUse []string `json:"specialUse"`
	Selectable bool     `json:"selectable"`
	Messages   *uint32  `json:"messages,omitempty"`
}

// MaxFolders caps a LIST result.
const MaxFolders = 5000

var specialUse = map[imap.MailboxAttr]string{
	imap.MailboxAttrAll: "all", imap.MailboxAttrArchive: "archive", imap.MailboxAttrDrafts: "drafts",
	imap.MailboxAttrFlagged: "flagged", imap.MailboxAttrJunk: "junk", imap.MailboxAttrSent: "sent",
	imap.MailboxAttrTrash: "trash", imap.MailboxAttrImportant: "important",
}

// Truncated reports whether Folders stopped at MaxFolders, so a selected
// folder may only look missing.
func Truncated(folders []Folder) bool { return len(folders) >= MaxFolders }

// Folders lists every folder, with message counts when the server supports
// LIST-STATUS; at most MaxFolders (see Truncated).
func (s *Session) Folders() ([]Folder, error) {
	var opts *imap.ListOptions
	if s.client.Caps().Has(imap.CapListStatus) {
		opts = &imap.ListOptions{ReturnStatus: &imap.StatusOptions{NumMessages: true}}
	}
	cmd := s.client.List("", "*", opts)
	var out []Folder
	for data := cmd.Next(); data != nil; data = cmd.Next() {
		if len(out) >= MaxFolders {
			continue
		}
		out = append(out, toFolder(data))
	}
	if err := cmd.Close(); err != nil {
		return nil, coded(CodeProtocolError, err)
	}
	slices.SortFunc(out, func(a, b Folder) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func toFolder(data *imap.ListData) Folder {
	f := Folder{Name: data.Mailbox, Selectable: true, SpecialUse: []string{}}
	if data.Delim != 0 {
		f.Delimiter = string(data.Delim)
	}
	for _, a := range data.Attrs {
		if strings.EqualFold(string(a), string(imap.MailboxAttrNoSelect)) || strings.EqualFold(string(a), string(imap.MailboxAttrNonExistent)) {
			f.Selectable = false
		}
		for attr, name := range specialUse {
			if strings.EqualFold(string(a), string(attr)) {
				f.SpecialUse = append(f.SpecialUse, name)
			}
		}
	}
	slices.Sort(f.SpecialUse)
	if data.Status != nil && data.Status.NumMessages != nil {
		n := *data.Status.NumMessages
		f.Messages = &n
	}
	return f
}

// Selection is one folder chosen for backup.
type Selection struct {
	Name              string `json:"name"`
	IncludeSubfolders bool   `json:"includeSubfolders"`
}

func sameFolder(a, b string) bool {
	if strings.EqualFold(a, "INBOX") && strings.EqualFold(b, "INBOX") {
		return true
	}
	return a == b
}

// Resolve maps selections onto a LIST result: the folder itself when it is
// selectable, plus with IncludeSubfolders every selectable folder below it
// (by the folder's own delimiter). A selection that yields no selectable
// folder is returned in missing. names is sorted and free of duplicates.
func Resolve(folders []Folder, sel []Selection) (names []string, missing []string) {
	seen := map[string]bool{}
	for _, s := range sel {
		found := false
		for _, f := range folders {
			if !f.Selectable {
				continue
			}
			match := sameFolder(f.Name, s.Name)
			if !match && s.IncludeSubfolders && f.Delimiter != "" {
				match = strings.HasPrefix(f.Name, s.Name+f.Delimiter)
			}
			if !match {
				continue
			}
			found = true
			if !seen[f.Name] {
				seen[f.Name] = true
				names = append(names, f.Name)
			}
		}
		if !found {
			missing = append(missing, s.Name)
		}
	}
	slices.Sort(names)
	return names, missing
}
