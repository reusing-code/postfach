package imapx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestCodeClassifiesUncodedErrors(t *testing.T) {
	tests := map[string]struct {
		err  error
		want string
	}{
		"coded":              {fmt.Errorf("wrapped: %w", coded(CodeAuthFailed, errors.New("NO secret server text"))), CodeAuthFailed},
		"deadline":           {fmt.Errorf("x: %w", context.DeadlineExceeded), CodeTimeout},
		"net timeout":        {&net.OpError{Op: "read", Err: timeoutErr{}}, CodeTimeout},
		"os deadline":        {os.ErrDeadlineExceeded, CodeTimeout},
		"unknown authority":  {x509.UnknownAuthorityError{}, CodeTLSFailed},
		"hostname":           {x509.HostnameError{Host: "x"}, CodeTLSFailed},
		"cert invalid":       {x509.CertificateInvalidError{}, CodeTLSFailed},
		"cert verification":  {&tls.CertificateVerificationError{Err: errors.New("bad")}, CodeTLSFailed},
		"record header":      {tls.RecordHeaderError{Msg: "not tls"}, CodeTLSFailed},
		"tls alert":          {tls.AlertError(40), CodeTLSFailed},
		"dns":                {&net.DNSError{Err: "no such host", Name: "x.invalid"}, CodeConnectFailed},
		"dial refused":       {&net.OpError{Op: "dial", Err: errors.New("connection refused")}, CodeConnectFailed},
		"read reset":         {&net.OpError{Op: "read", Err: errors.New("connection reset")}, CodeProtocolError},
		"eof":                {io.ErrUnexpectedEOF, CodeProtocolError},
		"plain server error": {errors.New("* BAD secret server text"), CodeProtocolError},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Code(tt.err); got != tt.want {
				t.Errorf("Code(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

func TestErrorMessageIsOnlyTheCode(t *testing.T) {
	err := coded(CodeProtocolError, errors.New("* BAD canary-server-text user=canary-login"))
	if err.Error() != "imap: protocol_error" {
		t.Errorf("Error() = %q", err.Error())
	}
	if wrapped := fmt.Errorf("folder 3: %w", err); Code(wrapped) != CodeProtocolError {
		t.Errorf("Code through wrapping = %q", Code(wrapped))
	}
}

func TestConnectUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	_, err = Dialer{}.Connect(t.Context(), ConnParams{Host: "127.0.0.1", Port: port, Security: SecurityTLS, Username: "u", Password: "p"})
	if Code(err) != CodeConnectFailed {
		t.Errorf("closed port: code = %q (%v)", Code(err), err)
	}
	_, err = Dialer{}.Connect(t.Context(), ConnParams{Host: "127.0.0.1", Port: port, Security: "bogus"})
	if c := Code(err); c != CodeConnectFailed && c != CodeProtocolError {
		t.Errorf("unknown security: code = %q", c)
	}
}
