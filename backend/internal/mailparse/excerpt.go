package mailparse

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime/quotedprintable"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-message/charset"
)

// Excerpt decodes the start of one MIME part for triage: raw is the part's
// body as sent (still transfer-encoded) and may be cut anywhere, encoding is
// its Content-Transfer-Encoding, charset the label of its text, html says
// whether it is HTML. The result is plain text with whitespace runs
// collapsed to single spaces, at most maxRunes runes. It never fails: what
// cannot be decoded gives "".
func Excerpt(raw []byte, encoding, charsetLabel string, html bool, maxRunes int) (out string) {
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	if maxRunes <= 0 || len(raw) == 0 {
		return ""
	}
	text := decodeCharset(decodeTransfer(raw, encoding), charsetLabel)
	if html {
		text = HTMLToText(text, 4*maxRunes)
	}
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > maxRunes {
		text = string([]rune(text)[:maxRunes])
	}
	return text
}

func decodeTransfer(raw []byte, encoding string) []byte {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		return decodeBase64(raw)
	case "quoted-printable":
		return decodeQP(raw)
	}
	return raw
}

// decodeBase64 ignores everything outside the alphabet, drops the
// incomplete last quantum and stops at the first quantum that does not
// decode, keeping what came before.
func decodeBase64(raw []byte) []byte {
	clean := make([]byte, 0, len(raw))
	for _, c := range raw {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/', c == '=':
			clean = append(clean, c)
		}
	}
	clean = clean[:len(clean)/4*4]
	out := make([]byte, 0, len(clean)/4*3)
	var quantum [3]byte
	for i := 0; i+4 <= len(clean); i += 4 {
		n, err := base64.StdEncoding.Decode(quantum[:], clean[i:i+4])
		if err != nil {
			break
		}
		out = append(out, quantum[:n]...)
	}
	return out
}

// decodeQP drops an escape cut at the end and keeps what decoded before an
// error.
func decodeQP(raw []byte) []byte {
	switch n := len(raw); {
	case n >= 1 && raw[n-1] == '=':
		raw = raw[:n-1]
	case n >= 2 && raw[n-2] == '=':
		raw = raw[:n-2]
	}
	out, _ := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
	return out
}

// decodeCharset converts to UTF-8. A rune cut by the truncation is dropped;
// an unknown label counts as UTF-8 when the bytes are valid, else as
// Windows-1252, like Parse.
func decodeCharset(b []byte, label string) string {
	label = strings.TrimSpace(label)
	if label != "" && !strings.EqualFold(label, "utf-8") && !strings.EqualFold(label, "us-ascii") {
		if r, err := charset.Reader(label, bytes.NewReader(b)); err == nil {
			if decoded, err := io.ReadAll(r); err == nil || len(decoded) > 0 {
				return strings.TrimRight(cleanText(string(decoded)), "�")
			}
		}
	}
	return cleanText(string(trimCutRune(b)))
}

// trimCutRune drops an incomplete UTF-8 sequence at the end of b (a rune
// cut by the truncation); invalid bytes elsewhere stay for cleanText.
func trimCutRune(b []byte) []byte {
	for k := 1; k <= 3 && k <= len(b); k++ {
		c := b[len(b)-k]
		if c < 0x80 {
			return b
		}
		if c >= 0xC0 {
			if utf8.FullRune(b[len(b)-k:]) {
				return b
			}
			return b[:len(b)-k]
		}
	}
	return b
}
