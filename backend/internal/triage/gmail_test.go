package triage

import (
	"errors"
	"slices"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

// gmailEnv is a mailbox on a server that advertises X-GM-EXT-1, with a
// Trash folder and rules.
func gmailEnv(t *testing.T, gmail bool) *env {
	t.Helper()
	var opts []imapfake.Option
	if gmail {
		opts = append(opts, imapfake.WithCapability(imapx.CapGmail))
	}
	e := newEnv(t, nil, opts...)
	e.srv.AddFolder("Trash", 7, trashAttr())
	e.svc.Rules = NewRuleStore(e.db)
	return e
}

// answerBySubject scripts the LLM: "copy+trash" gets paperless and trash,
// everything else trash alone.
func (e *env) answerBySubject() {
	e.answer(func(m mailInput) llmItem {
		if m.Subject == "copy+trash" {
			return llmItem{CopyTo: []string{"paperless"}, Disposition: DispTrash, Reason: ReasonInvoice}
		}
		return llmItem{CopyTo: []string{}, Disposition: DispTrash, Reason: ReasonSpam}
	})
}

func TestGmailProposalNeverCombinesCopiesAndTrash(t *testing.T) {
	t.Run("gmail", func(t *testing.T) {
		e := gmailEnv(t, true)
		e.srv.Append("INBOX", rawMail("a@llm.example", "copy+trash", mixedDate, "x"), testNow)
		e.srv.Append("INBOX", rawMail("a@llm.example", "trash", mixedDate, "x"), testNow)
		e.srv.Append("INBOX", rawMail("a@rule.example", "rule", mixedDate, "x"), testNow)
		e.addRule(RuleInput{SenderKind: SenderDomain, Sender: "rule.example", CopyTo: []string{"paperless"}, Disposition: DispTrash})
		e.answerBySubject()
		p := e.propose(0)
		if !p.Gmail {
			t.Error("gmail = false")
		}
		if got := itemBySubject(t, p, "copy+trash"); got.Disposition != DispArchive || got.Reason != ReasonGmailCopyTrash || got.Source != SourceLLM || !slices.Equal(got.CopyTo, []string{"paperless"}) {
			t.Errorf("copy+trash = %+v", got)
		}
		if got := itemBySubject(t, p, "trash"); got.Disposition != DispTrash || got.Reason != ReasonSpam {
			t.Errorf("trash alone = %+v", got)
		}
		if got := itemBySubject(t, p, "rule"); got.Disposition != DispArchive || got.Reason != ReasonGmailCopyTrash || got.Source != SourceRule || !slices.Equal(got.CopyTo, []string{"paperless"}) {
			t.Errorf("rule = %+v", got)
		}
	})
	t.Run("gmail without an archive folder keeps", func(t *testing.T) {
		e := gmailEnv(t, true)
		e.svc.archiveFolder = func(string, int, string) (string, error) { return "", errors.New("unresolvable") }
		e.srv.Append("INBOX", rawMail("a@llm.example", "copy+trash", mixedDate, "x"), testNow)
		e.answerBySubject()
		if got := e.propose(0).Items[0]; got.Disposition != DispKeep || got.Reason != ReasonGmailCopyTrash || !slices.Equal(got.CopyTo, []string{"paperless"}) {
			t.Errorf("item = %+v", got)
		}
	})
	t.Run("gmail with a copy from an earlier run", func(t *testing.T) {
		e := gmailEnv(t, true)
		e.srv.Append("INBOX", rawMail("a@llm.example", "copy+trash", mixedDate, "x"), testNow)
		e.apply([]ApplyItem{{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep}})
		e.answerBySubject()
		if got := e.propose(0).Items[0]; got.Disposition != DispArchive || got.Reason != ReasonGmailCopyTrash || len(got.CopyTo) != 0 || !got.CopiedBefore {
			t.Errorf("item = %+v", got)
		}
	})
	t.Run("other servers", func(t *testing.T) {
		e := gmailEnv(t, false)
		e.srv.Append("INBOX", rawMail("a@llm.example", "copy+trash", mixedDate, "x"), testNow)
		e.answerBySubject()
		p := e.propose(0)
		if p.Gmail {
			t.Error("gmail = true")
		}
		if got := p.Items[0]; got.Disposition != DispTrash || !slices.Equal(got.CopyTo, []string{"paperless"}) {
			t.Errorf("item = %+v", got)
		}
	})
}

func TestGmailApplyRefusesTrashWithCopies(t *testing.T) {
	e := gmailEnv(t, true)
	for range 4 {
		e.srv.Append("INBOX", rawMail("a@example.com", "s", mixedDate, "x"), testNow)
	}
	// Mail 4 got its paperless copy in an earlier run.
	e.apply([]ApplyItem{{UID: 4, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep}})
	before := len(e.srv.Calls())

	res := e.apply([]ApplyItem{
		{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispTrash},
		{UID: 2, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
		{UID: 3, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispArchive},
		{UID: 4, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
	})
	got := results(res)
	if got[1] != "failed/gmail_copy_trash" || got[2] != "applied" || got[3] != "applied" || got[4] != "failed/gmail_copy_trash" {
		t.Errorf("results %v", got)
	}
	if inbox := e.srv.UIDs("INBOX"); !slices.Equal(inbox, []uint32{1, 4}) {
		t.Errorf("inbox = %v, want the refused mails 1 and 4 untouched", inbox)
	}
	for _, c := range e.srv.Calls()[before:] {
		if (c.Verb == "UID COPY" || c.Verb == "UID MOVE") && (slices.Contains(c.UIDs, 1) || slices.Contains(c.UIDs, 4)) {
			t.Errorf("a refused mail was written: %+v", c)
		}
	}
	e.safe(1, 2, 3, 4)
}

func TestTrashWithCopiesOnOtherServers(t *testing.T) {
	e := gmailEnv(t, false)
	e.srv.Append("INBOX", rawMail("a@example.com", "s", mixedDate, "x"), testNow)
	res := e.apply([]ApplyItem{{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispTrash}})
	if got := results(res); got[1] != "applied" {
		t.Errorf("results %v", got)
	}
	if len(e.srv.UIDs("Paperless")) != 1 || len(e.srv.UIDs("Trash")) != 1 {
		t.Error("copy or trash missing")
	}
}
