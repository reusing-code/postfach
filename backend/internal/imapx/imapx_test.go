package imapx

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

func params(srv *imapfake.Server, sec Security) ConnParams {
	host, port := srv.Addr()
	return ConnParams{Host: host, Port: port, Security: sec, Username: imapfake.DefaultUser, Password: imapfake.DefaultPassword}
}

func TestConnectModes(t *testing.T) {
	for _, tt := range []struct {
		mode imapfake.Mode
		sec  Security
	}{
		{imapfake.TLS, SecurityTLS},
		{imapfake.StartTLS, SecurityStartTLS},
		{imapfake.Plain, SecurityNone},
	} {
		t.Run(string(tt.sec), func(t *testing.T) {
			srv := imapfake.New(t, imapfake.WithMode(tt.mode))
			s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, tt.sec))
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s.Close()
			if !slices.Contains(srv.Commands(), "LOGIN") {
				t.Errorf("commands = %v", srv.Commands())
			}
		})
	}
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %s", code)
	}
	if got := Code(err); got != code {
		t.Fatalf("code = %s (%v), want %s", got, errors.Unwrap(err), code)
	}
	if strings.Contains(err.Error(), imapfake.ServerText) || strings.Contains(err.Error(), imapfake.DefaultPassword) {
		t.Fatalf("error text leaks server text or password: %q", err.Error())
	}
}

func TestConnectErrors(t *testing.T) {
	srv := imapfake.New(t)

	t.Run("untrusted certificate", func(t *testing.T) {
		_, err := Dialer{}.Connect(t.Context(), params(srv, SecurityTLS))
		expectCode(t, err, CodeTLSFailed)
	})
	t.Run("wrong password", func(t *testing.T) {
		p := params(srv, SecurityTLS)
		p.Password = "wrong"
		_, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), p)
		expectCode(t, err, CodeAuthFailed)
	})
	t.Run("plain against TLS port", func(t *testing.T) {
		d := Dialer{RootCAs: srv.RootCAs(), GreetingTimeout: 5 * time.Second, TLSProbeDelay: 100 * time.Millisecond}
		_, err := d.Connect(t.Context(), params(srv, SecurityNone))
		expectCode(t, err, CodeTLSRequired)
	})
	t.Run("starttls not offered", func(t *testing.T) {
		plain := imapfake.New(t, imapfake.WithMode(imapfake.Plain))
		_, err := Dialer{RootCAs: plain.RootCAs()}.Connect(t.Context(), params(plain, SecurityStartTLS))
		expectCode(t, err, CodeTLSFailed)
	})
	t.Run("closed port", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		_, err = Dialer{}.Connect(t.Context(), ConnParams{Host: "127.0.0.1", Port: port, Security: SecurityTLS, Username: "u", Password: "p"})
		expectCode(t, err, CodeConnectFailed)
	})
	t.Run("unknown host", func(t *testing.T) {
		_, err := Dialer{}.Connect(t.Context(), ConnParams{Host: "no-such-host.invalid", Port: 993, Security: SecurityTLS, Username: "u", Password: "p"})
		expectCode(t, err, CodeConnectFailed)
	})
}

func TestConnectTLSRequired(t *testing.T) {
	srv := imapfake.New(t)
	for _, sec := range []Security{SecurityNone, SecurityStartTLS} {
		for name, d := range map[string]Dialer{
			"trusted":   {RootCAs: srv.RootCAs(), GreetingTimeout: 5 * time.Second, TLSProbeDelay: 100 * time.Millisecond},
			"untrusted": {GreetingTimeout: 5 * time.Second, TLSProbeDelay: 100 * time.Millisecond},
		} {
			t.Run(string(sec)+"/"+name, func(t *testing.T) {
				start := time.Now()
				_, err := d.Connect(t.Context(), params(srv, sec))
				expectCode(t, err, CodeTLSRequired)
				if el := time.Since(start); el > 2*time.Second {
					t.Errorf("took %v", el)
				}
			})
		}
	}
}

// TestSlowGreetingIsNotDisturbed: a plaintext server that greets later than
// the probe delay is not mistaken for a TLS port.
func TestSlowGreetingIsNotDisturbed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				time.Sleep(400 * time.Millisecond)
				fmt.Fprint(c, "* OK ready\r\n")
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					if tag, rest, ok := strings.Cut(sc.Text(), " "); ok && strings.HasPrefix(rest, "LOGIN") {
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					}
				}
			}()
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	d := Dialer{GreetingTimeout: 5 * time.Second, TLSProbeDelay: 100 * time.Millisecond}
	sess, err := d.Connect(t.Context(), ConnParams{Host: a.IP.String(), Port: a.Port, Security: SecurityNone, Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	sess.Close()
}

func silentListener(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func TestConnectGreetingTimeout(t *testing.T) {
	host, port := silentListener(t)
	for _, sec := range []Security{SecurityNone, SecurityTLS, SecurityStartTLS} {
		t.Run(string(sec), func(t *testing.T) {
			start := time.Now()
			_, err := Dialer{GreetingTimeout: 200 * time.Millisecond}.Connect(t.Context(), ConnParams{Host: host, Port: port, Security: sec, Username: "u", Password: "p"})
			expectCode(t, err, CodeTimeout)
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
}

func TestConnectContextCancel(t *testing.T) {
	host, port := silentListener(t)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err := Dialer{}.Connect(ctx, ConnParams{Host: host, Port: port, Security: SecurityNone, Username: "u", Password: "p"})
	expectCode(t, err, CodeTimeout)
}

func TestFolders(t *testing.T) {
	for _, tt := range []struct {
		name  string
		delim rune
	}{{"slash", '/'}, {"dot", '.'}} {
		t.Run(tt.name, func(t *testing.T) {
			srv := imapfake.New(t, imapfake.WithDelimiter(tt.delim), imapfake.WithListStatus())
			d := string(tt.delim)
			srv.AddFolder("archive", 1, imap.MailboxAttrNoSelect)
			srv.AddFolder("archive"+d+"2025", 2)
			srv.AddFolder("Entwürfe", 3, imap.MailboxAttrDrafts)
			srv.AddFolder("[Gmail]"+d+"Sent Mail", 4, imap.MailboxAttrSent)
			srv.AddFolder("[Gmail]"+d+"Gesendet", 5)
			srv.Append("archive"+d+"2025", []byte("Subject: x\r\n\r\nbody\r\n"), time.Now())

			s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, SecurityTLS))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			folders, err := s.Folders()
			if err != nil {
				t.Fatal(err)
			}
			byName := map[string]Folder{}
			for _, f := range folders {
				byName[f.Name] = f
			}
			for _, name := range []string{"INBOX", "archive", "archive" + d + "2025", "Entwürfe", "[Gmail]" + d + "Sent Mail", "[Gmail]" + d + "Gesendet"} {
				f, ok := byName[name]
				if !ok {
					t.Fatalf("folder %q missing in %+v", name, folders)
				}
				if f.Delimiter != d {
					t.Errorf("%s delimiter = %q", name, f.Delimiter)
				}
			}
			if byName["archive"].Selectable {
				t.Error("\\Noselect folder reported selectable")
			}
			if got := byName["Entwürfe"].SpecialUse; !slices.Equal(got, []string{"drafts"}) {
				t.Errorf("special use = %v", got)
			}
			if got := byName["[Gmail]"+d+"Sent Mail"].SpecialUse; !slices.Equal(got, []string{"sent"}) {
				t.Errorf("special use = %v", got)
			}
			if m := byName["archive"+d+"2025"].Messages; m == nil || *m != 1 {
				t.Errorf("message count = %v", m)
			}
			if !strings.Contains(srv.Wire(), "Entw&APw-rfe") {
				t.Error("folder name not sent in modified UTF-7")
			}
		})
	}
}

// TestFoldersSpecialUseLikeGmail: Gmail drops the special-use attributes
// from LIST RETURN (STATUS ...) unless RETURN (SPECIAL-USE) is requested.
func TestFoldersSpecialUseLikeGmail(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts []imapfake.Option
	}{
		{"with LIST-STATUS", []imapfake.Option{imapfake.WithListStatus(), imapfake.WithSpecialUse()}},
		{"without LIST-STATUS", []imapfake.Option{imapfake.WithSpecialUse()}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := imapfake.New(t, tt.opts...)
			srv.AddFolder("[Gmail]", 2, imap.MailboxAttrNoSelect)
			srv.AddFolder("[Gmail]/All Mail", 3, imap.MailboxAttrAll)
			srv.AddFolder("[Gmail]/Bin", 4, imap.MailboxAttrTrash)
			s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, SecurityTLS))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()

			raw, err := s.client.List("", "*", &imap.ListOptions{ReturnStatus: &imap.StatusOptions{NumMessages: true}}).Collect()
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range raw {
				if d.Mailbox == "[Gmail]/Bin" && slices.Contains(d.Attrs, imap.MailboxAttrTrash) {
					t.Fatal("fake sent \\Trash without RETURN (SPECIAL-USE)")
				}
			}

			folders, err := s.Folders()
			if err != nil {
				t.Fatal(err)
			}
			byName := map[string]Folder{}
			for _, f := range folders {
				byName[f.Name] = f
			}
			if got := byName["[Gmail]/All Mail"].SpecialUse; !slices.Equal(got, []string{"all"}) {
				t.Errorf("All Mail special use = %v", got)
			}
			if got := byName["[Gmail]/Bin"].SpecialUse; !slices.Equal(got, []string{"trash"}) {
				t.Errorf("Bin special use = %v", got)
			}
			if byName["[Gmail]"].Selectable {
				t.Error("\\Noselect folder reported selectable")
			}
		})
	}
}

func TestFoldersWithoutListStatus(t *testing.T) {
	srv := imapfake.New(t)
	s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, SecurityTLS))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	folders, err := s.Folders()
	if err != nil || len(folders) != 1 || folders[0].Messages != nil {
		t.Fatalf("folders = %+v, %v", folders, err)
	}
}

func TestFoldersAreCappedAndTruncationIsReported(t *testing.T) {
	srv := imapfake.New(t)
	for i := range MaxFolders + 10 {
		srv.AddFolder(fmt.Sprintf("f%05d", i), uint32(i+2))
	}
	s, err := Dialer{RootCAs: srv.RootCAs()}.Connect(t.Context(), params(srv, SecurityTLS))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	folders, err := s.Folders()
	if err != nil || len(folders) != MaxFolders || !Truncated(folders) {
		t.Fatalf("got %d folders, truncated %v, %v", len(folders), Truncated(folders), err)
	}
	if Truncated(folders[:MaxFolders-1]) {
		t.Error("a short list counts as truncated")
	}
}

func TestResolve(t *testing.T) {
	folders := []Folder{
		{Name: "INBOX", Delimiter: "/", Selectable: true},
		{Name: "archive", Delimiter: "/", Selectable: true},
		{Name: "archive/2024", Delimiter: "/", Selectable: true},
		{Name: "archive/2025", Delimiter: "/", Selectable: true},
		{Name: "archive2", Delimiter: "/", Selectable: true},
		{Name: "lists", Delimiter: ".", Selectable: false},
		{Name: "lists.go", Delimiter: ".", Selectable: true},
		{Name: "lists.go.dev", Delimiter: ".", Selectable: true},
		{Name: "empty", Delimiter: "/", Selectable: false},
	}
	tests := []struct {
		name    string
		sel     []Selection
		want    []string
		missing []string
	}{
		{"exact", []Selection{{Name: "archive"}}, []string{"archive"}, nil},
		{"subfolders", []Selection{{Name: "archive", IncludeSubfolders: true}}, []string{"archive", "archive/2024", "archive/2025"}, nil},
		{"dot delimiter, noselect parent", []Selection{{Name: "lists", IncludeSubfolders: true}}, []string{"lists.go", "lists.go.dev"}, nil},
		{"noselect parent alone", []Selection{{Name: "lists"}}, nil, []string{"lists"}},
		{"missing", []Selection{{Name: "gone"}, {Name: "INBOX"}}, []string{"INBOX"}, []string{"gone"}},
		{"inbox case", []Selection{{Name: "inbox"}}, []string{"INBOX"}, nil},
		{"duplicates", []Selection{{Name: "archive/2025"}, {Name: "archive", IncludeSubfolders: true}}, []string{"archive", "archive/2024", "archive/2025"}, nil},
		{"noselect without children", []Selection{{Name: "empty", IncludeSubfolders: true}}, nil, []string{"empty"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, missing := Resolve(folders, tt.sel)
			if !slices.Equal(got, tt.want) || !slices.Equal(missing, tt.missing) {
				t.Errorf("Resolve = %v, %v; want %v, %v", got, missing, tt.want, tt.missing)
			}
		})
	}
}

// plaintextListener serves each connection with handle, in accept order.
func plaintextListener(t *testing.T, handle func(n int, c net.Conn)) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for n := 0; ; n++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			go handle(n, c)
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

// TestPlaintextServerIgnoringTheProbeKeepsItsError: a plaintext server that
// does not answer a ClientHello must not turn a fast, real failure into a
// greeting timeout.
func TestPlaintextServerIgnoringTheProbeKeepsItsError(t *testing.T) {
	const greeting = 6 * time.Second
	d := Dialer{GreetingTimeout: greeting, TLSProbeDelay: 100 * time.Millisecond}
	swallow := func(c net.Conn) { io.Copy(io.Discard, c) }

	for _, tt := range []struct {
		name   string
		sec    Security
		handle func(n int, c net.Conn)
		code   string
	}{
		{"starttls refused", SecurityStartTLS, func(n int, c net.Conn) {
			if n > 0 {
				swallow(c)
				return
			}
			fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
			// Refuses STARTTLS, ignores everything else (a ClientHello).
			sc := bufio.NewScanner(c)
			for sc.Scan() {
				if tag, cmd, ok := strings.Cut(sc.Text(), " "); ok && strings.EqualFold(cmd, "STARTTLS") {
					fmt.Fprintf(c, "%s NO STARTTLS not available\r\n", tag)
				}
			}
		}, CodeTLSFailed},
		{"bye", SecurityNone, func(n int, c net.Conn) {
			if n > 0 {
				swallow(c)
				return
			}
			fmt.Fprint(c, "* BYE too many connections\r\n")
			swallow(c)
		}, CodeProtocolError},
		{"dropped, then silent", SecurityNone, func(n int, c net.Conn) {
			if n == 0 {
				c.Close()
				return
			}
			swallow(c)
		}, CodeProtocolError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host, port := plaintextListener(t, tt.handle)
			start := time.Now()
			_, err := d.Connect(t.Context(), ConnParams{Host: host, Port: port, Security: tt.sec, Username: "u", Password: "p"})
			expectCode(t, err, tt.code)
			if el := time.Since(start); el > greeting/2 {
				t.Errorf("took %v, the probe ate the greeting budget", el)
			}
		})
	}
}

// TestProbeHitAfterPlaintextSessionWorked: a port that serves both plaintext
// and TLS (a protocol-sniffing proxy) is not reported as tls_required when
// the plaintext greeting did arrive.
func TestProbeHitAfterPlaintextSessionWorked(t *testing.T) {
	tlsSrv := imapfake.New(t)
	tlsHost, tlsPort := tlsSrv.Addr()
	finished := make(chan struct{})
	probed := make(chan struct{})
	var once sync.Once
	// The proxy holds the probe's ClientHello until the plaintext wait is done.
	_, proxyPort := plaintextListener(t, func(_ int, c net.Conn) {
		once.Do(func() { close(probed) })
		<-finished
		// wait has returned long before this: the result is in done when
		// the probe completes.
		time.Sleep(100 * time.Millisecond)
		up, err := net.Dial("tcp", net.JoinHostPort(tlsHost, fmt.Sprint(tlsPort)))
		if err != nil {
			return
		}
		defer up.Close()
		go io.Copy(up, c)
		io.Copy(c, up)
	})
	d := Dialer{GreetingTimeout: 5 * time.Second, TLSProbeDelay: 50 * time.Millisecond}
	// The "plaintext" connection is a pipe whose wait only returns after the
	// probe connected; the probe targets the proxy.
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	p := ConnParams{Host: "localhost", Port: proxyPort}
	required, err := d.waitGreeting(t.Context(), client, p, &tls.Config{ServerName: "localhost", RootCAs: tlsSrv.RootCAs()}, func() error {
		<-probed
		close(finished)
		return nil
	})
	if required || err != nil {
		t.Errorf("waitGreeting = %v, %v; want false, nil", required, err)
	}
}

// TestSlowGreetingWithUngreetedProbeConnects: the first connection greets
// after a few probe delays and then works; every later connection is accepted
// but never greeted (a tarpit or per-IP limit). The probe must not hold up
// the working connection.
func TestSlowGreetingWithUngreetedProbeConnects(t *testing.T) {
	host, port := plaintextListener(t, func(n int, c net.Conn) {
		if n > 0 {
			io.Copy(io.Discard, c)
			return
		}
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(c, "* OK ready\r\n")
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			if tag, rest, ok := strings.Cut(sc.Text(), " "); ok && strings.HasPrefix(rest, "LOGIN") {
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			}
		}
	})
	d := Dialer{GreetingTimeout: 6 * time.Second, TLSProbeDelay: 100 * time.Millisecond}
	start := time.Now()
	sess, err := d.Connect(t.Context(), ConnParams{Host: host, Port: port, Security: SecurityNone, Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	sess.Close()
	if el := time.Since(start); el > 3*time.Second {
		t.Errorf("took %v", el)
	}
}
