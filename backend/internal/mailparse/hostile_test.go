package mailparse

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseBytes(t *testing.T, b []byte) Parsed {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("Parse panicked on %q: %v", preview(b), p)
		}
	}()
	return Parse(bytes.NewReader(b), IndexLimits)
}

func preview(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "…"
	}
	return string(b)
}

func nestedMultipart(depth int) string {
	var sb strings.Builder
	sb.WriteString("Subject: deep\r\nMIME-Version: 1.0\r\n")
	for i := range depth {
		sb.WriteString("Content-Type: multipart/mixed; boundary=\"b" + string(rune('a'+i%26)) + strings.Repeat("x", i) + "\"\r\n\r\n")
		sb.WriteString("--b" + string(rune('a'+i%26)) + strings.Repeat("x", i) + "\r\n")
	}
	sb.WriteString("Content-Type: text/plain\r\n\r\ninnermost-canary\r\n")
	return sb.String()
}

func nestedRFC822(depth int) string {
	var sb strings.Builder
	for range depth {
		sb.WriteString("Subject: wrap\r\nContent-Type: message/rfc822\r\n\r\n")
	}
	sb.WriteString("Subject: inner\r\nContent-Type: text/plain\r\n\r\ninnermost\r\n")
	return sb.String()
}

func TestParseHostileInputs(t *testing.T) {
	inputs := map[string]string{
		"empty":                    "",
		"only newline":             "\r\n",
		"no header separator":      "Subject: x",
		"binary garbage":           "\x00\xff\xfe\x01PK\x03\x04\x00\x00",
		"header without colon":     "this is not a header\r\n\r\nbody",
		"huge header line":         "Subject: " + strings.Repeat("A", 2<<20) + "\r\n\r\nbody",
		"many headers":             strings.Repeat("X-A: b\r\n", 100_000) + "\r\nbody",
		"multipart no boundary":    "Content-Type: multipart/mixed\r\n\r\n--x\r\n\r\nbody",
		"multipart empty boundary": "Content-Type: multipart/mixed; boundary=\"\"\r\n\r\n--\r\n\r\nbody\r\n----\r\n",
		"unterminated multipart":   "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhello",
		"bad base64":               "Content-Transfer-Encoding: base64\r\nContent-Type: text/plain\r\n\r\n!!!not base64***\r\n",
		"bad qp":                   "Content-Transfer-Encoding: quoted-printable\r\nContent-Type: text/plain\r\n\r\n=ZZ=\r\n=",
		"unknown encoding":         "Content-Transfer-Encoding: x-weird\r\n\r\nbody",
		"unknown charset":          "Content-Type: text/plain; charset=x-klingon\r\n\r\nbody",
		"bad rfc2047":              "Subject: =?utf-8?B?!!!?= =?x-nope?Q?a?= =?utf-8?Q?=ZZ?=\r\nFrom: =?utf-8?B?\r\n\r\nbody",
		"bad addresses":            "From: <<<@@@>>>\r\nTo: ,,,;;;\"\r\nCc: \"unterminated\r\n\r\nbody",
		"bad date":                 "Date: 99 Foo 99999 99:99:99 +9999\r\n\r\nbody",
		"bad content-type":         "Content-Type: ;;;===\"\r\n\r\nbody",
		"bad disposition":          "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Disposition: attachment; filename*=x''%ZZ%\r\n\r\nx\r\n--b--\r\n",
		"rfc822 empty":             "Content-Type: message/rfc822\r\n\r\n",
		"deep multipart":           nestedMultipart(200),
		"deep rfc822":              nestedRFC822(200),
		"html bomb":                "Content-Type: text/html\r\n\r\n" + strings.Repeat("<div>", 100_000),
		"nul in headers":           "Subject: a\x00b\r\nFrom: x\x00@y\r\n\r\nbody",
		"lf only":                  "Subject: lf\nContent-Type: multipart/alternative; boundary=b\n\n--b\nContent-Type: text/plain\n\nplain\n--b--\n",
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			p := parseBytes(t, []byte(in))
			if len(IndexText(p, 1<<20)) > 1<<20 {
				t.Error("index text above its cap")
			}
		})
	}
}

func TestParseNestingIsBounded(t *testing.T) {
	p := parseBytes(t, []byte(nestedRFC822(200)))
	for _, a := range p.Attachments {
		if strings.Count(a.PartID, ".") > 2*IndexLimits.MaxDepth {
			t.Errorf("part %q is nested deeper than MaxDepth", a.PartID)
		}
	}
}

// TestParseMutatedFixtures truncates and corrupts every fixture at
// deterministic random points; Parse must never panic or hang.
func TestParseMutatedFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/*.eml")
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v", err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for _, f := range files {
		orig, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for range 60 {
			b := bytes.Clone(orig)
			switch rng.IntN(3) {
			case 0:
				b = b[:rng.IntN(len(b)+1)]
			case 1:
				for range 1 + rng.IntN(8) {
					b[rng.IntN(len(b))] = byte(rng.IntN(256))
				}
			case 2:
				i := rng.IntN(len(b))
				b = append(b[:i:i], append([]byte("\r\n--\r\n\r\n=?"), b[i:]...)...)
			}
			parseBytes(t, b)
			for _, id := range []string{"1", "2", "1.1", "2.1.2"} {
				openPart(t, b, id)
			}
		}
	}
}

func openPart(t *testing.T, b []byte, id string) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("OpenPart(%q) panicked: %v", id, p)
		}
	}()
	_, r, err := OpenPart(bytes.NewReader(b), id, ViewLimits.MaxDepth)
	if err == nil {
		io.Copy(io.Discard, r)
	}
}

func TestOpenPartHostileIDs(t *testing.T) {
	raw, err := os.ReadFile("testdata/nested-rfc822.eml")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "0", "-1", "1.", ".1", "a", "1..2", "99", "2.99", "1.2.3.4.5.6.7.8.9.10.11.12",
		"../../etc/passwd", "1/2", strings.Repeat("1.", 5000) + "1", "18446744073709551616"} {
		t.Run(id, func(t *testing.T) {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("panic: %v", p)
				}
			}()
			_, _, err := OpenPart(bytes.NewReader(raw), id, ViewLimits.MaxDepth)
			if !errors.Is(err, ErrPartNotFound) {
				t.Errorf("err = %v, want ErrPartNotFound", err)
			}
		})
	}
	deep := []byte(nestedRFC822(200))
	if _, _, err := OpenPart(bytes.NewReader(deep), strings.Repeat("1.", 150)+"1", ViewLimits.MaxDepth); !errors.Is(err, ErrPartNotFound) {
		t.Errorf("deep part beyond MaxDepth: err = %v", err)
	}
}
