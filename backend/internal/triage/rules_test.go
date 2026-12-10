package triage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/db"
)

func TestRuleInputValidate(t *testing.T) {
	for name, tt := range map[string]struct {
		in   RuleInput
		ok   bool
		want RuleInput
	}{
		"address lower-cased": {RuleInput{SenderKind: SenderAddress, Sender: " Bob@Example.COM ", Disposition: DispTrash}, true,
			RuleInput{SenderKind: SenderAddress, Sender: "bob@example.com", Disposition: DispTrash, CopyTo: []string{}}},
		"domain without @": {RuleInput{SenderKind: SenderDomain, Sender: "@Shop.Example.com", Subject: "  Invoice ", Disposition: DispArchive, CopyTo: []string{"paperless", "paperless"}}, true,
			RuleInput{SenderKind: SenderDomain, Sender: "shop.example.com", Subject: "Invoice", Disposition: DispArchive, CopyTo: []string{"paperless"}}},
		"keep without copies":     {RuleInput{SenderKind: SenderDomain, Sender: "example.com", Disposition: DispKeep}, true, RuleInput{SenderKind: SenderDomain, Sender: "example.com", Disposition: DispKeep, CopyTo: []string{}}},
		"no kind":                 {RuleInput{Sender: "a@b.c", Disposition: DispKeep}, false, RuleInput{}},
		"address without @":       {RuleInput{SenderKind: SenderAddress, Sender: "bob", Disposition: DispKeep}, false, RuleInput{}},
		"address two @":           {RuleInput{SenderKind: SenderAddress, Sender: "a@b@c", Disposition: DispKeep}, false, RuleInput{}},
		"address empty local":     {RuleInput{SenderKind: SenderAddress, Sender: "@b.c", Disposition: DispKeep}, false, RuleInput{}},
		"address with space":      {RuleInput{SenderKind: SenderAddress, Sender: "a b@c.d", Disposition: DispKeep}, false, RuleInput{}},
		"address too long":        {RuleInput{SenderKind: SenderAddress, Sender: strings.Repeat("a", 250) + "@b.cd", Disposition: DispKeep}, false, RuleInput{}},
		"domain single label":     {RuleInput{SenderKind: SenderDomain, Sender: "localhost", Disposition: DispKeep}, false, RuleInput{}},
		"domain empty label":      {RuleInput{SenderKind: SenderDomain, Sender: "a..b", Disposition: DispKeep}, false, RuleInput{}},
		"domain with @":           {RuleInput{SenderKind: SenderDomain, Sender: "a@b.c", Disposition: DispKeep}, false, RuleInput{}},
		"subject too long":        {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Subject: strings.Repeat("ä", 201), Disposition: DispKeep}, false, RuleInput{}},
		"subject control":         {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Subject: "a\x00b", Disposition: DispKeep}, false, RuleInput{}},
		"bad disposition":         {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Disposition: "delete"}, false, RuleInput{}},
		"empty key":               {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Disposition: DispKeep, CopyTo: []string{""}}, false, RuleInput{}},
		"key with comma":          {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Disposition: DispKeep, CopyTo: []string{"a,b"}}, false, RuleInput{}},
		"too many keys":           {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Disposition: DispKeep, CopyTo: strings.Split("a b c d e f g h i j k l", " ")}, false, RuleInput{}},
		"subject 200 runes is ok": {RuleInput{SenderKind: SenderDomain, Sender: "b.c", Subject: strings.Repeat("ä", 200), Disposition: DispKeep}, true, RuleInput{SenderKind: SenderDomain, Sender: "b.c", Subject: strings.Repeat("ä", 200), Disposition: DispKeep, CopyTo: []string{}}},
	} {
		t.Run(name, func(t *testing.T) {
			in := tt.in
			err := in.Validate()
			if (err == nil) != tt.ok {
				t.Fatalf("Validate() = %v, want ok %v", err, tt.ok)
			}
			if err != nil {
				if strings.Contains(err.Error(), tt.in.Sender) && tt.in.Sender != "" || tt.in.Subject != "" && strings.Contains(err.Error(), tt.in.Subject) {
					t.Errorf("error echoes the input: %v", err)
				}
				return
			}
			if in.SenderKind != tt.want.SenderKind || in.Sender != tt.want.Sender || in.Subject != tt.want.Subject || in.Disposition != tt.want.Disposition || !slices.Equal(in.CopyTo, tt.want.CopyTo) {
				t.Errorf("normalised = %+v, want %+v", in, tt.want)
			}
		})
	}
}

func TestCompareRulesMostSpecificFirst(t *testing.T) {
	base := time.Unix(1000, 0)
	rules := []Rule{
		{ID: "domain", SenderKind: SenderDomain, Sender: "example.com", CreatedAt: base},
		{ID: "subdomain", SenderKind: SenderDomain, Sender: "shop.example.com", CreatedAt: base},
		{ID: "domain-subject", SenderKind: SenderDomain, Sender: "example.com", Subject: "invoice", CreatedAt: base},
		{ID: "domain-longer-subject", SenderKind: SenderDomain, Sender: "example.com", Subject: "your invoice", CreatedAt: base},
		{ID: "address", SenderKind: SenderAddress, Sender: "a@example.com", CreatedAt: base},
		{ID: "address-subject", SenderKind: SenderAddress, Sender: "a@example.com", Subject: "x", CreatedAt: base},
		{ID: "domain-newer", SenderKind: SenderDomain, Sender: "other.org", CreatedAt: base.Add(time.Second)},
		{ID: "domain-same-second-later", SenderKind: SenderDomain, Sender: "third.org", CreatedAt: base, seq: 9},
	}
	slices.SortFunc(rules, compareRules)
	var got []string
	for _, r := range rules {
		got = append(got, r.ID)
	}
	want := []string{"address-subject", "address", "subdomain", "domain-longer-subject", "domain-subject", "domain-newer", "domain-same-second-later", "domain"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v\nwant    %v", got, want)
	}
}

func ruleIn(kind, sender, subject, disposition string, keys ...string) RuleInput {
	in := RuleInput{SenderKind: kind, Sender: sender, Subject: subject, Disposition: disposition, CopyTo: keys}
	if err := in.Validate(); err != nil {
		panic(err)
	}
	return in
}

func TestRuleStoreCRUD(t *testing.T) {
	e := newEnv(t, nil)
	s := NewRuleStore(e.db)
	ctx := t.Context()

	r, err := s.Create(ctx, e.userID, e.acc.ID, ruleIn(SenderDomain, "example.com", "Invoice", DispArchive, "paperless"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Enabled || r.Hits != 0 || r.LastUsedAt != nil || !r.CreatedAt.Equal(testNow) || !slices.Equal(r.CopyTo, []string{"paperless"}) {
		t.Errorf("created = %+v", r)
	}
	if _, err := s.Create(ctx, e.userID, e.acc.ID, ruleIn(SenderDomain, "EXAMPLE.com", "invoice", DispTrash), testNow); !errors.Is(err, ErrRuleExists) {
		t.Errorf("same match (case-insensitive) = %v, want ErrRuleExists", err)
	}
	other, err := s.Create(ctx, e.userID, e.acc.ID, ruleIn(SenderAddress, "bob@example.com", "", DispKeep), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, e.userID, e.acc.ID, other.ID, ruleIn(SenderDomain, "example.com", "INVOICE", DispKeep), testNow); !errors.Is(err, ErrRuleExists) {
		t.Errorf("update onto an existing match = %v, want ErrRuleExists", err)
	}

	off := false
	in := ruleIn(SenderAddress, "bob@example.com", "", DispTrash)
	in.Enabled = &off
	later := testNow.Add(time.Hour)
	u, err := s.Update(ctx, e.userID, e.acc.ID, other.ID, in, later)
	if err != nil {
		t.Fatal(err)
	}
	if u.Enabled || u.Disposition != DispTrash || !u.UpdatedAt.Equal(later) || !u.CreatedAt.Equal(testNow) {
		t.Errorf("updated = %+v", u)
	}
	u, err = s.Update(ctx, e.userID, e.acc.ID, other.ID, ruleIn(SenderAddress, "bob@example.com", "", DispKeep), later)
	if err != nil || u.Enabled {
		t.Errorf("update without enabled must keep it off: %+v, %v", u, err)
	}

	list, err := s.List(ctx, e.userID, e.acc.ID)
	if err != nil || len(list) != 2 || list[0].ID != other.ID {
		t.Fatalf("list = %+v, %v (address rule first)", list, err)
	}
	if got, err := s.List(ctx, "u2", e.acc.ID); err != nil || len(got) != 0 {
		t.Errorf("another user's list = %v, %v", got, err)
	}
	if _, err := s.Get(ctx, "u2", e.acc.ID, r.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("another user's get = %v", err)
	}
	if _, err := s.Update(ctx, "u2", e.acc.ID, r.ID, ruleIn(SenderDomain, "x.org", "", DispKeep), testNow); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("another user's update = %v", err)
	}
	if err := s.Delete(ctx, "u2", e.acc.ID, r.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("another user's delete = %v", err)
	}
	if err := s.Delete(ctx, e.userID, e.acc.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, e.userID, e.acc.ID, r.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

func TestRuleStoreLimit(t *testing.T) {
	e := newEnv(t, nil)
	s := NewRuleStore(e.db)
	for i := range MaxRules {
		if _, err := s.Create(t.Context(), e.userID, e.acc.ID, ruleIn(SenderAddress, fmt.Sprintf("a@d%d.org", i), "", DispKeep), testNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Create(t.Context(), e.userID, e.acc.ID, ruleIn(SenderDomain, "last.org", "", DispKeep), testNow); !errors.Is(err, ErrRuleLimit) {
		t.Errorf("rule %d = %v, want ErrRuleLimit", MaxRules+1, err)
	}
}

func TestRulesAreDeletedWithTheMailbox(t *testing.T) {
	e := newEnv(t, nil)
	s := NewRuleStore(e.db)
	if _, err := s.Create(t.Context(), e.userID, e.acc.ID, ruleIn(SenderDomain, "example.com", "", DispKeep), testNow); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Accounts.Delete(t.Context(), e.userID, e.acc.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.db.QueryRow("SELECT count(*) FROM triage_rules").Scan(&n); err != nil || n != 0 {
		t.Errorf("rules left after the mailbox delete: %d, %v", n, err)
	}
}

func TestServiceRuleTargetsAndKind(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.Rules = NewRuleStore(e.db)
	ctx := t.Context()
	if _, err := e.svc.CreateRule(ctx, e.userID, e.acc.ID, ruleIn(SenderDomain, "example.com", "", DispKeep, "nope")); !errors.Is(err, ErrUnknownTarget) {
		t.Errorf("unknown key = %v", err)
	}
	r, err := e.svc.CreateRule(ctx, e.userID, e.acc.ID, ruleIn(SenderDomain, "example.com", "", DispKeep, "paperless", e.kontorKey()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateRule(ctx, e.userID, e.acc.ID, r.ID, ruleIn(SenderDomain, "example.com", "", DispKeep, "nope")); !errors.Is(err, ErrUnknownTarget) {
		t.Errorf("unknown key on update = %v", err)
	}
	imp, err := e.svc.Accounts.FindOrCreateImport(ctx, e.userID, "Old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ListRules(ctx, e.userID, imp.ID); !errors.Is(err, accounts.ErrNotIMAP) {
		t.Errorf("rules of an import = %v", err)
	}
	if _, err := e.svc.ListRules(ctx, "u2", e.acc.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("rules of another user's mailbox = %v", err)
	}
}
