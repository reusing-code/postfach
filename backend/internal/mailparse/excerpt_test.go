package mailparse

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestExcerpt(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		encoding string
		charset  string
		html     bool
		max      int
		want     string
	}{
		{"7bit", "Hello\r\n  world\n\nagain", "7bit", "us-ascii", false, 100, "Hello world again"},
		{"no encoding", "plain", "", "", false, 100, "plain"},
		{"8bit utf-8", "Grüße", "8bit", "utf-8", false, 100, "Grüße"},
		{"qp", "Gr=C3=BC=C3=9Fe soft=\r\nbreak", "quoted-printable", "utf-8", false, 100, "Grüße softbreak"},
		{"qp cut mid-sequence", "Gr=C3=BC=C3=", "quoted-printable", "utf-8", false, 100, "Grü"},
		{"qp cut after equals", "Gr=C3=BC=", "quoted-printable", "utf-8", false, 100, "Grü"},
		{"qp cut mid-rune", "Gr=C3=BC=C3", "quoted-printable", "utf-8", false, 100, "Grü"},
		{"qp stray equals", "a=b c", "quoted-printable", "utf-8", false, 100, "a=b c"},
		{"qp latin1", "H=E4user", "quoted-printable", "iso-8859-1", false, 100, "Häuser"},
		{"base64", b64("Hello world"), "base64", "utf-8", false, 100, "Hello world"},
		{"base64 line wrapped", b64("Hello world, this is long")[:12] + "\r\n" + b64("Hello world, this is long")[12:], "base64", "utf-8", false, 100, "Hello world, this is long"},
		{"base64 cut mid-quantum", b64("Hello world")[:10], "base64", "utf-8", false, 100, "Hello"},
		{"base64 cut mid-rune", b64("Grüße")[:4], "base64", "utf-8", false, 100, "Gr"},
		{"base64 garbage", "!!!! ???? ####", "base64", "utf-8", false, 100, ""},
		{"base64 garbage after good", b64("good") + "@@@@", "base64", "utf-8", false, 100, "good"},
		{"iso-8859-1 bytes", "Gr\xfc\xdfe", "8bit", "ISO-8859-1", false, 100, "Grüße"},
		{"windows-1252 bytes", "\x80 5 \x93q\x94", "8bit", "windows-1252", false, 100, "€ 5 “q”"},
		{"unknown charset valid utf-8", "Grüße", "8bit", "x-unknown", false, 100, "Grüße"},
		{"unknown charset invalid utf-8", "Gr\xfce", "8bit", "x-unknown", false, 100, "Grüe"},
		{"no charset invalid utf-8", "caf\xe9 au lait", "8bit", "", false, 100, "café au lait"},
		{"utf-8 cut mid-rune", "Gr\xc3", "8bit", "utf-8", false, 100, "Gr"},
		{"html only", "<style>p{color:red}</style><script>alert(1)</script><p>Hello <b>there</b></p><p>second</p>", "7bit", "utf-8", true, 100, "Hello there second"},
		{"html cut mid-tag", "<p>Hello</p><p>wor<a hre", "7bit", "utf-8", true, 100, "Hello wor"},
		{"html base64", b64("<html><body><h1>Rechnung</h1> &amp; mehr</body></html>"), "base64", "utf-8", true, 100, "Rechnung & mehr"},
		{"empty", "", "base64", "utf-8", false, 100, ""},
		{"zero max", "abc", "", "", false, 0, ""},
		{"cap", "abcdefghij", "", "", false, 4, "abcd"},
		{"cap multibyte", strings.Repeat("ü", 50), "8bit", "utf-8", false, 7, "üüüüüüü"},
		{"binary garbage", "\x00\x01\x02\xff\xfe", "binary", "utf-8", false, 100, "\x00\x01\x02ÿþ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Excerpt([]byte(tt.raw), tt.encoding, tt.charset, tt.html, tt.max)
			if got != tt.want {
				t.Errorf("Excerpt = %q, want %q", got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("invalid UTF-8: %q", got)
			}
		})
	}
}

func TestExcerptCapsAt2000Runes(t *testing.T) {
	long := strings.Repeat("Grüße ", 1000)
	got := Excerpt([]byte(long), "8bit", "utf-8", false, 2000)
	if n := utf8.RuneCountInString(got); n != 2000 {
		t.Errorf("runes = %d", n)
	}
}

func TestExcerptNeverPanicsOnAnyCut(t *testing.T) {
	fixtures := []struct {
		raw, encoding, charset string
		html                   bool
	}{
		{"Gr=C3=BC=C3=9Fe und =E2=82=AC mehr text\r\nzweite Zeile=\r\nfortgesetzt", "quoted-printable", "utf-8", false},
		{b64("Grüße € und mehr Text über mehrere Zeilen, mit Umlauten: äöüß"), "base64", "utf-8", false},
		{"<html><head><style>x{}</style></head><body><p>Hallo &auml; Welt</p><a href=\"u\">link</a></body></html>", "7bit", "utf-8", true},
		{"Gr\xfc\xdfe \x80 caf\xe9", "8bit", "windows-1252", false},
		{"\x1b$B$3$s$K$A$O\x1b(B text", "7bit", "iso-2022-jp", false},
		{"\x82\xb1\x82\xf1\x82\xc9\x82\xbf\x82\xcd", "8bit", "shift_jis", false},
	}
	for _, f := range fixtures {
		for cut := 0; cut <= len(f.raw); cut++ {
			got := Excerpt([]byte(f.raw[:cut]), f.encoding, f.charset, f.html, 2000)
			if !utf8.ValidString(got) {
				t.Fatalf("%s cut at %d: invalid UTF-8 %q", f.encoding+"/"+f.charset, cut, got)
			}
		}
	}
	for _, label := range []string{"", "utf-8", "bogus", "\x00", "iso-8859-1"} {
		for _, enc := range []string{"", "base64", "quoted-printable", "7bit", "weird"} {
			Excerpt([]byte("\xff\xfe=\x00=ZZ====\r\n"), enc, label, true, 10)
			Excerpt(nil, enc, label, false, 10)
		}
	}
}
