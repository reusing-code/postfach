package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestHostileMessagePaths: malformed message and part IDs are client errors,
// never a 500, and never reveal anything.
func TestHostileMessagePaths(t *testing.T) {
	e := newMessageEnv(t)
	id := e.add(t, fixture(t, "nested-rfc822.eml"))
	base := fmt.Sprintf("/api/v1/messages/%d", id)

	for _, bad := range []string{"0", "-1", "abc", "1e3", "0x10", "99999999999999999999", "9223372036854775807", " 1", "1.0"} {
		p := "/api/v1/messages/" + url.PathEscape(bad)
		for _, suffix := range []string{"", "/raw", "/attachments/2"} {
			rec := e.request(t, http.MethodGet, p+suffix, e.token, "")
			if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
				t.Errorf("GET %s%s = %d", p, suffix, rec.Code)
			}
		}
	}

	for _, part := range []string{"0", "99", "2.99", "1.2.3.4.5.6.7.8.9.10.11.12.13", strings.Repeat("1.", 300) + "1",
		"..", "1..2", ".1", "1.", "a", "-1", "%2e%2e%2fraw", "18446744073709551616"} {
		rec := e.request(t, http.MethodGet, base+"/attachments/"+part, e.token, "")
		// ServeMux redirects ".." to the cleaned path instead of routing it.
		cleaned := part == ".." && rec.Code == http.StatusTemporaryRedirect
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound && !cleaned {
			t.Errorf("part %q: status %d", part, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "data.csv") {
			t.Errorf("part %q: response leaks content", part)
		}
	}

	expectStatus(t, e.request(t, http.MethodGet, base+"/attachments/2.2", e.token, ""), http.StatusOK)
	for _, q := range []string{"remote=1", "remote=yes", "remote=", "remote=%00", "remote=1&remote=0"} {
		expectStatus(t, e.request(t, http.MethodGet, base+"?"+q, e.token, ""), http.StatusOK)
	}
}
