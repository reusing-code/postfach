package triage

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
)

func TestRuleMatches(t *testing.T) {
	addr := Rule{SenderKind: SenderAddress, Sender: "bob@example.com"}
	dom := Rule{SenderKind: SenderDomain, Sender: "example.com"}
	subj := Rule{SenderKind: SenderDomain, Sender: "example.com", Subject: "Rechnung"}
	umlaut := Rule{SenderKind: SenderAddress, Sender: "bob@example.com", Subject: "Änderung"}
	for _, tt := range []struct {
		name             string
		rule             Rule
		address, subject string
		want             bool
	}{
		{"address equal", addr, "bob@example.com", "x", true},
		{"address other", addr, "bobby@example.com", "x", false},
		{"address is not a domain match", addr, "bob@sub.example.com", "x", false},
		{"domain", dom, "a@example.com", "", true},
		{"subdomain", dom, "a@mail.example.com", "", true},
		{"suffix without dot", dom, "a@notexample.com", "", false},
		{"other domain", dom, "a@example.org", "", false},
		{"no @", dom, "example.com", "", false},
		{"subject contains, any case", subj, "a@example.com", "Ihre RECHNUNG 42", true},
		{"subject missing", subj, "a@example.com", "Newsletter", false},
		{"subject matches, sender not", subj, "a@example.org", "Rechnung", false},
		{"unicode case", umlaut, "bob@example.com", "ÄNDERUNG Ihres Vertrags", true},
	} {
		if got := tt.rule.matches(tt.address, tt.subject); got != tt.want {
			t.Errorf("%s: matches = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMatchRuleTakesTheMostSpecificEnabledRule(t *testing.T) {
	rules := []Rule{
		{ID: "domain", SenderKind: SenderDomain, Sender: "example.com", Enabled: true},
		{ID: "address-off", SenderKind: SenderAddress, Sender: "bob@example.com", Enabled: false},
		{ID: "sub", SenderKind: SenderDomain, Sender: "news.example.com", Enabled: true},
		{ID: "address-subject", SenderKind: SenderAddress, Sender: "bob@example.com", Subject: "invoice", Enabled: true},
	}
	slices.SortFunc(rules, compareRules)
	for _, tt := range []struct{ address, subject, want string }{
		{"bob@example.com", "Invoice 1", "address-subject"},
		{"bob@example.com", "Hello", "domain"},
		{"x@news.example.com", "Invoice", "sub"},
		{"x@example.org", "Invoice", ""},
	} {
		r, ok := matchRule(rules, tt.address, tt.subject)
		if r.ID != tt.want || ok != (tt.want != "") {
			t.Errorf("%s %q: rule %q (%v), want %q", tt.address, tt.subject, r.ID, ok, tt.want)
		}
	}
}

// rulesEnv is newEnv with a rule store and a Trash folder.
func rulesEnv(t *testing.T, mutate func(*accounts.Input)) *env {
	t.Helper()
	e := newEnv(t, mutate)
	e.srv.AddFolder("Trash", 7, trashAttr())
	e.svc.Rules = NewRuleStore(e.db)
	return e
}

func (e *env) addRule(in RuleInput) Rule {
	e.t.Helper()
	if err := in.Validate(); err != nil {
		e.t.Fatal(err)
	}
	r, err := e.svc.Rules.Create(e.t.Context(), e.userID, e.acc.ID, in, testNow.Add(-time.Hour))
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func itemBySubject(t *testing.T, p Proposal, subject string) Item {
	t.Helper()
	for _, it := range p.Items {
		if it.Subject == subject {
			return it
		}
	}
	t.Fatalf("no item %q in %+v", subject, p.Items)
	return Item{}
}

func TestProposeAppliesRulesBeforeTheLLM(t *testing.T) {
	e := rulesEnv(t, nil)
	date := "Mon, 02 Jun 2025 10:00:00 +0000"
	e.srv.Append("INBOX", rawMail("Shop <orders@shop.example.com>", "Your invoice 7", date, "canary-ruled-body-1"), testNow)
	e.srv.Append("INBOX", rawMail("news@shop.example.com", "Weekly deals", date, "canary-ruled-body-2"), testNow)
	e.srv.Append("INBOX", rawMail("Login <NoReply@Bank.example>", "Your code", date, "canary-ruled-body-3"), testNow)
	e.srv.Append("INBOX", rawMail("friend@example.org", "Dinner?", date, "llm-body"), testNow)

	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "example.com", Subject: "invoice", CopyTo: []string{"paperless", e.kontorKey()}, Disposition: DispArchive})
	shop := e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "shop.example.com", Disposition: DispTrash})
	keep := e.addRule(RuleInput{SenderKind: SenderAddress, Sender: "noreply@bank.example", Disposition: DispKeep})
	e.addRule(RuleInput{SenderKind: SenderAddress, Sender: "friend@example.org", Disposition: DispTrash, Enabled: new(false)})
	e.answer(always(DispArchive, "paperless"))

	p := e.propose(0)
	if len(p.Items) != 4 {
		t.Fatalf("items = %+v", p.Items)
	}
	// shop.example.com has more labels than example.com, so it wins over
	// the subject rule of the shorter domain.
	got := itemBySubject(t, p, "Your invoice 7")
	if got.Source != SourceRule || got.RuleID != shop.ID || got.Disposition != DispTrash || got.Reason != ReasonRule || len(got.CopyTo) != 0 {
		t.Errorf("invoice item = %+v", got)
	}
	got = itemBySubject(t, p, "Weekly deals")
	if got.Source != SourceRule || got.RuleID != shop.ID || got.Disposition != DispTrash {
		t.Errorf("deals item = %+v", got)
	}
	got = itemBySubject(t, p, "Your code")
	if got.Source != SourceRule || got.RuleID != keep.ID || got.Disposition != DispKeep || len(got.CopyTo) != 0 || got.Reason != ReasonRule {
		t.Errorf("keep item = %+v", got)
	}
	got = itemBySubject(t, p, "Dinner?")
	if got.Source != SourceLLM || got.RuleID != "" || got.Disposition != DispArchive || !slices.Equal(got.CopyTo, []string{"paperless"}) {
		t.Errorf("LLM item = %+v", got)
	}

	ins := requestInputs(t, e.fake)
	if len(ins) != 1 || len(ins[0].Mails) != 1 || ins[0].Mails[0].Subject != "Dinner?" || ins[0].Mails[0].ID != 1 {
		t.Fatalf("LLM input = %+v", ins)
	}
	wire := e.srv.Wire()
	if !strings.Contains(wire, "llm-body") {
		t.Fatal("the wire log does not show the excerpt fetch")
	}
	if strings.Contains(wire, "canary-ruled-body") {
		t.Error("the body of a mail a rule matched was read")
	}

	rules, err := e.svc.Rules.List(t.Context(), e.userID, e.acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		want := map[string]int64{shop.ID: 2, keep.ID: 1}[r.ID]
		if r.Hits != want {
			t.Errorf("rule %s hits = %d, want %d", r.ID, r.Hits, want)
		}
		if used := r.LastUsedAt != nil && r.LastUsedAt.Equal(testNow); used != (want > 0) {
			t.Errorf("rule %s last used = %v", r.ID, r.LastUsedAt)
		}
	}
	if !strings.Contains(e.logs.String(), "rule_matched=3") {
		t.Errorf("log has no rule count:\n%s", e.logs.String())
	}
}

func TestProposeWithEveryMailRuledCallsNoLLM(t *testing.T) {
	e := rulesEnv(t, nil)
	e.addMails(3)
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "example.com", CopyTo: []string{"paperless"}, Disposition: DispKeep})
	p := e.propose(0)
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("LLM requests = %d", n)
	}
	for _, it := range p.Items {
		if it.Source != SourceRule || it.Disposition != DispKeep || !slices.Equal(it.CopyTo, []string{"paperless"}) {
			t.Errorf("item = %+v", it)
		}
	}
	if p.LLMError != "" {
		t.Errorf("llmError = %q", p.LLMError)
	}
}

func TestRuleDecisionsStayWithinTheOffer(t *testing.T) {
	e := newEnv(t, func(in *accounts.Input) { in.Triage.ArchivePattern = "archive/{year}" })
	e.svc.Rules = NewRuleStore(e.db)
	e.srv.Append("INBOX", rawMail("a@trash.example", "t", "", "x"), testNow)
	e.srv.Append("INBOX", rawMail("a@gone.example", "g", "", "x"), testNow)
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "trash.example", Disposition: DispTrash})
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "gone.example", CopyTo: []string{"paperless", e.kontorKey()}, Disposition: DispArchive})

	// The Kontor target is removed after the rule was made.
	cfg := *e.acc.Triage
	cfg.KontorFolders = nil
	in := accounts.Input{Name: e.acc.Name, Host: e.acc.Host, Port: e.acc.Port, Username: e.acc.Username, Folders: e.acc.Folders, Triage: &cfg}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Accounts.Update(t.Context(), e.userID, e.acc.ID, in); err != nil {
		t.Fatal(err)
	}

	p := e.propose(0)
	if p.TrashFolder != nil {
		t.Fatalf("trash folder = %v", *p.TrashFolder)
	}
	got := itemBySubject(t, p, "t")
	if got.Source != SourceRule || got.Disposition != DispKeep || got.Reason != ReasonTrashUnavailable {
		t.Errorf("trash without a Trash folder = %+v", got)
	}
	got = itemBySubject(t, p, "g")
	if got.Disposition != DispArchive || !slices.Equal(got.CopyTo, []string{"paperless"}) || got.Reason != ReasonRule {
		t.Errorf("removed target = %+v", got)
	}
}

func TestRuleArchiveFallsBackWhenTheFolderCannotBeResolved(t *testing.T) {
	e := rulesEnv(t, nil)
	e.svc.archiveFolder = func(string, int, string) (string, error) { return "", errors.New("unresolvable") }
	e.addMails(1)
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "example.com", Disposition: DispArchive})
	got := e.propose(0).Items[0]
	if got.Source != SourceRule || got.Disposition != DispKeep || got.Reason != ReasonArchiveUnavailable {
		t.Errorf("item = %+v", got)
	}
}

func TestRuleCopiesAlreadyMadeAreNotOfferedAgain(t *testing.T) {
	e := rulesEnv(t, nil)
	e.addMails(1)
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "example.com", CopyTo: []string{"paperless", e.kontorKey()}, Disposition: DispKeep})
	p := e.propose(0)
	if _, err := e.svc.Apply(t.Context(), e.userID, e.acc.ID, []ApplyItem{{UID: p.Items[0].UID, UIDValidity: p.UIDValidity, CopyTo: []string{"paperless"}, Disposition: DispKeep}}); err != nil {
		t.Fatal(err)
	}
	got := e.propose(0).Items[0]
	if !slices.Equal(got.CopyTo, []string{e.kontorKey()}) || got.Source != SourceRule {
		t.Errorf("item after the paperless copy = %+v", got)
	}
}

func TestProposeWithoutLLMUsesRulesOnly(t *testing.T) {
	e := rulesEnv(t, nil)
	e.fake.Disabled = true
	e.srv.Append("INBOX", rawMail("a@ruled.example", "ruled", "", "canary-body-ruled"), testNow)
	e.srv.Append("INBOX", rawMail("b@other.example", "other", "", "canary-body-other"), testNow)
	e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "ruled.example", Disposition: DispTrash})
	p := e.propose(0)
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("LLM requests = %d", n)
	}
	if got := itemBySubject(t, p, "ruled"); got.Source != SourceRule || got.Disposition != DispTrash {
		t.Errorf("ruled = %+v", got)
	}
	if got := itemBySubject(t, p, "other"); got.Source != SourceNone || got.Disposition != DispKeep || got.Reason != ReasonNoRule || len(got.CopyTo) != 0 || p.LLMError != "" {
		t.Errorf("other = %+v, llmError %q", got, p.LLMError)
	}
	if strings.Contains(e.srv.Wire(), "canary-body") {
		t.Error("excerpts were read without an LLM")
	}
}
