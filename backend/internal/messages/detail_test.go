package messages

import "testing"

func TestSafeContentType(t *testing.T) {
	for in, want := range map[string]string{
		"application/pdf":              "application/pdf",
		"image/png":                    "image/png",
		"text/plain; charset=utf-8":    "text/plain",
		"text/html":                    "application/octet-stream",
		"TEXT/HTML; charset=utf-8":     "application/octet-stream",
		"image/svg+xml":                "application/octet-stream",
		"application/xhtml+xml":        "application/octet-stream",
		"application/atom+xml":         "application/octet-stream",
		"text/xml":                     "application/octet-stream",
		"application/javascript":       "application/octet-stream",
		"message/rfc822":               "application/octet-stream",
		"":                             "application/octet-stream",
		"garbage":                      "application/octet-stream",
		"text/html\r\nX-Injected: yes": "application/octet-stream",
	} {
		if got := safeContentType(in); got != want {
			t.Errorf("safeContentType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeFileName(t *testing.T) {
	long := ""
	for range 100 {
		long += "ä"
	}
	for in, want := range map[string]string{
		"rechnung.pdf":          "rechnung.pdf",
		"../../etc/passwd":      "passwd",
		`..\..\windows\win.ini`: "win.ini",
		`a"b\".pdf`:             ".pdf",
		"evil\r\nname.txt":      "evilname.txt",
		"":                      "fallback",
		"..":                    "fallback",
		"/":                     "fallback",
		long:                    long[:150],
	} {
		if got := safeFileName(in, "fallback"); got != want {
			t.Errorf("safeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
