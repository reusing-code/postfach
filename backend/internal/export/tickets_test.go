package export

import (
	"testing"
	"time"
)

func TestTickets(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tk := NewTickets(func() time.Time { return now })

	id, issued := tk.Issue("u1", "acc")
	if len(id) != 43 || !issued.Expires.Equal(now.Add(TicketTTL)) {
		t.Fatalf("issued %q %+v", id, issued)
	}
	got, ok := tk.Redeem(id)
	if !ok || got.UserID != "u1" || got.AccountID != "acc" {
		t.Fatalf("redeem = %+v %v", got, ok)
	}
	if _, ok := tk.Redeem(id); ok {
		t.Error("a ticket was redeemed twice")
	}
	if _, ok := tk.Redeem(""); ok {
		t.Error("empty ticket accepted")
	}

	expired, _ := tk.Issue("u1", "")
	now = now.Add(TicketTTL)
	if _, ok := tk.Redeem(expired); ok {
		t.Error("expired ticket accepted")
	}

	first, _ := tk.Issue("u1", "")
	second, _ := tk.Issue("u1", "")
	other, _ := tk.Issue("u2", "")
	if first == second {
		t.Fatal("tickets repeat")
	}
	if _, ok := tk.Redeem(first); ok {
		t.Error("a replaced ticket is still valid")
	}
	if _, ok := tk.Redeem(second); !ok {
		t.Error("the newest ticket is invalid")
	}
	if _, ok := tk.Redeem(other); !ok {
		t.Error("another user's ticket was replaced")
	}
	if len(tk.byID) != 0 || len(tk.byUser) != 0 {
		t.Errorf("tickets left: %v %v", tk.byID, tk.byUser)
	}
}

func TestOneExportPerUser(t *testing.T) {
	tk := NewTickets(nil)
	if !tk.Begin("u1") || tk.Begin("u1") || !tk.Running("u1") {
		t.Fatal("a second export of the same user started")
	}
	if !tk.Begin("u2") {
		t.Fatal("another user's export was blocked")
	}
	tk.End("u1")
	if tk.Running("u1") || !tk.Begin("u1") {
		t.Fatal("End did not release the user")
	}
}
