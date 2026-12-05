package mailparse

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func parseFile(t *testing.T, name string) Parsed {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return Parse(f, IndexLimits)
}

func TestPlainUTF8(t *testing.T) {
	p := parseFile(t, "plain-utf8.eml")
	if p.Subject != "Grüße aus München" || p.MessageID != "plain-1@example.com" {
		t.Errorf("subject/id = %q %q", p.Subject, p.MessageID)
	}
	if p.From != (Address{Name: "Max Müller", Address: "max.mueller@example.com"}) {
		t.Errorf("from = %+v", p.From)
	}
	if len(p.To) != 2 || p.To[1].Address != "bob@example.net" || len(p.Cc) != 1 || p.Cc[0].Name != "Team" {
		t.Errorf("to/cc = %+v %+v", p.To, p.Cc)
	}
	if !p.Date.Equal(time.Date(2025, 11, 4, 9, 15, 0, 0, time.UTC)) {
		t.Errorf("date = %v", p.Date)
	}
	if !strings.Contains(p.Text, "schöne Grüße") || p.Broken || len(p.Attachments) != 0 {
		t.Errorf("parsed = %+v", p)
	}
}

func TestCharsets(t *testing.T) {
	tests := map[string]struct{ subject, from, text string }{
		"latin1-qp.eml": {"Änderung der Bestellung", "Jürgen Köhler", "die Änderung ist grün"},
		"latin9.eml":    {"Prix", "", "Total: 20 €"},
		"cp1252.eml":    {"Quotes", "", "He said “hello” – and left."},
	}
	for file, want := range tests {
		t.Run(file, func(t *testing.T) {
			p := parseFile(t, file)
			if p.Subject != want.subject || !strings.Contains(p.Text, want.text) || (want.from != "" && p.From.Name != want.from) {
				t.Errorf("subject %q, from %q, text %q", p.Subject, p.From.Name, p.Text)
			}
		})
	}
}

func TestHTMLOnly(t *testing.T) {
	p := parseFile(t, "html-only-base64.eml")
	if p.Text != "" || !strings.Contains(p.HTML, "<p>Newsletter &amp; Angebote</p>") {
		t.Fatalf("text %q html %q", p.Text, p.HTML)
	}
	got := IndexText(p, 1<<20)
	if got != "Newsletter & Angebote\nZweite Zeile\ndritte" {
		t.Errorf("index text = %q", got)
	}
}

func TestAlternative(t *testing.T) {
	p := parseFile(t, "alternative.eml")
	if strings.TrimSpace(p.Text) != "Plain version" || !strings.Contains(p.HTML, "HTML version") || len(p.Attachments) != 0 {
		t.Errorf("parsed = %+v", p)
	}
}

func TestMixedWithPDF(t *testing.T) {
	p := parseFile(t, "mixed-pdf.eml")
	if strings.TrimSpace(p.Text) != "Anbei die Rechnung." {
		t.Errorf("text = %q", p.Text)
	}
	want := Attachment{PartID: "2", FileName: "rechnung.pdf", ContentType: "application/pdf", Size: int64(len("%PDF-1.4 fake pdf content ") * 10)}
	if len(p.Attachments) != 1 || p.Attachments[0] != want {
		t.Errorf("attachments = %+v, want %+v", p.Attachments, want)
	}
}

func TestRelatedInlineImage(t *testing.T) {
	p := parseFile(t, "related-cid.eml")
	if !strings.Contains(p.HTML, "cid:logo@example.com") {
		t.Errorf("html = %q", p.HTML)
	}
	if len(p.Attachments) != 1 {
		t.Fatalf("attachments = %+v", p.Attachments)
	}
	a := p.Attachments[0]
	if a.PartID != "2" || !a.Inline || a.ContentID != "logo@example.com" || a.ContentType != "image/png" {
		t.Errorf("inline image = %+v", a)
	}
}

func TestNestedMessage(t *testing.T) {
	p := parseFile(t, "nested-rfc822.eml")
	if strings.TrimSpace(p.Text) != "See the forwarded message." {
		t.Errorf("text = %q", p.Text)
	}
	if len(p.Attachments) != 2 {
		t.Fatalf("attachments = %+v", p.Attachments)
	}
	csv, msg := p.Attachments[0], p.Attachments[1]
	if csv.PartID != "2.2" || csv.FileName != "data.csv" || csv.ContentType != "text/csv" {
		t.Errorf("inner attachment = %+v", csv)
	}
	if msg.PartID != "2" || msg.ContentType != "message/rfc822" || msg.FileName != "Original.eml" || msg.Size < 200 {
		t.Errorf("message part = %+v", msg)
	}

	raw, _ := os.ReadFile("testdata/nested-rfc822.eml")
	att, body, err := OpenPart(bytes.NewReader(raw), "2.2", 8)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(body)
	if att.FileName != "data.csv" || strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")) != "a,b\n1,2" {
		t.Errorf("OpenPart = %+v %q", att, b)
	}
	if _, _, err := OpenPart(bytes.NewReader(raw), "3", 8); !errors.Is(err, ErrPartNotFound) {
		t.Errorf("missing part: %v", err)
	}
}

func TestFileNames(t *testing.T) {
	for file, want := range map[string]string{"rfc2231-filename.eml": "Rechnung März.pdf", "rfc2047-filename.eml": "Straße.jpg"} {
		p := parseFile(t, file)
		if len(p.Attachments) != 1 || p.Attachments[0].FileName != want {
			t.Errorf("%s: attachments = %+v", file, p.Attachments)
		}
	}
}

func TestOpenPartDecodes(t *testing.T) {
	raw, _ := os.ReadFile("testdata/mixed-pdf.eml")
	att, body, err := OpenPart(bytes.NewReader(raw), "2", 8)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(body)
	if att.FileName != "rechnung.pdf" || !bytes.HasPrefix(b, []byte("%PDF-1.4")) {
		t.Errorf("OpenPart = %+v %q", att, b[:min(20, len(b))])
	}
	att, body, err = OpenPart(bytes.NewReader(raw), "1.2", 8)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(body)
	if att.ContentType != "text/html" || !strings.Contains(string(b), "Anbei") {
		t.Errorf("OpenPart 1.2 = %+v %q", att, b)
	}
}

func TestBrokenFallsBackToRawText(t *testing.T) {
	p := parseFile(t, "missing-boundary.eml")
	if !p.Broken || !strings.Contains(p.Text, "brokenmarker") || p.Subject != "Broken" {
		t.Errorf("parsed = %+v", p)
	}
	garbage := Parse(strings.NewReader("\x00\x01 not a message at all"), IndexLimits)
	if garbage.Subject != "" && !garbage.Broken {
		t.Errorf("garbage = %+v", garbage)
	}
}

func TestNoDateNoID(t *testing.T) {
	p := parseFile(t, "no-date-no-id.eml")
	if !p.Date.IsZero() || p.MessageID != "" || p.Subject != "Without date" || !strings.Contains(p.Text, "Body without date") {
		t.Errorf("parsed = %+v", p)
	}
}

func TestEightBitHeaders(t *testing.T) {
	p := parseFile(t, "8bit-headers.eml")
	if p.Subject != "Grüße" || p.From.Name != "Jürgen" {
		t.Errorf("subject %q from %+v", p.Subject, p.From)
	}
}

func TestTextIsCapped(t *testing.T) {
	msg := "Subject: big\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + strings.Repeat("ä", 100)
	p := Parse(strings.NewReader(msg), Limits{MaxText: 51, MaxHTML: 10, MaxDepth: 8})
	if !p.TextTruncated || len(p.Text) > 51 || !strings.HasPrefix(p.Text, "ää") || !strings.HasSuffix(p.Text, "ä") {
		t.Errorf("text %q (%d bytes), truncated %v", p.Text, len(p.Text), p.TextTruncated)
	}
	if got := IndexText(Parsed{Text: strings.Repeat("x", 10)}, 4); got != "xxxx" {
		t.Errorf("IndexText cap = %q", got)
	}
}

const (
	bigLines   = 1150 // lines of 57 input bytes per chunk
	bigChunks  = 800
	bigPayload = bigChunks * bigLines * 57
)

// bigMessage streams a message with a ~50 MiB base64 attachment, writing one
// pre-encoded chunk again and again.
func bigMessage(w *io.PipeWriter) {
	fmt.Fprint(w, "Subject: big\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n--B\r\nContent-Type: text/plain\r\n\r\nsmall body\r\n--B\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=big.bin\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	line := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, 57)) + "\r\n"
	chunk := []byte(strings.Repeat(line, bigLines))
	for range bigChunks {
		w.Write(chunk)
	}
	fmt.Fprint(w, "--B--\r\n")
	w.Close()
}

func TestLargeAttachmentIsStreamed(t *testing.T) {
	r, w := io.Pipe()
	go bigMessage(w)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	p := Parse(r, IndexLimits)
	runtime.ReadMemStats(&after)

	if len(p.Attachments) != 1 || p.Attachments[0].Size != bigPayload || strings.TrimSpace(p.Text) != "small body" {
		t.Fatalf("parsed = %+v", p)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 16<<20 {
		t.Errorf("allocated %d MiB while parsing a 50 MiB attachment", grown>>20)
	}
}
