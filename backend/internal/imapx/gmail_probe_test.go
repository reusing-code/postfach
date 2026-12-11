//go:build gmailprobe

package imapx

// The Gmail probe runs triage's write operations (WriteSession.CopyTo and
// MoveTo) against a real Gmail account and prints which folders each probe
// mail ends up in. It is not part of CI; see docs/development.md. Use a
// throwaway account: the probe appends test mails to its INBOX.

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/reusing-code/postfach/backend/internal/imapfake"
)

const (
	colInbox = iota
	colCopy
	colArchive
	colAll
	colTrash
	numCols
)

var probeColumns = [numCols]string{"INBOX", "copy label", "archive label", "All Mail", "Trash"}

type presence [numCols]bool

type probeFolders [numCols]string

type probeScenario struct {
	name, about string
	run         func(p *prober, id string, uid uint32) error
	// gmail is the expected result on Gmail, plain on a plain IMAP server
	// (the fake, which checks the probe itself).
	gmail, plain presence
}

type prober struct {
	t      *testing.T
	w      *WriteSession
	f      probeFolders
	seed   func(raw []byte) error
	settle time.Duration
	// trace, when set, is the wire trace shown when a step fails or hangs.
	trace *wireTrace
}

// wireTrace keeps the last 64 KiB of the IMAP conversation. It records
// nothing before start, so the LOGIN with the password never enters it.
type wireTrace struct {
	mu  sync.Mutex
	on  bool
	buf []byte
}

func (w *wireTrace) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.on {
		w.buf = append(w.buf, b...)
		if over := len(w.buf) - 64<<10; over > 0 {
			w.buf = w.buf[over:]
		}
	}
	return len(b), nil
}

func (w *wireTrace) start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.on = true
}

func (w *wireTrace) tail(n int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf[max(0, len(w.buf)-n):])
}

const stepTimeout = 60 * time.Second

// step runs fn, logging its name. With a trace, a step that takes longer
// than stepTimeout gets the trace logged and the connection closed, so the
// probe fails instead of hanging.
func (p *prober) step(name string, fn func() error) error {
	p.t.Logf("  %s", name)
	if p.trace == nil {
		return fn()
	}
	timer := time.AfterFunc(stepTimeout, func() {
		p.t.Logf("step %q hangs after %s; closing the connection. Wire trace (last 8 KiB):\n%s", name, stepTimeout, p.trace.tail(8<<10))
		p.w.client.Close()
	})
	defer timer.Stop()
	return fn()
}

func (p *prober) fatalf(format string, args ...any) {
	p.t.Helper()
	if p.trace != nil {
		p.t.Logf("wire trace (last 8 KiB):\n%s", p.trace.tail(8<<10))
	}
	p.t.Fatalf(format, args...)
}

func (p *prober) copyTo(uid uint32) error {
	_, err := p.w.CopyTo([]uint32{uid}, p.f[colCopy])
	return err
}
func (p *prober) moveTo(uid uint32, col int) error { return p.w.MoveTo([]uint32{uid}, p.f[col]) }

// inCopyLabel selects the copy label read-write and returns the probe
// mail's UIDs there, as a consumer (paperless, Kontor) would see them.
func (p *prober) inCopyLabel(id string) ([]uint32, error) {
	if _, err := p.w.Select(p.f[colCopy]); err != nil {
		return nil, err
	}
	uids, err := p.find(id)
	if err == nil && len(uids) == 0 {
		err = errors.New("probe mail not found in the copy label")
	}
	return uids, err
}

var probeScenarios = []probeScenario{
	{
		name: "S1", about: "copy to label (A2)",
		run:   func(p *prober, _ string, uid uint32) error { return p.copyTo(uid) },
		gmail: presence{colInbox: true, colCopy: true, colAll: true},
		plain: presence{colInbox: true, colCopy: true},
	},
	{
		name: "S2", about: "copy, then move to archive (A3)",
		run: func(p *prober, _ string, uid uint32) error {
			if err := p.copyTo(uid); err != nil {
				return err
			}
			return p.moveTo(uid, colArchive)
		},
		gmail: presence{colCopy: true, colArchive: true, colAll: true},
		plain: presence{colCopy: true, colArchive: true},
	},
	{
		name: "S3", about: "copy, then move to Trash (A4, A5)",
		run: func(p *prober, _ string, uid uint32) error {
			if err := p.copyTo(uid); err != nil {
				return err
			}
			return p.moveTo(uid, colTrash)
		},
		gmail: presence{colTrash: true},
		plain: presence{colCopy: true, colTrash: true},
	},
	{
		name: "S4", about: "move to Trash (A5)",
		run:   func(p *prober, _ string, uid uint32) error { return p.moveTo(uid, colTrash) },
		gmail: presence{colTrash: true},
		plain: presence{colTrash: true},
	},
	{
		name: "S5", about: "move to All Mail (A6)",
		run:   func(p *prober, _ string, uid uint32) error { return p.moveTo(uid, colAll) },
		gmail: presence{colAll: true},
		plain: presence{colAll: true},
	},
	{
		name: "S6", about: "copy, archive, consumer flags \\Deleted + UID EXPUNGE in the label (A7)",
		run: func(p *prober, id string, uid uint32) error {
			if err := p.copyTo(uid); err != nil {
				return err
			}
			if err := p.moveTo(uid, colArchive); err != nil {
				return err
			}
			uids, err := p.inCopyLabel(id)
			if err != nil {
				return err
			}
			set := uidSet(uids)
			store := &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}
			if err := p.w.client.Store(set, store, nil).Close(); err != nil {
				return err
			}
			return p.w.client.UIDExpunge(set).Close()
		},
		gmail: presence{colArchive: true, colAll: true},
		plain: presence{colArchive: true},
	},
	{
		name: "S7", about: "copy, archive, consumer moves the mail from the label to Trash (A7)",
		run: func(p *prober, id string, uid uint32) error {
			if err := p.copyTo(uid); err != nil {
				return err
			}
			if err := p.moveTo(uid, colArchive); err != nil {
				return err
			}
			uids, err := p.inCopyLabel(id)
			if err != nil {
				return err
			}
			return p.w.MoveTo(uids, p.f[colTrash])
		},
		gmail: presence{colTrash: true},
		plain: presence{colArchive: true, colTrash: true},
	},
}

func probeMessage(id, scenario string, now time.Time) []byte {
	return []byte(strings.Join([]string{
		"From: Postfach probe <probe@postfach.invalid>",
		"To: probe@postfach.invalid",
		"Subject: Postfach Gmail probe " + scenario,
		"Date: " + now.Format(time.RFC1123Z),
		"Message-ID: <" + id + ">",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Test mail of the Postfach Gmail probe, scenario " + scenario + ". Safe to delete.",
		"",
	}, "\r\n"))
}

// find returns the UIDs of the probe mail in the selected folder: UID
// SEARCH by Message-ID, confirmed by fetching the header (so a server that
// ignores the criterion, like the fake, still gives exact answers).
func (p *prober) find(id string) ([]uint32, error) {
	criteria := &imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: id}}}
	data, err := p.w.client.UIDSearch(criteria, nil).Wait()
	if err != nil {
		return nil, err
	}
	candidates := data.AllUIDs()
	if len(candidates) == 0 {
		return nil, nil
	}
	section := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: []string{"Message-ID"}, Peek: true}
	msgs, err := p.w.client.Fetch(imap.UIDSetNum(candidates...), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return nil, err
	}
	var out []uint32
	for _, m := range msgs {
		if strings.Contains(string(m.FindBodySection(section)), "<"+id+">") {
			out = append(out, uint32(m.UID))
		}
	}
	return out, nil
}

// inboxUID waits up to 15 s for the appended mail to show up in the INBOX
// and selects the INBOX read-write.
func (p *prober) inboxUID(id string) (uint32, error) {
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := p.w.Select(p.f[colInbox]); err != nil {
			return 0, err
		}
		uids, err := p.find(id)
		if err != nil {
			return 0, err
		}
		if len(uids) == 1 {
			return uids[0], nil
		}
		if len(uids) > 1 || time.Now().After(deadline) {
			return 0, fmt.Errorf("%d copies of the probe mail in the INBOX", len(uids))
		}
		time.Sleep(time.Second)
	}
}

func (p *prober) where(id string) (presence, error) {
	var got presence
	for col, name := range p.f {
		if _, err := p.w.Examine(name); err != nil {
			return got, err
		}
		uids, err := p.find(id)
		if err != nil {
			return got, err
		}
		got[col] = len(uids) > 0
	}
	return got, nil
}

// errText is the whole error chain. imapx errors hide the server text on
// purpose; the probe shows it, since only its runner sees the output.
func errText(err error) string {
	var parts []string
	for e := err; e != nil; e = errors.Unwrap(e) {
		parts = append(parts, e.Error())
	}
	return strings.Join(parts, ": ")
}

type probeResult struct {
	scenario probeScenario
	opErr    error
	got      presence
}

// run runs every scenario and returns the observed presence. It
// stops the test only when the connection fails.
func (p *prober) run(runID string) []probeResult {
	t := p.t
	results := make([]probeResult, 0, len(probeScenarios))
	for _, sc := range probeScenarios {
		id := fmt.Sprintf("postfach-probe-%s-%s@postfach.invalid", runID, strings.ToLower(sc.name))
		t.Logf("%s: %s", sc.name, sc.about)
		if err := p.step("append to INBOX", func() error { return p.seed(probeMessage(id, sc.name, time.Now())) }); err != nil {
			p.fatalf("%s: appending the probe mail: %s", sc.name, errText(err))
		}
		var uid uint32
		err := p.step("find in INBOX", func() (err error) {
			uid, err = p.inboxUID(id)
			return err
		})
		if err != nil {
			p.fatalf("%s: finding the probe mail in the INBOX: %s", sc.name, errText(err))
		}
		opErr := p.step("operations", func() error { return sc.run(p, id, uid) })
		if opErr != nil && IsConnError(opErr) {
			p.fatalf("%s: connection lost: %s", sc.name, errText(opErr))
		}
		time.Sleep(p.settle)
		var got presence
		err = p.step("check folders", func() (err error) {
			got, err = p.where(id)
			return err
		})
		if err != nil {
			p.fatalf("%s: checking the folders: %s", sc.name, errText(err))
		}
		results = append(results, probeResult{scenario: sc, opErr: opErr, got: got})
	}
	return results
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func probeTable(results []probeResult, want func(probeScenario) presence) (string, int) {
	var b strings.Builder
	mismatches := 0
	fmt.Fprintf(&b, "%-4s | %-13s | %-13s | %-13s | %-13s | %-13s | %s\n", "", probeColumns[0], probeColumns[1], probeColumns[2], probeColumns[3], probeColumns[4], "scenario")
	for _, r := range results {
		fmt.Fprintf(&b, "%-4s", r.scenario.name)
		exp := want(r.scenario)
		for col := range numCols {
			cell := yesNo(r.got[col])
			if r.got[col] != exp[col] {
				cell += " (want " + yesNo(exp[col]) + ")"
				mismatches++
			}
			fmt.Fprintf(&b, " | %-13s", cell)
		}
		fmt.Fprintf(&b, " | %s\n", r.scenario.about)
		if r.opErr != nil {
			fmt.Fprintf(&b, "     operation failed: %s\n", errText(r.opErr))
		}
	}
	return b.String(), mismatches
}

// probeList logs a raw LIST with opts: every folder with its attributes.
func probeList(t *testing.T, w *WriteSession, label string, opts *imap.ListOptions) []*imap.ListData {
	t.Helper()
	list, err := w.client.List("", "*", opts).Collect()
	if err != nil {
		t.Logf("LIST %s failed: %s", label, errText(err))
		return nil
	}
	var b strings.Builder
	for _, d := range list {
		fmt.Fprintf(&b, "  %q %v\n", d.Mailbox, d.Attrs)
	}
	t.Logf("LIST %s (%d folders):\n%s", label, len(list), b.String())
	return list
}

// setupProbe finds All Mail and Trash by special use (through Folders, as
// triage does; else through LIST RETURN (SPECIAL-USE), reported as a
// miss of Folders) and creates the probe labels below root; it returns the
// folders and the labels it created.
func setupProbe(t *testing.T, w *WriteSession, root string) (probeFolders, []string) {
	t.Helper()
	folders, err := w.Folders()
	if err != nil {
		t.Fatalf("listing folders: %s", errText(err))
	}
	var f probeFolders
	f[colInbox] = "INBOX"
	delim := "/"
	for _, fo := range folders {
		if strings.EqualFold(fo.Name, "INBOX") && fo.Delimiter != "" {
			delim = fo.Delimiter
		}
		for _, use := range fo.SpecialUse {
			switch use {
			case "all":
				f[colAll] = fo.Name
			case "trash":
				f[colTrash] = fo.Name
			}
		}
	}
	if f[colAll] == "" || f[colTrash] == "" {
		t.Logf("Folders() reports no \\All or \\Trash folder (all %q, trash %q); trying LIST RETURN (SPECIAL-USE)", f[colAll], f[colTrash])
		for _, d := range probeList(t, w, "RETURN (SPECIAL-USE)", &imap.ListOptions{ReturnSpecialUse: true}) {
			fo := toFolder(d)
			if f[colAll] == "" && slices.Contains(fo.SpecialUse, "all") {
				f[colAll] = fo.Name
			}
			if f[colTrash] == "" && slices.Contains(fo.SpecialUse, "trash") {
				f[colTrash] = fo.Name
			}
		}
	}
	if f[colAll] == "" || f[colTrash] == "" {
		t.Fatalf("no folder with the \\All or \\Trash special use (all %q, trash %q)", f[colAll], f[colTrash])
	}
	f[colCopy] = root + delim + "paperless"
	f[colArchive] = root + delim + "archive" + delim + "2026"
	created := []string{root, f[colCopy], root + delim + "archive", f[colArchive]}
	for _, name := range created {
		if err := w.Create(name); err != nil {
			t.Fatalf("creating %q: %s", name, errText(err))
		}
	}
	return f, created
}

// cleanupProbe deletes the probe labels, deepest first. The probe mails stay
// (in Trash, All Mail or the INBOX).
func cleanupProbe(t *testing.T, w *WriteSession, created []string) {
	t.Helper()
	if _, err := w.Select("INBOX"); err != nil {
		t.Logf("cleanup: selecting INBOX: %s", errText(err))
	}
	for i := len(created) - 1; i >= 0; i-- {
		name := created[i]
		if err := w.client.Delete(name).Wait(); err != nil {
			t.Logf("cleanup: deleting %q failed (remove it by hand): %s", name, errText(err))
		}
	}
}

// connectGmail logs in like Dialer.Connect with implicit TLS, but with a
// wire trace that starts after the LOGIN.
func connectGmail(t *testing.T, user, password string, trace *wireTrace) *WriteSession {
	t.Helper()
	const host = "imap.gmail.com"
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", host+":993", &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	client := imapclient.New(conn, &imapclient.Options{DebugWriter: trace})
	if err := client.WaitGreeting(); err != nil {
		client.Close()
		t.Fatalf("greeting: %v", err)
	}
	if err := client.Login(user, password).Wait(); err != nil {
		client.Close()
		t.Fatalf("login refused (check the app password)")
	}
	trace.start()
	return &WriteSession{Session: &Session{client: client}}
}

// TestGmailProbe runs against Gmail with POSTFACH_GMAIL_USER and
// POSTFACH_GMAIL_PASSWORD (an app password) and prints the table. It fails
// only when the connection or the probe's own setup fails; mismatches
// against the expected Gmail behaviour are part of the output.
func TestGmailProbe(t *testing.T) {
	user, password := os.Getenv("POSTFACH_GMAIL_USER"), os.Getenv("POSTFACH_GMAIL_PASSWORD")
	if user == "" || password == "" {
		t.Skip("set POSTFACH_GMAIL_USER and POSTFACH_GMAIL_PASSWORD to run the Gmail probe")
	}
	trace := &wireTrace{}
	w := connectGmail(t, user, password, trace)
	defer w.Close()

	caps := w.client.Caps()
	t.Logf("capabilities: MOVE=%t UIDPLUS=%t X-GM-EXT-1=%t", caps.Has(imap.CapMove), caps.Has(imap.CapUIDPlus), caps.Has(imap.Cap("X-GM-EXT-1")))
	var all []string
	for c := range caps {
		all = append(all, string(c))
	}
	slices.Sort(all)
	t.Logf("all capabilities: %s", strings.Join(all, " "))
	probeList(t, w, "plain", nil)
	probeList(t, w, "RETURN (STATUS (MESSAGES)) as Folders() sends it", &imap.ListOptions{ReturnStatus: &imap.StatusOptions{NumMessages: true}})

	runID := time.Now().UTC().Format("20060102-150405")
	root := "postfach-probe-" + runID
	f, created := setupProbe(t, w, root)
	defer cleanupProbe(t, w, created)
	t.Logf("folders: all=%q trash=%q copy=%q archive=%q", f[colAll], f[colTrash], f[colCopy], f[colArchive])

	p := &prober{t: t, w: w, f: f, settle: 3 * time.Second, trace: trace, seed: func(raw []byte) error {
		cmd := w.client.Append(f[colInbox], int64(len(raw)), nil)
		if _, err := cmd.Write(raw); err != nil {
			cmd.Close()
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		_, err := cmd.Wait()
		return err
	}}
	table, mismatches := probeTable(p.run(runID), func(s probeScenario) presence { return s.gmail })
	t.Logf("results (%d cells differ from the expected Gmail behaviour):\n%s", mismatches, table)
}

// TestGmailProbeFake runs the probe against the fake server with plain IMAP
// semantics, so a run against Gmail does not fail on a bug of the probe.
func TestGmailProbeFake(t *testing.T) {
	srv := imapfake.New(t)
	srv.AddFolder("[Gmail]", 2)
	srv.AddFolder("[Gmail]/All Mail", 3, imap.MailboxAttrAll)
	srv.AddFolder("[Gmail]/Trash", 4, imap.MailboxAttrTrash)
	w := connectWrite(t, srv)

	root := "postfach-probe-test"
	f, created := setupProbe(t, w, root)
	p := &prober{t: t, w: w, f: f, seed: func(raw []byte) error {
		srv.Append("INBOX", raw, time.Now())
		return nil
	}}
	results := p.run("test")
	table, mismatches := probeTable(results, func(s probeScenario) presence { return s.plain })
	for _, r := range results {
		if r.opErr != nil {
			t.Errorf("%s: %s", r.scenario.name, errText(r.opErr))
		}
	}
	if mismatches != 0 {
		t.Errorf("%d cells differ from plain IMAP:\n%s", mismatches, table)
	} else {
		t.Logf("results:\n%s", table)
	}
	cleanupProbe(t, w, created)
}
