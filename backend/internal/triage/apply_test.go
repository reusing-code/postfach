package triage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
	"github.com/reusing-code/postfach/backend/internal/imapx"
)

const mixedDate = "Mon, 02 Jun 2025 10:00:00 +0000"

// seedMixed puts five mails into the inbox: 1 archive, 2 trash, 3 copies to
// both targets and archive, 4 kept with a copy, 5 flagged \Deleted by
// someone else (never part of an apply).
func (e *env) seedMixed() {
	e.t.Helper()
	e.srv.AddFolder("Trash", 3, trashAttr())
	for i := 1; i <= 5; i++ {
		e.srv.Append("INBOX", rawMail(fmt.Sprintf("s%d@example.com", i), fmt.Sprintf("subject %d", i), mixedDate, "body"), testNow)
	}
	e.srv.SetFlag("INBOX", 5, imap.FlagDeleted)
}

func (e *env) mixedItems() []ApplyItem {
	k := e.kontorKey()
	return []ApplyItem{
		{UID: 1, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive},
		{UID: 2, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
		{UID: 3, UIDValidity: 1, CopyTo: []string{"paperless", k}, Disposition: DispArchive},
		{UID: 4, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep},
	}
}

func (e *env) apply(items []ApplyItem) ApplyResult {
	e.t.Helper()
	res, err := e.svc.Apply(e.t.Context(), e.userID, e.acc.ID, items)
	if err != nil {
		e.t.Fatalf("Apply: %v", err)
	}
	return res
}

func results(res ApplyResult) map[uint32]string {
	out := map[uint32]string{}
	for _, it := range res.Items {
		out[it.UID] = it.Result
		if it.Code != "" {
			out[it.UID] += "/" + it.Code
		}
	}
	return out
}

// CLOSE and UNSELECT are not recorded by the fake: go-imap's server turns a
// CLOSE on a read-write session into a plain EXPUNGE, which is listed here
// (imapfake's TestUnselectAndExpungeIsRecordedAsPlainExpunge pins that).
var forbiddenVerbs = []string{"EXPUNGE", "DELETE", "RENAME", "APPEND", "SUBSCRIBE", "UNSUBSCRIBE", "STORE", "COPY", "MOVE"}

// assertSafe checks, for any mode and any outcome, the rules every write
// must keep: no plain EXPUNGE (which is also what a CLOSE would turn into), DELETE,
// RENAME; UID STORE only adds \Deleted to triaged UIDs; UID EXPUNGE carries
// exactly the UIDs of the UID STORE before it, which follow a UID COPY of
// the same UIDs; every copy to a target precedes every disposition.
func assertSafe(t *testing.T, srv *imapfake.Server, triaged []uint32, targetFolders, dispositionFolders []string) {
	t.Helper()
	calls := srv.Calls()
	firstDisposition := len(calls)
	for i, c := range calls {
		if slices.Contains(forbiddenVerbs, c.Verb) {
			t.Errorf("forbidden command %+v", c)
		}
		if (c.Verb == "UID MOVE" || slices.Contains(dispositionFolders, c.Dest)) && c.Verb != "CREATE" && i < firstDisposition {
			firstDisposition = i
		}
	}
	for i, c := range calls {
		switch c.Verb {
		case "UID STORE":
			if c.Op != "+FLAGS.SILENT" || !slices.Equal(c.Flags, []imap.Flag{imap.FlagDeleted}) {
				t.Errorf("unsafe store %+v", c)
			}
			for _, u := range c.UIDs {
				if !slices.Contains(triaged, u) {
					t.Errorf("store touches UID %d that was not triaged", u)
				}
			}
			if i == 0 || calls[i-1].Verb != "UID COPY" || !slices.Equal(calls[i-1].UIDs, c.UIDs) {
				t.Errorf("store %+v not right after a copy of the same UIDs", c)
			}
		case "UID EXPUNGE":
			if i == 0 || calls[i-1].Verb != "UID STORE" || !slices.Equal(calls[i-1].UIDs, c.UIDs) {
				t.Errorf("expunge %+v not right after a store of the same UIDs", c)
			}
		case "UID COPY":
			if slices.Contains(targetFolders, c.Dest) && i > firstDisposition {
				t.Errorf("copy to a target after a disposition started: %+v", c)
			}
		}
	}
}

func (e *env) safe(triaged ...uint32) {
	e.t.Helper()
	assertSafe(e.t, e.srv, triaged, []string{"Paperless", "Kontor"}, []string{"archive/2025", "archive.2025", "Trash"})
}

func TestApplyInTheThreeServerModes(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{
		"move":    nil,
		"uidplus": {imapfake.WithoutMove()},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil, opts...)
			e.seedMixed()
			res := e.apply(e.mixedItems())
			want := map[uint32]string{1: "applied", 2: "applied", 3: "applied", 4: "applied"}
			if got := results(res); !mapsEqual(got, want) || res.State != RunSucceeded {
				t.Fatalf("results %v state %s", got, res.State)
			}
			if res.Counts != (Counts{Archive: 2, Trash: 1, Keep: 1, Copies: 3}) {
				t.Errorf("counts = %+v", res.Counts)
			}
			if got := e.srv.UIDs("INBOX"); !slices.Equal(got, []uint32{4, 5}) {
				t.Errorf("inbox = %v", got)
			}
			if f := e.srv.Flags("INBOX", 5); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
				t.Errorf("someone else's \\Deleted mail changed: %v", f)
			}
			for folder, n := range map[string]int{"archive/2025": 2, "Trash": 1, "Paperless": 2, "Kontor": 1} {
				if got := len(e.srv.UIDs(folder)); got != n {
					t.Errorf("%s has %d mails, want %d", folder, got, n)
				}
			}
			e.safe(1, 2, 3, 4)

			var moves, stores, expunges int
			for _, c := range e.srv.Calls() {
				switch c.Verb {
				case "UID MOVE":
					moves++
				case "UID STORE":
					stores++
				case "UID EXPUNGE":
					expunges++
					if slices.Contains(c.UIDs, 4) || slices.Contains(c.UIDs, 5) {
						t.Errorf("expunge of UIDs that were not moved: %v", c.UIDs)
					}
				}
			}
			if name == "move" && (moves != 2 || stores != 0 || expunges != 0) {
				t.Errorf("MOVE mode: %d moves %d stores %d expunges", moves, stores, expunges)
			}
			if name == "uidplus" && (moves != 0 || stores != 2 || expunges != 2) {
				t.Errorf("UIDPLUS mode: %d moves %d stores %d expunges", moves, stores, expunges)
			}
		})
	}

	t.Run("neither", func(t *testing.T) {
		e := newEnv(t, nil, imapfake.WithoutMove(), imapfake.WithoutUIDPlus())
		e.seedMixed()
		_, err := e.svc.Apply(t.Context(), e.userID, e.acc.ID, e.mixedItems())
		if !errors.Is(err, ErrApplyUnsupported) {
			t.Fatalf("err = %v", err)
		}
		for _, c := range e.srv.Calls() {
			switch c.Verb {
			case "LOGIN", "LIST", "SELECT", "UID FETCH":
			default:
				t.Errorf("command before refusing: %+v", c)
			}
		}
		if len(e.srv.UIDs("INBOX")) != 5 || e.srv.HasFolder("archive/2025") {
			t.Error("the mailbox changed")
		}
		var n int
		e.db.QueryRow("SELECT count(*) FROM triage_runs").Scan(&n)
		if n != 0 {
			t.Errorf("a run was logged: %d", n)
		}
	})
}

func mapsEqual[K comparable, V comparable](a, b map[K]V) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestRefusedCopyLeavesTheOriginalAlone(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{"move": nil, "uidplus": {imapfake.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil, opts...)
			e.seedMixed()
			e.srv.AddFolder("Paperless", 9)
			e.srv.RefuseCopyTo("Paperless")
			res := e.apply(e.mixedItems())
			want := map[uint32]string{1: "applied", 2: "applied", 3: "failed/copy_failed", 4: "failed/copy_failed"}
			if got := results(res); !mapsEqual(got, want) || res.State != RunPartial {
				t.Fatalf("results %v state %s", got, res.State)
			}
			if got := e.srv.UIDs("INBOX"); !slices.Equal(got, []uint32{3, 4, 5}) {
				t.Errorf("inbox = %v: a mail whose copy failed must stay", got)
			}
			for _, uid := range []uint32{3, 4} {
				if f := e.srv.Flags("INBOX", uid); len(f) != 0 {
					t.Errorf("uid %d flagged %v", uid, f)
				}
			}
			if len(e.srv.UIDs("Kontor")) != 0 {
				t.Error("the other copy of a failed mail was made")
			}
			e.safe(1, 2, 3, 4)
		})
	}
}

func TestDroppedConnection(t *testing.T) {
	t.Run("at the first UID COPY", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		e.srv.DropOnCommand("UID COPY")
		res := e.apply(e.mixedItems())
		for uid, r := range results(res) {
			if r != "not_applied/connection_lost" {
				t.Errorf("uid %d: %s", uid, r)
			}
		}
		if res.State != RunFailed || len(e.srv.UIDs("INBOX")) != 5 {
			t.Errorf("state %s inbox %v", res.State, e.srv.UIDs("INBOX"))
		}
		e.safe(1, 2, 3, 4)
		e.assertRows(res.RunID, map[uint32]string{1: "not_applied", 2: "not_applied", 3: "not_applied", 4: "not_applied"})
	})
	t.Run("at the second UID MOVE keeps the first", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		chunks := 0
		e.svc.afterChunk = func() {
			chunks++
			if chunks == 3 { // two copy chunks and the archive move are done
				e.srv.DropOnCommand("UID MOVE")
			}
		}
		res := e.apply(e.mixedItems())
		want := map[uint32]string{1: "applied", 3: "applied", 4: "applied", 2: "not_applied/connection_lost"}
		if got := results(res); !mapsEqual(got, want) || res.State != RunPartial {
			t.Fatalf("results %v state %s", got, res.State)
		}
		if !slices.Equal(e.srv.UIDs("INBOX"), []uint32{2, 4, 5}) {
			t.Errorf("inbox = %v", e.srv.UIDs("INBOX"))
		}
		e.safe(1, 2, 3, 4)
		e.assertRows(res.RunID, map[uint32]string{1: "applied", 2: "not_applied", 3: "applied", 4: "applied"})
	})
	t.Run("at UID STORE of the fallback", func(t *testing.T) {
		e := newEnv(t, nil, imapfake.WithoutMove())
		e.seedMixed()
		e.srv.DropOnCommand("UID STORE")
		res := e.apply(e.mixedItems())
		// The archive chunk was copied but not flagged: reported failed (not
		// "not applied"), the originals stay unflagged in the inbox and the
		// copies sit in the destination.
		want := map[uint32]string{1: "failed/expunge_failed", 3: "failed/expunge_failed", 2: "not_applied/connection_lost", 4: "applied"}
		if got := results(res); !mapsEqual(got, want) || res.State != RunPartial {
			t.Fatalf("results %v state %s", got, res.State)
		}
		e.safe(1, 2, 3, 4)
		for _, c := range e.srv.Calls() {
			if c.Verb == "UID EXPUNGE" {
				t.Error("expunge after a dropped store")
			}
		}
		for _, uid := range []uint32{1, 3} {
			if f := e.srv.Flags("INBOX", uid); len(f) != 0 {
				t.Errorf("original %d flagged %v", uid, f)
			}
		}
		if !slices.Equal(e.srv.UIDs("INBOX"), []uint32{1, 2, 3, 4, 5}) || len(e.srv.UIDs("archive/2025")) != 2 || len(e.srv.UIDs("Trash")) != 0 {
			t.Errorf("inbox %v archive %d trash %d", e.srv.UIDs("INBOX"), len(e.srv.UIDs("archive/2025")), len(e.srv.UIDs("Trash")))
		}
		if f := e.srv.Flags("INBOX", 5); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
			t.Errorf("flags of the other mail: %v", f)
		}
		e.assertRows(res.RunID, map[uint32]string{1: "failed", 2: "not_applied", 3: "failed", 4: "applied"})

		// A repeat must not copy to the destination a second time.
		again := e.apply(e.mixedItems())
		got := results(again)
		if got[1] != "failed/expunge_failed" || got[3] != "failed/expunge_failed" || got[2] != "applied" || got[4] != "stale/already_applied" {
			t.Errorf("repeat results %v", got)
		}
		if n := len(e.srv.UIDs("archive/2025")); n != 2 {
			t.Errorf("archive has %d mails after a repeat, want 2 (no second copy)", n)
		}
		if n := len(e.srv.UIDs("Trash")); n != 1 {
			t.Errorf("trash has %d mails, want 1", n)
		}
		e.safe(1, 2, 3, 4)
	})
	t.Run("at UID EXPUNGE of the fallback", func(t *testing.T) {
		e := newEnv(t, nil, imapfake.WithoutMove())
		e.seedMixed()
		e.srv.DropOnCommand("UID EXPUNGE")
		res := e.apply(e.mixedItems())
		want := map[uint32]string{1: "failed/expunge_failed", 3: "failed/expunge_failed", 2: "not_applied/connection_lost", 4: "applied"}
		if got := results(res); !mapsEqual(got, want) || res.State != RunPartial {
			t.Fatalf("results %v state %s", got, res.State)
		}
		e.safe(1, 2, 3, 4)
		// The server state left behind: the originals are flagged \Deleted
		// in the inbox and the copies exist in the destination.
		for _, uid := range []uint32{1, 3} {
			if f := e.srv.Flags("INBOX", uid); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
				t.Errorf("original %d flags %v, want \\Deleted", uid, f)
			}
		}
		if !slices.Equal(e.srv.UIDs("INBOX"), []uint32{1, 2, 3, 4, 5}) || len(e.srv.UIDs("archive/2025")) != 2 {
			t.Errorf("inbox %v archive %d", e.srv.UIDs("INBOX"), len(e.srv.UIDs("archive/2025")))
		}
		if f := e.srv.Flags("INBOX", 5); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) {
			t.Errorf("flags of the other mail: %v", f)
		}
		again := e.apply(e.mixedItems())
		got := results(again)
		if got[1] != "stale/flagged_deleted" || got[3] != "stale/flagged_deleted" {
			t.Errorf("repeat results %v", got)
		}
		if n := len(e.srv.UIDs("archive/2025")); n != 2 {
			t.Errorf("archive has %d mails after a repeat, want 2", n)
		}
	})
}

func (e *env) assertRows(runID string, want map[uint32]string) {
	e.t.Helper()
	rows, err := e.db.Query("SELECT uid, result FROM triage_items WHERE run_id = ?", runID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	got := map[uint32]string{}
	for rows.Next() {
		var uid uint32
		var r string
		if err := rows.Scan(&uid, &r); err != nil {
			e.t.Fatal(err)
		}
		got[uid] = r
	}
	if !mapsEqual(got, want) {
		e.t.Errorf("item rows = %v, want %v", got, want)
	}
}

func TestStaleItems(t *testing.T) {
	t.Run("uidvalidity", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		e.srv.SetUIDValidity("INBOX", 77)
		res := e.apply(e.mixedItems())
		for uid, r := range results(res) {
			if r != "stale/uidvalidity_changed" {
				t.Errorf("uid %d: %s", uid, r)
			}
		}
		for _, c := range e.srv.Calls() {
			if c.Verb == "CREATE" || strings.HasPrefix(c.Verb, "UID C") || c.Verb == "UID MOVE" {
				t.Errorf("write after a stale batch: %+v", c)
			}
		}
		if res.State != RunSucceeded || res.Counts.Stale != 4 {
			t.Errorf("state %s counts %+v", res.State, res.Counts)
		}
	})
	t.Run("removed meanwhile, pre-flagged", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		e.srv.Remove("INBOX", 1)
		e.srv.SetFlag("INBOX", 2, imap.FlagDeleted)
		res := e.apply(e.mixedItems())
		got := results(res)
		if got[1] != "stale/uid_gone" || got[2] != "stale/flagged_deleted" || got[3] != "applied" || got[4] != "applied" {
			t.Errorf("results %v", got)
		}
		if f := e.srv.Flags("INBOX", 2); !slices.Equal(f, []imap.Flag{imap.FlagDeleted}) || !slices.Contains(e.srv.UIDs("INBOX"), 2) {
			t.Errorf("the pre-flagged mail was touched: %v", f)
		}
		e.safe(3, 4)
	})
	t.Run("applying twice", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		first := e.apply(e.mixedItems())
		second := e.apply(e.mixedItems())
		got := results(second)
		if got[1] != "stale/uid_gone" || got[2] != "stale/uid_gone" || got[3] != "stale/uid_gone" || got[4] != "stale/already_applied" {
			t.Errorf("second results %v", got)
		}
		if len(e.srv.UIDs("Paperless")) != 2 || len(e.srv.UIDs("Kontor")) != 1 || len(e.srv.UIDs("archive/2025")) != 2 {
			t.Errorf("a repeat duplicated mail: paperless %d kontor %d archive %d", len(e.srv.UIDs("Paperless")), len(e.srv.UIDs("Kontor")), len(e.srv.UIDs("archive/2025")))
		}
		if first.RunID == second.RunID {
			t.Error("same run")
		}
	})
	t.Run("a repeat copies only what is missing", func(t *testing.T) {
		e := newEnv(t, nil)
		e.seedMixed()
		k := e.kontorKey()
		e.apply([]ApplyItem{{UID: 4, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep}})
		res := e.apply([]ApplyItem{{UID: 4, UIDValidity: 1, CopyTo: []string{"paperless", k}, Disposition: DispKeep}})
		if got := results(res); got[4] != "applied" || res.Counts.Copies != 1 {
			t.Errorf("results %v counts %+v", got, res.Counts)
		}
		if len(e.srv.UIDs("Paperless")) != 1 || len(e.srv.UIDs("Kontor")) != 1 {
			t.Errorf("paperless %d kontor %d", len(e.srv.UIDs("Paperless")), len(e.srv.UIDs("Kontor")))
		}
	})
}

func TestFoldersAreCreatedOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	e.apply(e.mixedItems())
	created := map[string]int{}
	for _, c := range e.srv.Calls() {
		if c.Verb == "CREATE" {
			created[c.Dest]++
		}
	}
	want := map[string]int{"Paperless": 1, "Kontor": 1, "archive/2025": 1}
	if !mapsEqual(created, want) {
		t.Errorf("CREATE calls = %v, want %v (Trash exists)", created, want)
	}
}

func TestCreateRefusedFailsExactlyTheDependentItems(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	e.srv.RefuseCreate("archive/2025")
	res := e.apply(e.mixedItems())
	got := results(res)
	if got[1] != "failed/folder_create_failed" || got[3] != "failed/folder_create_failed" || got[2] != "applied" || got[4] != "applied" {
		t.Errorf("results %v", got)
	}
	if len(e.srv.UIDs("Kontor")) != 0 {
		t.Error("a copy was made for a mail that failed")
	}
	e.safe(1, 2, 3, 4)
}

func TestTrashUnknownAndUnknownTarget(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 3 {
		e.srv.Append("INBOX", rawMail("a@example.com", fmt.Sprint(i), mixedDate, "x"), testNow)
	}
	res := e.apply([]ApplyItem{
		{UID: 1, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash},
		{UID: 2, UIDValidity: 1, CopyTo: []string{"deadbeef"}, Disposition: DispArchive},
		{UID: 3, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive},
	})
	got := results(res)
	if got[1] != "failed/trash_unknown" || got[2] != "failed/unknown_target" || got[3] != "applied" {
		t.Errorf("results %v", got)
	}
}

func TestArchiveFolderUsesTheDelimiterAndTheServersYear(t *testing.T) {
	e := newEnv(t, nil, imapfake.WithDelimiter('.'))
	e.srv.Append("INBOX", rawMail("a@example.com", "boundary", "Wed, 31 Dec 2025 23:30:00 -0500", "x"), testNow)
	// The client cannot choose the folder: only the mail's own date counts.
	res := e.apply([]ApplyItem{{UID: 1, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive}})
	if results(res)[1] != "applied" || !e.srv.HasFolder("archive.2026") || len(e.srv.UIDs("archive.2026")) != 1 {
		t.Errorf("results %v, folder archive.2026 %v", results(res), e.srv.HasFolder("archive.2026"))
	}
	e.safe(1)
}

func TestChunking(t *testing.T) {
	e := newEnv(t, nil)
	for range 250 {
		e.srv.Append("INBOX", rawMail("a@example.com", "x", mixedDate, "x"), testNow)
	}
	var items []ApplyItem
	for uid := uint32(1); uid <= 250; uid++ {
		items = append(items, ApplyItem{UID: uid, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispArchive})
	}
	res := e.apply(items)
	if res.State != RunSucceeded || res.Counts.Archive != 250 || res.Counts.Copies != 250 {
		t.Fatalf("state %s counts %+v", res.State, res.Counts)
	}
	var sizes []int
	for _, c := range e.srv.Calls() {
		if (c.Verb == "UID COPY" || c.Verb == "UID MOVE") && len(c.UIDs) > chunkSize {
			t.Errorf("%s with %d UIDs", c.Verb, len(c.UIDs))
		}
		if c.Verb == "UID MOVE" {
			sizes = append(sizes, len(c.UIDs))
		}
	}
	if !slices.Equal(sizes, []int{100, 100, 50}) {
		t.Errorf("move chunks = %v", sizes)
	}
	e.safe(func() []uint32 {
		var u []uint32
		for i := uint32(1); i <= 250; i++ {
			u = append(u, i)
		}
		return u
	}()...)
}

func TestShutdownEndsAtAChunkBoundary(t *testing.T) {
	e := newEnv(t, nil)
	for range 250 {
		e.srv.Append("INBOX", rawMail("a@example.com", "x", mixedDate, "x"), testNow)
	}
	var items []ApplyItem
	for uid := uint32(1); uid <= 250; uid++ {
		items = append(items, ApplyItem{UID: uid, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive})
	}
	e.svc.afterChunk = func() { e.cancel() }
	res := e.apply(items)
	if res.State != RunInterrupted || res.Counts.Archive != 100 || res.Counts.NotApplied != 150 {
		t.Fatalf("state %s counts %+v", res.State, res.Counts)
	}
	for _, it := range res.Items {
		switch {
		case it.UID <= 100 && it.Result != "applied":
			t.Errorf("uid %d: %+v", it.UID, it)
		case it.UID > 100 && (it.Result != "not_applied" || it.Code != "shutting_down"):
			t.Errorf("uid %d: %+v", it.UID, it)
		}
	}
	if len(e.srv.UIDs("INBOX")) != 150 || len(e.srv.UIDs("archive/2025")) != 100 {
		t.Errorf("inbox %d archive %d", len(e.srv.UIDs("INBOX")), len(e.srv.UIDs("archive/2025")))
	}
	if _, err := e.svc.Apply(t.Context(), e.userID, e.acc.ID, items); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("apply after shutdown = %v", err)
	}
}

func TestRunLog(t *testing.T) {
	e := newEnv(t, func(in *accounts.Input) {})
	e.seedMixed()
	res := e.apply(e.mixedItems())

	rows, err := e.db.Query("SELECT run_id, uid_validity, uid, disposition, copies, result, code FROM triage_items")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var run, disp, copies, result, code string
		var validity, uid int
		if err := rows.Scan(&run, &validity, &uid, &disp, &copies, &result, &code); err != nil {
			t.Fatal(err)
		}
		n++
		for _, field := range []string{copies, code} {
			for _, bad := range []string{"Paperless", "Kontor", "/", "@", "subject"} {
				if strings.Contains(field, bad) {
					t.Errorf("row holds %q: %q", bad, field)
				}
			}
		}
	}
	if n != 4 {
		t.Errorf("rows = %d", n)
	}
	list, err := e.svc.Runs.ListByAccount(t.Context(), e.userID, e.acc.ID, HistoryLimit)
	if err != nil || len(list) != 1 || list[0].ID != res.RunID || list[0].Counts != res.Counts || list[0].State != RunSucceeded || list[0].FinishedAt == nil {
		t.Errorf("list = %+v, %v", list, err)
	}
}

func TestRunLogPrunesAndCascades(t *testing.T) {
	e := newEnv(t, nil)
	e.srv.Append("INBOX", rawMail("a@example.com", "x", mixedDate, "x"), testNow)
	var first string
	for i := range KeepRuns + 1 {
		id, err := e.svc.Runs.Create(t.Context(), e.userID, e.acc.ID, testNow.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = id
		}
		e.svc.Runs.AddItems(t.Context(), id, []itemRow{{UIDValidity: 1, UID: uint32(i + 1), Disposition: DispKeep, Copies: []string{"paperless"}, Result: ResultApplied}})
		e.svc.Runs.Finish(t.Context(), id, RunSucceeded, "", testNow)
	}
	if err := e.svc.Runs.Prune(t.Context(), e.acc.ID, KeepRuns); err != nil {
		t.Fatal(err)
	}
	var runs, items, firstRows int
	e.db.QueryRow("SELECT count(*) FROM triage_runs").Scan(&runs)
	e.db.QueryRow("SELECT count(*) FROM triage_items").Scan(&items)
	e.db.QueryRow("SELECT count(*) FROM triage_runs WHERE id = ?", first).Scan(&firstRows)
	if runs != KeepRuns || items != KeepRuns || firstRows != 0 {
		t.Errorf("runs %d items %d oldest kept %d", runs, items, firstRows)
	}
	if _, err := e.db.Exec("DELETE FROM accounts WHERE id = ?", e.acc.ID); err != nil {
		t.Fatal(err)
	}
	e.db.QueryRow("SELECT count(*) FROM triage_runs").Scan(&runs)
	e.db.QueryRow("SELECT count(*) FROM triage_items").Scan(&items)
	if runs != 0 || items != 0 {
		t.Errorf("after deleting the account: runs %d items %d", runs, items)
	}
}

func TestMarkInterruptedAtStartup(t *testing.T) {
	e := newEnv(t, nil)
	id, err := e.svc.Runs.Create(t.Context(), e.userID, e.acc.ID, testNow)
	if err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.Runs.MarkInterrupted(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("marked %d, %v", n, err)
	}
	list, _ := e.svc.Runs.ListByAccount(t.Context(), e.userID, e.acc.ID, 10)
	if len(list) != 1 || list[0].ID != id || list[0].State != RunInterrupted || list[0].FinishedAt == nil {
		t.Errorf("list = %+v", list)
	}
}

func TestApplyRequestValidation(t *testing.T) {
	ok := ApplyItem{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep}
	many := make([]ApplyItem, MaxApplyItems+1)
	for i := range many {
		many[i] = ApplyItem{UID: uint32(i + 1), UIDValidity: 1, Disposition: DispArchive}
	}
	keys := make([]string, 12)
	for i := range keys {
		keys[i] = fmt.Sprint(i)
	}
	for name, items := range map[string][]ApplyItem{
		"empty":             nil,
		"too many":          many,
		"bad disposition":   {{UID: 1, UIDValidity: 1, Disposition: "purge"}},
		"keep without copy": {{UID: 1, UIDValidity: 1, Disposition: DispKeep}},
		"duplicate uid":     {ok, ok},
		"zero uid":          {{UIDValidity: 1, Disposition: DispArchive}},
		"zero validity":     {{UID: 1, Disposition: DispArchive}},
		"too many keys":     {{UID: 1, UIDValidity: 1, CopyTo: keys, Disposition: DispArchive}},
	} {
		r := ApplyRequest{Items: items}
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r := ApplyRequest{Items: []ApplyItem{ok, {UID: 2, UIDValidity: 1, Disposition: DispTrash}}}
	if err := r.Validate(); err != nil || r.Items[1].CopyTo == nil {
		t.Errorf("valid request: %v %+v", err, r.Items)
	}
}

func TestApplyBusy(t *testing.T) {
	e := newEnv(t, nil)
	release, _ := e.reserve.Reserve(e.acc.ID)
	defer release()
	if _, err := e.svc.Apply(t.Context(), e.userID, e.acc.ID, e.mixedItems()); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v", err)
	}
}

// The IMAP context is ended at a known point (after the first copy chunk),
// not by wall-clock timing, so the test does not depend on runner speed.
func TestTimedOutApplyStillWritesTheLog(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	var expire context.CancelFunc
	e.svc.onIMAPContext = func(cancel context.CancelFunc) { expire = cancel }
	chunks := 0
	e.svc.afterChunk = func() {
		chunks++
		if chunks == 1 { // the paperless copies are done; the IMAP context ends here
			expire()
		}
	}
	k := e.kontorKey()
	res := e.apply([]ApplyItem{{UID: 3, UIDValidity: 1, CopyTo: []string{"paperless", k}, Disposition: DispArchive}})
	if res.State == RunRunning || res.State == "" || results(res)[3] != "not_applied/connection_lost" {
		t.Fatalf("state %q results %v", res.State, results(res))
	}
	var state, code string
	if err := e.db.QueryRow("SELECT state, error_code FROM triage_runs WHERE id = ?", res.RunID).Scan(&state, &code); err != nil || state == "running" || code != "timeout" {
		t.Fatalf("run row: state %q code %q, %v", state, code, err)
	}
	var copies string
	if err := e.db.QueryRow("SELECT copies FROM triage_items WHERE run_id = ?", res.RunID).Scan(&copies); err != nil || copies != "paperless" {
		t.Fatalf("copies = %q, %v", copies, err)
	}

	// The next apply knows the copy and does not repeat it.
	e.svc.onIMAPContext = nil
	e.svc.afterChunk = nil
	again := e.apply([]ApplyItem{{UID: 3, UIDValidity: 1, CopyTo: []string{"paperless", k}, Disposition: DispArchive}})
	if results(again)[3] != "applied" || len(e.srv.UIDs("Paperless")) != 1 || len(e.srv.UIDs("Kontor")) != 1 {
		t.Errorf("results %v paperless %d kontor %d", results(again), len(e.srv.UIDs("Paperless")), len(e.srv.UIDs("Kontor")))
	}
}

func TestApplyOfADeletedAccountIsNotFound(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	inner := e.svc.Reserve
	e.svc.Reserve = func(id string) (func(), bool) {
		// The account is deleted after the first look and before the reservation is held.
		e.db.Exec("DELETE FROM accounts WHERE id = ?", id)
		return inner(id)
	}
	_, err := e.svc.Apply(t.Context(), e.userID, e.acc.ID, e.mixedItems())
	if !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	for _, c := range e.srv.Calls() {
		t.Errorf("IMAP command after the account was deleted: %+v", c)
	}
}

func TestMovedMarkerSurvivesInTheLog(t *testing.T) {
	e := newEnv(t, nil, imapfake.WithoutMove())
	e.seedMixed()
	e.srv.DropOnCommand("UID EXPUNGE")
	res := e.apply(e.mixedItems())
	moved, err := e.svc.Runs.Moved(t.Context(), e.acc.ID, 1, []uint32{1, 2, 3, 4})
	if err != nil || !moved[1] || !moved[3] || moved[2] || moved[4] {
		t.Errorf("moved = %v, %v (run %s)", moved, err, res.RunID)
	}
}

func TestRefusedDispositionDestinationFailsOnlyItsMails(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{"move": nil, "uidplus": {imapfake.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil, opts...)
			e.seedMixed()
			e.srv.AddFolder("archive/2025", 7)
			e.srv.RefuseCopyTo("archive/2025")
			res := e.apply(e.mixedItems())
			want := map[uint32]string{1: "failed/move_failed", 2: "applied", 3: "failed/move_failed", 4: "applied"}
			if got := results(res); !mapsEqual(got, want) || res.State != RunPartial {
				t.Fatalf("results %v state %s", got, res.State)
			}
			if got := e.srv.UIDs("INBOX"); !slices.Equal(got, []uint32{1, 3, 4, 5}) {
				t.Errorf("inbox = %v: a refused move must leave the mail", got)
			}
			for _, uid := range []uint32{1, 3, 4} {
				if f := e.srv.Flags("INBOX", uid); len(f) != 0 {
					t.Errorf("uid %d flagged %v", uid, f)
				}
			}
			if len(e.srv.UIDs("archive/2025")) != 0 {
				t.Error("something reached the refused folder")
			}
			e.safe(1, 2, 3, 4)
		})
	}
}

func TestDroppedConnectionAtADispositionCopyChangesNothing(t *testing.T) {
	for name, opts := range map[string][]imapfake.Option{"move": nil, "uidplus": {imapfake.WithoutMove()}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil, opts...)
			e.seedMixed()
			verb := "UID MOVE"
			if name == "uidplus" {
				verb = "UID COPY"
			}
			chunks := 0
			e.svc.afterChunk = func() {
				chunks++
				if chunks == 2 { // both target copy chunks are done
					e.srv.DropOnCommand(verb)
				}
			}
			res := e.apply(e.mixedItems())
			want := map[uint32]string{1: "not_applied/connection_lost", 2: "not_applied/connection_lost", 3: "not_applied/connection_lost", 4: "applied"}
			if got := results(res); !mapsEqual(got, want) {
				t.Fatalf("results %v", got)
			}
			if !slices.Equal(e.srv.UIDs("INBOX"), []uint32{1, 2, 3, 4, 5}) {
				t.Errorf("inbox = %v", e.srv.UIDs("INBOX"))
			}
			for _, uid := range []uint32{1, 2, 3, 4} {
				if f := e.srv.Flags("INBOX", uid); len(f) != 0 {
					t.Errorf("uid %d flagged %v", uid, f)
				}
			}
			e.safe(1, 2, 3, 4)
		})
	}
}

func TestRepeatAfterADropDoesNotRepeatFinishedTargetCopies(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	chunks := 0
	e.svc.afterChunk = func() {
		chunks++
		if chunks == 1 { // paperless copies done, Kontor copy next
			e.srv.DropOnCommand("UID COPY")
		}
	}
	first := e.apply(e.mixedItems())
	if got := results(first)[3]; got != "not_applied/connection_lost" {
		t.Fatalf("first run: %v", results(first))
	}
	if n := len(e.srv.UIDs("Paperless")); n != 2 {
		t.Fatalf("paperless has %d after the first run, want 2", n)
	}
	e.svc.afterChunk = nil
	again := e.apply(e.mixedItems())
	if got := results(again); got[1] != "applied" || got[2] != "applied" || got[3] != "applied" || got[4] != "stale/already_applied" {
		t.Errorf("repeat results %v", got)
	}
	if n := len(e.srv.UIDs("Paperless")); n != 2 {
		t.Errorf("paperless has %d after the repeat, want 2 (no duplicate)", n)
	}
	if n := len(e.srv.UIDs("Kontor")); n != 1 {
		t.Errorf("kontor has %d, want 1", n)
	}
	e.safe(1, 2, 3, 4)
}

func TestDelimiterOf(t *testing.T) {
	for name, tc := range map[string]struct {
		folders []imapx.Folder
		want    string
	}{
		"flat namespace":       {[]imapx.Folder{{Name: "INBOX"}, {Name: "Sent"}}, ""},
		"none":                 {nil, ""},
		"inbox wins":           {[]imapx.Folder{{Name: "A", Delimiter: "/"}, {Name: "inbox", Delimiter: "."}}, "."},
		"first folder instead": {[]imapx.Folder{{Name: "INBOX"}, {Name: "A", Delimiter: "/"}}, "/"},
	} {
		if got := delimiterOf(tc.folders); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func (e *env) runCount() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow("SELECT count(*) FROM triage_runs").Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// A batch with nothing left to do changes nothing and must not be logged as
// a run (such repeats would push real runs out of the 100-run window).
func TestAnApplyWithNothingToDoLogsNoRun(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	first := e.apply(e.mixedItems())
	if first.RunID == "" || e.runCount() != 1 {
		t.Fatalf("first apply: run %q, runs %d", first.RunID, e.runCount())
	}
	before := len(e.srv.Calls())
	for range 3 {
		again := e.apply(e.mixedItems())
		if again.RunID != "" || again.State != RunSucceeded || again.Counts.Stale != 4 || len(again.Items) != 4 {
			t.Fatalf("repeat = %+v", again)
		}
	}
	if e.runCount() != 1 {
		t.Errorf("runs = %d, want 1", e.runCount())
	}
	var items int
	e.db.QueryRow("SELECT count(*) FROM triage_items").Scan(&items)
	if items != 4 {
		t.Errorf("item rows = %d, want 4", items)
	}
	for _, c := range e.srv.Calls()[before:] {
		switch c.Verb {
		case "LOGIN", "LIST", "SELECT", "UID FETCH":
		default:
			t.Errorf("write-like command for an empty batch: %+v", c)
		}
	}
	// A batch that only fails at the check (no Trash known, unknown target) is not logged either.
	e2 := newEnv(t, nil)
	e2.srv.Append("INBOX", rawMail("a@example.com", "x", mixedDate, "x"), testNow)
	res := e2.apply([]ApplyItem{{UID: 1, UIDValidity: 1, CopyTo: []string{}, Disposition: DispTrash}})
	if res.RunID != "" || res.State != RunFailed || results(res)[1] != "failed/trash_unknown" || e2.runCount() != 0 {
		t.Errorf("result %+v runs %d", res, e2.runCount())
	}
}

func (e *env) runErrorCode(runID string) string {
	e.t.Helper()
	var code string
	if err := e.db.QueryRow("SELECT error_code FROM triage_runs WHERE id = ?", runID).Scan(&code); err != nil {
		e.t.Fatal(err)
	}
	return code
}

func TestADroppedConnectionIsStoredAsConnectionLost(t *testing.T) {
	e := newEnv(t, nil)
	e.seedMixed()
	e.srv.DropOnCommand("UID COPY")
	res := e.apply(e.mixedItems())
	if got := e.runErrorCode(res.RunID); got != "connection_lost" {
		t.Errorf("run error code = %q", got)
	}
	list, err := e.svc.Runs.ListByAccount(t.Context(), e.userID, e.acc.ID, 10)
	if err != nil || len(list) != 1 || list[0].ErrorCode != "connection_lost" {
		t.Errorf("history = %+v, %v", list, err)
	}
	// A clean run has no code.
	clean := newEnv(t, nil)
	clean.seedMixed()
	if got := clean.runErrorCode(clean.apply(clean.mixedItems()).RunID); got != "" {
		t.Errorf("clean run error code = %q", got)
	}
}

// After a refused chunk the retry loops send one command per mail; once the
// IMAP context has ended they must stop, like the chunk boundary does.
func TestRetryLoopsStopWhenTheIMAPContextEnded(t *testing.T) {
	cases := map[string]struct {
		refuse  string
		items   func(e *env) []ApplyItem
		verb    string
		dest    string
		failure string
	}{
		"copy": {
			refuse: "Paperless", verb: "UID COPY", dest: "Paperless", failure: "failed/copy_failed",
			items: func(*env) []ApplyItem {
				return []ApplyItem{
					{UID: 1, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep},
					{UID: 2, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep},
					{UID: 3, UIDValidity: 1, CopyTo: []string{"paperless"}, Disposition: DispKeep},
				}
			},
		},
		"move": {
			refuse: "archive/2025", verb: "UID MOVE", dest: "archive/2025", failure: "failed/move_failed",
			items: func(*env) []ApplyItem {
				return []ApplyItem{
					{UID: 1, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive},
					{UID: 2, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive},
					{UID: 3, UIDValidity: 1, CopyTo: []string{}, Disposition: DispArchive},
				}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			for range 3 {
				e.srv.Append("INBOX", rawMail("a@example.com", "x", mixedDate, "x"), testNow)
			}
			e.srv.AddFolder(tc.refuse, 9)
			e.srv.RefuseCopyTo(tc.refuse)
			var expire context.CancelFunc
			e.svc.onIMAPContext = func(cancel context.CancelFunc) { expire = cancel }
			retries := 0
			e.svc.afterRetry = func() {
				retries++
				if retries == 1 {
					expire()
				}
			}
			res := e.apply(tc.items(e))
			got := results(res)
			if got[1] != tc.failure || got[2] != "not_applied/connection_lost" || got[3] != "not_applied/connection_lost" {
				t.Fatalf("results %v", got)
			}
			attempts := 0
			for _, c := range e.srv.Calls() {
				if c.Verb == tc.verb && c.Dest == tc.dest {
					attempts++
				}
			}
			if attempts != 2 { // the refused chunk and one single retry; nothing after the context ended
				t.Errorf("%s commands to %s = %d, want 2", tc.verb, tc.dest, attempts)
			}
			if code := e.runErrorCode(res.RunID); code != "timeout" {
				t.Errorf("run error code = %q", code)
			}
			if len(e.srv.UIDs("INBOX")) != 3 {
				t.Errorf("inbox = %v", e.srv.UIDs("INBOX"))
			}
		})
	}
}
