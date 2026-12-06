package export

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// TicketTTL is how long a download ticket can be redeemed.
const TicketTTL = 60 * time.Second

// Ticket lets a browser start a download without a bearer token: it is
// random, single-use, short-lived and bound to a user and a scope.
type Ticket struct {
	UserID    string
	AccountID string
	Expires   time.Time
}

// Tickets holds the open tickets (at most one per user; a new one replaces
// the old) and the users with an export running. Both live in memory, so a
// restart invalidates every ticket.
type Tickets struct {
	mu      sync.Mutex
	now     func() time.Time
	byID    map[string]Ticket
	byUser  map[string]string
	running map[string]bool
}

func NewTickets(now func() time.Time) *Tickets {
	if now == nil {
		now = time.Now
	}
	return &Tickets{now: now, byID: map[string]Ticket{}, byUser: map[string]string{}, running: map[string]bool{}}
}

// Issue creates a ticket for the user and scope.
func (t *Tickets) Issue(userID, accountID string) (string, Ticket) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	id := base64.RawURLEncoding.EncodeToString(b)

	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.byUser[userID]; ok {
		delete(t.byID, old)
	}
	tk := Ticket{UserID: userID, AccountID: accountID, Expires: t.now().Add(TicketTTL)}
	t.byID[id] = tk
	t.byUser[userID] = id
	return id, tk
}

// Redeem returns the ticket and removes it; unknown, used and expired
// tickets are refused.
func (t *Tickets) Redeem(id string) (Ticket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, ok := t.byID[id]
	if !ok {
		return Ticket{}, false
	}
	delete(t.byID, id)
	delete(t.byUser, tk.UserID)
	if !t.now().Before(tk.Expires) {
		return Ticket{}, false
	}
	return tk, true
}

// Running reports whether the user has an export in progress.
func (t *Tickets) Running(userID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running[userID]
}

// Begin marks an export of the user as running; false when one already is.
func (t *Tickets) Begin(userID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running[userID] {
		return false
	}
	t.running[userID] = true
	return true
}

func (t *Tickets) End(userID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.running, userID)
}
