package triage

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

const (
	copyUser     = "canary-copy-user@example.com"
	copyPassword = "canary-copy-password"
)

// remoteEnv is a mailbox whose copy targets (Paperless, Kontor) live in a
// second, disabled mailbox on another fake server. The copy mailbox has
// Paperless; Kontor is created by the apply.
type remoteEnv struct {
	*env
	dst  *imapfake.Server
	copy accounts.Account
}

func newRemoteEnv(t *testing.T, mutate func(*accounts.Input), opts ...imapfake.Option) *remoteEnv {
	t.Helper()
	e := newEnv(t, mutate, opts...)
	dst := imapfake.New(t, imapfake.WithMode(imapfake.Plain), imapfake.WithUser(copyUser, copyPassword))
	cfg := *e.acc.Triage
	dst.AddFolder(cfg.PaperlessFolder, 11)
	host, port := dst.Addr()
	in := accounts.Input{Name: "Copies", Enabled: ptr(false), Host: host, Port: port, Security: "none", Username: copyUser, Password: ptr(copyPassword)}
	if err := in.Validate(true); err != nil {
		t.Fatal(err)
	}
	copyAcc, err := e.svc.Accounts.Create(t.Context(), e.userID, in)
	if err != nil {
		t.Fatal(err)
	}
	e.setCopyAccount(copyAcc.ID)
	blobs, err := blobstore.New(t.TempDir(), blobstore.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Blobs, e.svc.MaxMessageSize = blobs, 1<<20
	return &remoteEnv{env: e, dst: dst, copy: copyAcc}
}

func (e *env) setCopyAccount(id string) {
	e.t.Helper()
	cfg := *e.acc.Triage
	cfg.CopyAccountID = id
	in := accounts.Input{Name: e.acc.Name, Host: e.acc.Host, Port: e.acc.Port, Security: string(e.acc.Security), Username: e.acc.Username, Folders: e.acc.Folders, Triage: &cfg}
	if err := in.Validate(false); err != nil {
		e.t.Fatal(err)
	}
	acc, err := e.svc.Accounts.Update(e.t.Context(), e.userID, e.acc.ID, in)
	if err != nil {
		e.t.Fatal(err)
	}
	e.acc = acc
}

// assertRemoteSafe checks both connections: the triaged mailbox never gets
// an APPEND and keeps every rule of assertSafe; the copy mailbox gets only
// CREATE and flagless APPEND into its target folders, never a selection or
// a change of an existing mail; every APPEND precedes the first disposition.
func (e *remoteEnv) assertRemoteSafe(triaged ...uint32) {
	e.t.Helper()
	assertSafe(e.t, e.srv, triaged, nil, []string{"archive/2025", "Trash"})
	targets := []string{e.acc.Triage.PaperlessFolder, e.acc.Triage.KontorFolders[0].Folder}
	firstDisposition := uint64(1<<63 - 1)
	for _, c := range e.srv.Calls() {
		if c.Verb == "APPEND" || slices.Contains(targets, c.Dest) {
			e.t.Errorf("triaged mailbox got %+v", c)
		}
		if (c.Verb == "UID MOVE" || c.Verb == "UID COPY") && c.Seq < firstDisposition {
			firstDisposition = c.Seq
		}
	}
	for _, c := range e.dst.Calls() {
		switch c.Verb {
		case "LOGIN", "LIST":
		case "CREATE":
			if !slices.Contains(targets, c.Dest) {
				e.t.Errorf("create outside the targets: %+v", c)
			}
		case "APPEND":
			if !slices.Contains(targets, c.Dest) || len(c.Flags) != 0 {
				e.t.Errorf("unsafe append %+v", c)
			}
			if c.Seq > firstDisposition {
				e.t.Errorf("append after a disposition started: %+v", c)
			}
		default:
			e.t.Errorf("copy mailbox got %+v", c)
		}
	}
}

func (e *remoteEnv) appends() int {
	n := 0
	for _, c := range e.dst.Calls() {
		if c.Verb == "APPEND" {
			n++
		}
	}
	return n
}

func TestRemoteCopies(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{"move": nil, "uidplus": {imapfake.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			e := newRemoteEnv(t, nil, opts...)
			e.seedMixed()
			res := e.apply(e.mixedItems())
			want := map[uint32]string{1: "applied", 2: "applied", 3: "applied", 4: "applied"}
			if got := results(res); !mapsEqual(got, want) || res.State != RunSucceeded {
				t.Fatalf("results %v state %s", got, res.State)
			}
			if res.Counts != (Counts{Archive: 2, Trash: 1, Keep: 1, Copies: 3}) {
				t.Errorf("counts = %+v", res.Counts)
			}
			if e.srv.HasFolder("Paperless") || e.srv.HasFolder("Kontor") {
				t.Error("target folders were created in the triaged mailbox")
			}
			if got := e.dst.UIDs("Paperless"); len(got) != 2 {
				t.Errorf("Paperless = %v", got)
			}
			if !e.dst.HasFolder("Kontor") || len(e.dst.UIDs("Kontor")) != 1 {
				t.Error("Kontor was not created with its copy")
			}
			for _, folder := range []string{"Paperless", "Kontor"} {
				for _, uid := range e.dst.UIDs(folder) {
					if !e.dst.InternalDate(folder, uid).Equal(testNow) || len(e.dst.Flags(folder, uid)) != 0 {
						t.Errorf("%s/%d: date %v flags %v", folder, uid, e.dst.InternalDate(folder, uid), e.dst.Flags(folder, uid))
					}
				}
			}
			if !bytes.Equal(e.dst.Body("Kontor", 1), e.srv.Body("archive/2025", 2)) && !bytes.Equal(e.dst.Body("Kontor", 1), e.srv.Body("archive/2025", 1)) {
				t.Error("the Kontor copy differs from the archived original")
			}
			if f := e.srv.Flags("INBOX", 4); len(f) != 0 {
				t.Errorf("the kept original changed flags: %v", f)
			}
			if got := e.srv.UIDs("INBOX"); !slices.Equal(got, []uint32{4, 5}) {
				t.Errorf("inbox = %v", got)
			}
			e.assertRemoteSafe(1, 2, 3, 4)

			var copies, remote string
			e.db.QueryRow("SELECT copies, remote_copies FROM triage_items WHERE uid = 3").Scan(&copies, &remote)
			if copies != remote || !strings.Contains(copies, "paperless") || !strings.Contains(copies, e.kontorKey()) {
				t.Errorf("row of mail 3: copies %q remote %q", copies, remote)
			}

			// A repeat appends nothing.
			before := e.appends()
			again := e.apply([]ApplyItem{{UID: 4, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep}})
			if got := results(again); got[4] != "stale/already_applied" || e.appends() != before {
				t.Errorf("repeat %v, appends %d → %d", got, before, e.appends())
			}
		})
	}
}

func TestRemoteCopyFailures(t *testing.T) {
	t.Run("dropped append", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.dst.DropOnCommand("APPEND")
		res := e.apply(e.mixedItems())
		got := results(res)
		for _, uid := range []uint32{1, 2, 3, 4} {
			if got[uid] != "not_applied/connection_lost" {
				t.Errorf("uid %d: %s", uid, got[uid])
			}
		}
		if len(e.srv.UIDs("INBOX")) != 5 || e.runErrorCode(res.RunID) != "connection_lost" {
			t.Errorf("inbox %v, run code %q", e.srv.UIDs("INBOX"), e.runErrorCode(res.RunID))
		}
		e.assertRemoteSafe(1, 2, 3, 4)
	})
	t.Run("refused append", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.dst.AddFolder("Kontor", 12)
		e.dst.RefuseAppend("Kontor")
		res := e.apply(e.mixedItems())
		got := results(res)
		if got[3] != "failed/copy_failed" || got[1] != "applied" || got[2] != "applied" || got[4] != "applied" {
			t.Errorf("results %v", got)
		}
		if !slices.Contains(e.srv.UIDs("INBOX"), 3) {
			t.Error("a mail whose copy failed was moved")
		}
		var copies string
		e.db.QueryRow("SELECT copies FROM triage_items WHERE uid = 3").Scan(&copies)
		if copies != "paperless" {
			t.Errorf("mail 3 copies = %q, want the paperless copy that was made", copies)
		}
		e.assertRemoteSafe(1, 2, 3, 4)
	})
	t.Run("too large", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.svc.MaxMessageSize = 10
		res := e.apply(e.mixedItems())
		got := results(res)
		if got[3] != "failed/too_large" || got[4] != "failed/too_large" || got[1] != "applied" || got[2] != "applied" {
			t.Errorf("results %v", got)
		}
		if e.appends() != 0 || !slices.Contains(e.srv.UIDs("INBOX"), 3) {
			t.Errorf("appends %d inbox %v", e.appends(), e.srv.UIDs("INBOX"))
		}
	})
	t.Run("fetch refused", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.srv.RefuseUID("INBOX", 4)
		res := e.apply(e.mixedItems())
		if got := results(res); got[4] != "failed/fetch_failed" || got[3] != "applied" {
			t.Errorf("results %v", got)
		}
	})
	t.Run("copy mailbox unreachable", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.dst.Close()
		res := e.apply(e.mixedItems())
		got := results(res)
		if got[3] != "failed/copy_account_unavailable" || got[4] != "failed/copy_account_unavailable" || got[1] != "applied" || got[2] != "applied" {
			t.Errorf("results %v", got)
		}
		if res.State != RunPartial || !slices.Contains(e.srv.UIDs("INBOX"), 3) {
			t.Errorf("state %s inbox %v", res.State, e.srv.UIDs("INBOX"))
		}
		if !strings.Contains(e.logs.String(), "triage copy mailbox unavailable") {
			t.Errorf("logs: %s", e.logs)
		}
	})
	t.Run("copy mailbox login refused", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		e.dst = imapfake.New(t, imapfake.WithMode(imapfake.Plain), imapfake.WithUser(copyUser, "another password"))
		host, port := e.dst.Addr()
		in := accounts.Input{Name: "Copies", Host: host, Port: port, Security: "none", Username: copyUser, Password: ptr(copyPassword)}
		if err := in.Validate(false); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Accounts.Update(t.Context(), e.userID, e.copy.ID, in); err != nil {
			t.Fatal(err)
		}
		res := e.apply(e.mixedItems())
		if got := results(res); got[3] != "failed/copy_account_unavailable" || got[1] != "applied" {
			t.Errorf("results %v", got)
		}
		if !strings.Contains(e.logs.String(), "code="+imapx.CodeAuthFailed) {
			t.Errorf("logs: %s", e.logs)
		}
	})
	t.Run("copy mailbox deleted", func(t *testing.T) {
		e := newRemoteEnv(t, nil)
		e.seedMixed()
		if err := e.svc.Accounts.Delete(t.Context(), e.userID, e.copy.ID); err != nil {
			t.Fatal(err)
		}
		res := e.apply(e.mixedItems())
		if got := results(res); got[3] != "failed/unknown_target" || got[4] != "failed/unknown_target" || got[1] != "applied" {
			t.Errorf("results %v", got)
		}
		p := e.propose(0)
		if !p.CopyAccountMissing || p.CopyAccount != nil || len(p.Targets) != 0 {
			t.Errorf("proposal copy account %+v missing %v targets %+v", p.CopyAccount, p.CopyAccountMissing, p.Targets)
		}
		e.svc.Rules = NewRuleStore(e.db)
		in := RuleInput{SenderKind: SenderDomain, Sender: "example.com", CopyTo: []string{"paperless"}, Disposition: DispKeep}
		if err := in.Validate(); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.CreateRule(t.Context(), e.userID, e.acc.ID, in); !errors.Is(err, ErrUnknownTarget) {
			t.Errorf("rule with a target of the deleted copy mailbox = %v", err)
		}
	})
}

func TestRemoteCopiesProposal(t *testing.T) {
	e := newRemoteEnv(t, nil)
	e.addMails(1)
	e.answer(always(DispKeep, "paperless"))
	p := e.propose(0)
	if p.CopyAccount == nil || p.CopyAccount.ID != e.copy.ID || p.CopyAccount.Name != "Copies" || p.CopyAccountMissing {
		t.Errorf("copy account = %+v (missing %v)", p.CopyAccount, p.CopyAccountMissing)
	}
	if len(p.Targets) != 2 || !slices.Equal(p.Items[0].CopyTo, []string{"paperless"}) {
		t.Errorf("targets %+v copyTo %v", p.Targets, p.Items[0].CopyTo)
	}
	for _, d := range p.Destinations {
		if (d.Folder == "Paperless" || d.Folder == "Kontor") && (!d.Remote || d.Exists) {
			t.Errorf("destination %+v", d)
		}
	}
	if len(e.dst.Calls()) != 0 {
		t.Errorf("the proposal connected to the copy mailbox: %+v", e.dst.Calls())
	}
}

// On Gmail only copies in the same mailbox are labels that Trash removes:
// copies into the copy mailbox may go with Trash, earlier same-mailbox
// copies still may not.
func TestRemoteCopiesOnGmail(t *testing.T) {
	e := newRemoteEnv(t, nil, imapfake.WithCapability(imapx.CapGmail))
	e.srv.AddFolder("Trash", 7, trashAttr())
	for range 3 {
		e.srv.Append("INBOX", rawMail("a@example.com", "copy+trash", mixedDate, "x"), testNow)
	}
	runID, err := e.svc.Runs.Create(t.Context(), e.userID, e.acc.ID, testNow)
	if err != nil {
		t.Fatal(err)
	}
	err = e.svc.Runs.AddItems(t.Context(), runID, []itemRow{
		{UIDValidity: 1, UID: 2, Disposition: DispKeep, Copies: []string{"paperless"}, Result: ResultApplied},
		{UIDValidity: 1, UID: 3, Disposition: DispKeep, Copies: []string{"paperless"}, RemoteCopies: []string{"paperless"}, Result: ResultApplied},
	})
	if err != nil {
		t.Fatal(err)
	}

	e.answerBySubject()
	p := e.propose(0)
	byUID := map[uint32]Item{}
	for _, it := range p.Items {
		byUID[it.UID] = it
	}
	if byUID[1].Disposition != DispTrash || byUID[2].Reason != ReasonGmailCopyTrash || byUID[3].Disposition != DispTrash {
		t.Errorf("proposal %+v", p.Items)
	}
	if !byUID[2].CopiedBefore || !byUID[2].CopiedInMailbox || !byUID[3].CopiedBefore || byUID[3].CopiedInMailbox {
		t.Errorf("copied before/in mailbox: 2 %v/%v, 3 %v/%v", byUID[2].CopiedBefore, byUID[2].CopiedInMailbox, byUID[3].CopiedBefore, byUID[3].CopiedInMailbox)
	}

	res := e.apply([]ApplyItem{
		{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispTrash},
		{UID: 2, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
		{UID: 3, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
	})
	if got := results(res); got[1] != "applied" || got[2] != "failed/gmail_copy_trash" || got[3] != "applied" {
		t.Errorf("results %v", got)
	}
	if len(e.dst.UIDs("Paperless")) != 1 || len(e.srv.UIDs("Trash")) != 2 {
		t.Errorf("paperless %v trash %v", e.dst.UIDs("Paperless"), e.srv.UIDs("Trash"))
	}
	e.assertRemoteSafe(1, 2, 3)
}

func TestRemoteCopiesLogNoPrivateData(t *testing.T) {
	e := newRemoteEnv(t, func(in *accounts.Input) {
		in.Triage.PaperlessFolder = "canary-paperless-folder"
		in.Triage.KontorFolders[0].Folder = "canary-kontor-folder"
	})
	e.seedMixed()
	e.dst.RefuseAppend("canary-paperless-folder")
	e.svc.Rules = NewRuleStore(e.db)
	e.answer(always(DispKeep, "paperless"))
	e.propose(0)
	e.apply(e.mixedItems())
	rows, err := e.db.Query("SELECT * FROM triage_items")
	if err != nil {
		t.Fatal(err)
	}
	var dump strings.Builder
	cols, _ := rows.Columns()
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		rows.Scan(ptrs...)
		for _, v := range vals {
			dump.WriteString(strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(asBytes(v)), "\n", " "), "\t", " ")) + " ")
		}
	}
	rows.Close()
	for _, canary := range []string{"canary-paperless-folder", "canary-kontor-folder", copyUser, copyPassword, "Copies", imapfake.ServerText} {
		if strings.Contains(e.logs.String(), canary) {
			t.Errorf("logs contain %q", canary)
		}
		if strings.Contains(dump.String(), canary) {
			t.Errorf("item rows contain %q", canary)
		}
	}
}

func asBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		return nil
	}
}
