package export

import (
	"strings"
	"testing"
	"time"
)

func TestSegment(t *testing.T) {
	tests := []struct{ in, want string }{
		{"INBOX", "INBOX"},
		{"Entwürfe", "Entwürfe"},
		{"", "_"},
		{"   ", "_"},
		{".", "_"},
		{"..", "_"},
		{"...", "_"},
		{"a/b", "a_b"},
		{`a\b`, "a_b"},
		{`<>:"|?*`, "_______"},
		{"tab\there\x00\x1b", "tabhere"},
		{"trailing. ", "trailing"},
		{" spaced ", "spaced"},
		{"CON", "_CON"},
		{"nul.txt", "_nul.txt"},
		{"com1", "_com1"},
		{"console", "console"},
		{"bad\xffutf8", "badutf8"},
		{".hidden", ".hidden"},
	}
	for _, tt := range tests {
		if got := segment(tt.in, maxDirBytes); got != tt.want {
			t.Errorf("segment(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	long := segment(strings.Repeat("ä", 200), maxDirBytes)
	if len(long) > maxDirBytes || !strings.HasPrefix(long, "ää") || strings.ContainsRune(long, '�') {
		t.Errorf("long segment = %q (%d bytes)", long, len(long))
	}
}

func TestDirSegments(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"/", ""},
		{"INBOX", "INBOX"},
		{"[Gmail]/All Mail", "[Gmail]|All Mail"},
		{"../../etc", "_|_|etc"},
		{"/abs//path/", "abs|path"},
		{"INBOX.Sent", "INBOX.Sent"},
		{"mail.eml", "mail.eml_"},
	}
	for _, tt := range tests {
		if got := strings.Join(dirSegments(tt.in), "|"); got != tt.want {
			t.Errorf("dirSegments(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFileName(t *testing.T) {
	date := time.Date(2025, 3, 4, 23, 30, 0, 0, time.UTC)
	tests := []struct {
		file, want string
	}{
		{"", "2025-03-04_42.eml"},
		{"mail.eml", "mail.eml"},
		{"Mail.EML", "Mail.eml"},
		{"../../x.eml", ".._.._x.eml"},
		{"noext", "noext.eml"},
		{"CON.eml", "_CON.eml"},
		{".eml", "_.eml"},
		{strings.Repeat("x", 300) + ".eml", strings.Repeat("x", maxFileBytes-4) + ".eml"},
	}
	for _, tt := range tests {
		got := fileName(Message{Date: date, id: 42, first: Location{FileName: tt.file}})
		if got != tt.want {
			t.Errorf("fileName(%q) = %q, want %q", tt.file, got, tt.want)
		}
	}
}

func TestNamesAreUniqueIgnoringCase(t *testing.T) {
	n := names{}
	got := []string{
		n.unique("a/Mail.eml", ".eml", "1"),
		n.unique("a/mail.eml", ".eml", "2"),
		n.unique("a/MAIL.eml", ".eml", "2"),
		n.unique("A/mail_2.eml", ".eml", "3"),
		n.unique("Box", "", "mailbox"),
		n.unique("box", "", "mailbox"),
	}
	want := []string{"a/Mail.eml", "a/mail_2.eml", "a/MAIL_2_2.eml", "A/mail_2_3.eml", "Box", "box_mailbox"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("unique = %v, want %v", got, want)
	}
}
