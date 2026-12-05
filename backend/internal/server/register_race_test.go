package server

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

// TestConcurrentFirstRegistrationsCreateOneUser races several sign-ups on an
// empty instance: only one may become the first user.
func TestConcurrentFirstRegistrationsCreateOneUser(t *testing.T) {
	a := newTestApp(t)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			body := fmt.Sprintf(`{"email":"user%d@example.com","password":"correct horse battery"}`, i)
			codes[i] = a.request(t, http.MethodPost, "/api/v1/auth/register", "", body).Code
		})
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusForbidden:
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if created != 1 {
		t.Errorf("%d registrations succeeded, want 1 (codes %v)", created, codes)
	}
}
