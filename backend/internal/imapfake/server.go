// Package imapfake is an in-process IMAP server for tests. It serves an
// in-memory set of folders over implicit TLS, STARTTLS or plain TCP, records
// the commands it receives and can inject faults. It changes messages only
// on a read-write SELECT (COPY, MOVE, STORE, EXPUNGE, CREATE); an EXAMINEd
// folder refuses every write. APPEND adds a message to an existing folder
// and needs no selection. DELETE, RENAME and SUBSCRIBE are always recorded
// and refused.
package imapfake

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
)

type Mode int

const (
	// TLS is implicit TLS (the IMAPS port).
	TLS Mode = iota
	StartTLS
	Plain
)

// Default credentials of a fake server.
const (
	DefaultUser     = "user@example.com"
	DefaultPassword = "fake-password"
)

// ServerText is part of every NO response the fake sends, so tests can
// check that server text never reaches API responses or logs.
const ServerText = "imapfake-server-text"

type Option func(*Server)

func WithMode(m Mode) Option { return func(s *Server) { s.mode = m } }

// WithDelimiter sets the hierarchy delimiter LIST reports (default '/').
func WithDelimiter(d rune) Option { return func(s *Server) { s.delim = d } }

func WithUser(name, password string) Option {
	return func(s *Server) { s.user, s.password = name, password }
}

// WithListStatus advertises LIST-STATUS, so LIST can return message counts.
func WithListStatus() Option { return func(s *Server) { s.listStatus = true } }

// WithSpecialUse advertises SPECIAL-USE and LIST-EXTENDED and behaves like
// Gmail: a LIST with RETURN options carries the special-use attributes
// (\All, \Trash, ...) only when RETURN (SPECIAL-USE) asks for them; a plain
// LIST always does.
func WithSpecialUse() Option { return func(s *Server) { s.specialUse = true } }

// WithCapability advertises an extra capability (e.g. X-GM-EXT-1) that the
// fake does not implement. go-imap's server advertises only capabilities it
// knows, so the fake inserts it into every CAPABILITY list it sends (TLS and
// Plain modes; in StartTLS mode it is missing after STARTTLS).
func WithCapability(c imap.Cap) Option {
	return func(s *Server) { s.extraCaps = append(s.extraCaps, c) }
}

// WithoutMove stops the server advertising MOVE; an incoming MOVE is
// recorded and refused.
func WithoutMove() Option { return func(s *Server) { s.noMove = true } }

// WithoutUIDPlus stops the server advertising UIDPLUS: COPY answers no
// COPYUID and UID EXPUNGE is recorded and refused.
func WithoutUIDPlus() Option { return func(s *Server) { s.noUIDPlus = true } }

// Call is a recorded command with its arguments. Folder is the selected
// folder (the folder to select for SELECT and EXAMINE), Dest the target of
// COPY, MOVE, CREATE and APPEND, Op the STORE operation ("+FLAGS",
// "+FLAGS.SILENT", ...). UIDs lists the literal UIDs of a UID command.
// Flags are those of STORE or APPEND; Size and Date the literal size and
// INTERNALDATE of an APPEND. Seq orders calls across all fake servers of the
// test binary.
type Call struct {
	Seq    uint64
	Verb   string
	Folder string
	Dest   string
	UIDs   []uint32
	Op     string
	Flags  []imap.Flag
	Size   int64
	Date   time.Time
}

var callSeq atomic.Uint64

type message struct {
	uid          imap.UID
	raw          []byte
	gen          func(io.Writer) error
	size         int64
	reportedSize int64
	internalDate time.Time
	flags        map[imap.Flag]bool
}

type folder struct {
	name        string
	uidValidity uint32
	uidNext     imap.UID
	attrs       []imap.MailboxAttr
	messages    []*message
}

type Server struct {
	mode       Mode
	delim      rune
	user       string
	password   string
	listStatus bool
	specialUse bool
	extraCaps  []imap.Cap
	noMove     bool
	noUIDPlus  bool

	ln       net.Listener
	srv      *imapserver.Server
	rootCAs  *x509.CertPool
	tlsCert  tls.Certificate
	wire     *boundedBuffer
	closeErr chan error

	mu           sync.Mutex
	folders      map[string]*folder
	commands     []string
	calls        []Call
	dropOn       map[string]bool
	refuseCopy   map[string]bool
	refuseMake   map[string]bool
	refuseAppend map[string]bool
	nextValid    uint32
	bodyFetches  int
	dropAfter    int
	refused      map[string]map[imap.UID]bool
	omitUID      map[string]map[imap.UID]bool
	expunge      map[string]map[imap.UID]bool
}

// New starts a fake server on 127.0.0.1 and stops it when the test ends.
func New(t testing.TB, opts ...Option) *Server {
	t.Helper()
	s := &Server{
		delim:        '/',
		user:         DefaultUser,
		password:     DefaultPassword,
		folders:      map[string]*folder{},
		refused:      map[string]map[imap.UID]bool{},
		dropOn:       map[string]bool{},
		refuseCopy:   map[string]bool{},
		refuseMake:   map[string]bool{},
		refuseAppend: map[string]bool{},
		nextValid:    1000,
		wire:         &boundedBuffer{max: 1 << 20},
		closeErr:     make(chan error, 1),
	}
	for _, o := range opts {
		o(s)
	}
	s.AddFolder("INBOX", 1)

	cert, pool, err := selfSigned()
	if err != nil {
		t.Fatalf("imapfake: certificate: %v", err)
	}
	s.tlsCert, s.rootCAs = cert, pool
	tlsConfig := &tls.Config{Certificates: []tls.Certificate{cert}}

	caps := imap.CapSet{imap.CapIMAP4rev1: {}}
	if !s.noMove {
		caps[imap.CapMove] = struct{}{}
	}
	if !s.noUIDPlus {
		caps[imap.CapUIDPlus] = struct{}{}
	}
	if s.listStatus {
		caps[imap.CapListExtended] = struct{}{}
		caps[imap.CapListStatus] = struct{}{}
	}
	if s.specialUse {
		caps[imap.CapListExtended] = struct{}{}
		caps[imap.CapSpecialUse] = struct{}{}
	}
	for _, c := range s.extraCaps {
		caps[c] = struct{}{}
	}
	options := &imapserver.Options{
		NewSession: func(c *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &session{srv: s, conn: c}, nil, nil
		},
		Caps:   caps,
		Logger: log.New(io.Discard, "", 0),
		// The wrapped connection of WithCapability hides *tls.Conn from the
		// server, which would refuse LOGIN; it is still TLS underneath.
		InsecureAuth: s.mode == Plain || len(s.extraCaps) > 0,
		DebugWriter:  s.wire,
	}
	if s.mode == StartTLS {
		options.TLSConfig = tlsConfig
	}
	s.srv = imapserver.New(options)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("imapfake: listen: %v", err)
	}
	if s.mode == TLS {
		ln = tls.NewListener(ln, tlsConfig)
	}
	if len(s.extraCaps) > 0 {
		var extra []byte
		for _, c := range s.extraCaps {
			extra = append(extra, ' ')
			extra = append(extra, c...)
		}
		ln = &capListener{Listener: ln, extra: extra}
	}
	s.ln = ln
	go func() { s.closeErr <- s.srv.Serve(ln) }()
	t.Cleanup(s.Close)
	return s
}

func (s *Server) Close() {
	s.srv.Close()
}

// Addr is the host and port to connect to.
func (s *Server) Addr() (string, int) {
	a := s.ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

// RootCAs trusts the server's self-signed certificate.
func (s *Server) RootCAs() *x509.CertPool { return s.rootCAs }

// AddFolder creates a folder (or replaces its attributes). Special-use and
// \Noselect attributes are reported by LIST.
func (s *Server) AddFolder(name string, uidValidity uint32, attrs ...imap.MailboxAttr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.folders[name]; ok {
		f.attrs = attrs
		return
	}
	s.folders[name] = &folder{name: name, uidValidity: uidValidity, uidNext: 1, attrs: attrs}
}

func (s *Server) mustFolder(name string) *folder {
	f, ok := s.folders[name]
	if !ok {
		panic("imapfake: unknown folder " + name)
	}
	return f
}

// Append adds a message and returns its UID.
func (s *Server) Append(folderName string, raw []byte, internalDate time.Time) uint32 {
	return s.add(folderName, &message{raw: slices.Clone(raw), size: int64(len(raw)), internalDate: internalDate})
}

// AppendGenerated adds a message of size bytes whose body gen writes on each
// fetch, so a large message is never held in memory.
func (s *Server) AppendGenerated(folderName string, size int64, gen func(io.Writer) error) uint32 {
	return s.add(folderName, &message{gen: gen, size: size, internalDate: time.Now()})
}

func (s *Server) add(folderName string, m *message) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.mustFolder(folderName)
	m.uid = f.uidNext
	m.flags = map[imap.Flag]bool{}
	f.uidNext++
	f.messages = append(f.messages, m)
	return uint32(m.uid)
}

// SetReportedSize makes RFC822.SIZE report size instead of the real size,
// like a server whose size information is wrong.
func (s *Server) SetReportedSize(folderName string, uid uint32, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mustFolder(folderName).messages {
		if m.uid == imap.UID(uid) {
			m.reportedSize = size
		}
	}
}

// Remove deletes a message, as if it was deleted or moved on the server.
func (s *Server) Remove(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.mustFolder(folderName)
	f.messages = slices.DeleteFunc(f.messages, func(m *message) bool { return m.uid == imap.UID(uid) })
}

// SetUIDValidity changes the folder's UIDVALIDITY and renumbers its
// messages from 1.
func (s *Server) SetUIDValidity(folderName string, v uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.mustFolder(folderName)
	f.uidValidity = v
	for i, m := range f.messages {
		m.uid = imap.UID(i + 1)
	}
	f.uidNext = imap.UID(len(f.messages) + 1)
}

// Flags returns a message's flags.
func (s *Server) Flags(folderName string, uid uint32) []imap.Flag {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mustFolder(folderName).messages {
		if m.uid == imap.UID(uid) {
			flags := make([]imap.Flag, 0, len(m.flags))
			for f := range m.flags {
				flags = append(flags, f)
			}
			sort.Slice(flags, func(i, j int) bool { return flags[i] < flags[j] })
			return flags
		}
	}
	return nil
}

// DropAfterBodies closes the connection once n more full message bodies
// were written (0 disables).
func (s *Server) DropAfterBodies(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropAfter = n
}

// RefuseUID makes every FETCH that includes the message answer NO after
// the messages before it were sent.
func (s *Server) RefuseUID(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused[folderName] == nil {
		s.refused[folderName] = map[imap.UID]bool{}
	}
	s.refused[folderName][imap.UID(uid)] = true
}

// OmitUID makes body FETCH responses of the message leave out the UID
// item, as a broken server might.
func (s *Server) OmitUID(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.omitUID == nil {
		s.omitUID = map[string]map[imap.UID]bool{}
	}
	if s.omitUID[folderName] == nil {
		s.omitUID[folderName] = map[imap.UID]bool{}
	}
	s.omitUID[folderName][imap.UID(uid)] = true
}

// OmitUIDOff undoes OmitUID.
func (s *Server) OmitUIDOff(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.omitUID[folderName], imap.UID(uid))
}

// RemoveOnBodyFetch removes the message when the next body FETCH starts,
// as if it was expunged between the client's metadata and body requests.
func (s *Server) RemoveOnBodyFetch(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expunge == nil {
		s.expunge = map[string]map[imap.UID]bool{}
	}
	if s.expunge[folderName] == nil {
		s.expunge[folderName] = map[imap.UID]bool{}
	}
	s.expunge[folderName][imap.UID(uid)] = true
}

// AllowUID undoes RefuseUID.
func (s *Server) AllowUID(folderName string, uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refused[folderName], imap.UID(uid))
}

// Commands returns the client commands in order, e.g. "LOGIN", "LIST",
// "EXAMINE", "UID SEARCH", "UID FETCH" ("SELECT" for a read-write select).
// CAPABILITY, NOOP, LOGOUT and STARTTLS are not recorded.
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commands)
}

// BodyFetches is the number of full message bodies served.
func (s *Server) BodyFetches() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodyFetches
}

// Wire is the plaintext traffic in both directions (first MiB), e.g. to
// check how a folder name was encoded.
func (s *Server) Wire() string { return s.wire.String() }

func (s *Server) record(cmd string) {
	s.recordCall(Call{Verb: cmd})
}

// recordCall stores the command and reports whether DropOnCommand armed a
// drop for its verb (one-shot).
func (s *Server) recordCall(c Call) (drop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Seq = callSeq.Add(1)
	s.commands = append(s.commands, c.Verb)
	s.calls = append(s.calls, c)
	if s.dropOn[c.Verb] {
		delete(s.dropOn, c.Verb)
		return true
	}
	return false
}

// Calls returns every command with its arguments, in order (the same
// commands as Commands).
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Call, len(s.calls))
	for i, c := range s.calls {
		c.UIDs = slices.Clone(c.UIDs)
		c.Flags = slices.Clone(c.Flags)
		out[i] = c
	}
	return out
}

// DropOnCommand closes the connection when the next command with this verb
// (e.g. "UID COPY", "UID STORE", "UID MOVE", "UID FETCH") arrives, before
// it is executed. One-shot.
func (s *Server) DropOnCommand(verb string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropOn[verb] = true
}

// RefuseCopyTo makes COPY and MOVE into the folder answer NO.
func (s *Server) RefuseCopyTo(folderName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuseCopy[folderName] = true
}

// RefuseAppend makes APPEND into the folder answer NO.
func (s *Server) RefuseAppend(folderName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuseAppend[folderName] = true
}

// InternalDate returns a message's INTERNALDATE (zero when the UID does not
// exist).
func (s *Server) InternalDate(folderName string, uid uint32) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mustFolder(folderName).messages {
		if m.uid == imap.UID(uid) {
			return m.internalDate
		}
	}
	return time.Time{}
}

// RefuseCreate makes CREATE of the name answer NO.
func (s *Server) RefuseCreate(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuseMake[name] = true
}

// HasFolder reports whether the folder exists.
func (s *Server) HasFolder(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.folders[name]
	return ok
}

// UIDs returns the UIDs in the folder, ascending.
func (s *Server) UIDs(folderName string) []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []uint32{}
	for _, m := range s.mustFolder(folderName).messages {
		out = append(out, uint32(m.uid))
	}
	slices.Sort(out)
	return out
}

// Body returns the raw message, or nil when the UID does not exist.
func (s *Server) Body(folderName string, uid uint32) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mustFolder(folderName).messages {
		if m.uid == imap.UID(uid) {
			raw, _ := m.bytes()
			return slices.Clone(raw)
		}
	}
	return nil
}

// SetFlag sets a flag on a message, as if another client had.
func (s *Server) SetFlag(folderName string, uid uint32, flag imap.Flag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mustFolder(folderName).messages {
		if m.uid == imap.UID(uid) {
			m.flags[flag] = true
		}
	}
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func selfSigned() (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "imapfake"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool, nil
}

// capListener wraps the accepted connections in capConn.
type capListener struct {
	net.Listener
	extra []byte
}

func (l *capListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return capConn{Conn: c, extra: l.extra}, nil
}

// capConn appends extra to every "CAPABILITY IMAP4rev1" the server writes
// (greeting, CAPABILITY response, LOGIN response code). The server writes
// each response with one buffered write, so the marker is never split.
type capConn struct {
	net.Conn
	extra []byte
}

var capMarker = []byte("CAPABILITY IMAP4rev1")

func (c capConn) Write(b []byte) (int, error) {
	if bytes.Contains(b, capMarker) {
		out := bytes.ReplaceAll(b, capMarker, append(slices.Clip(capMarker), c.extra...))
		if _, err := c.Conn.Write(out); err != nil {
			return 0, err
		}
		return len(b), nil
	}
	return c.Conn.Write(b)
}
