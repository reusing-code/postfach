package triage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/mailparse"
)

// CopyGuard tells which targets were already copied for a mail, so a
// repeated proposal does not offer the same copy again.
type CopyGuard interface {
	Copied(ctx context.Context, accountID string, uidValidity uint32, uids []uint32) (map[uint32]map[string]bool, error)
}

type noGuard struct{}

func (noGuard) Copied(context.Context, string, uint32, []uint32) (map[uint32]map[string]bool, error) {
	return nil, nil
}

type Service struct {
	Accounts *accounts.Store
	Dialer   imapx.Dialer
	LLM      llm.Extractor
	// Reserve is backup.Manager.Reserve: the mailbox is exclusive for the
	// duration of a propose.
	Reserve func(accountID string) (release func(), ok bool)
	Guard   CopyGuard
	// Runs is the log of applied triage; Metrics may be nil.
	Runs    *RunStore
	Rules   *RuleStore
	Metrics *Metrics
	Logger  *slog.Logger
	Now     func() time.Time

	mu  sync.Mutex
	ctx context.Context
	wg  *sync.WaitGroup
	// onIMAPContext receives the cancel function of an apply's IMAP context,
	// so tests can end it at a known point instead of waiting for the timeout.
	onIMAPContext func(context.CancelFunc)
	// afterRetry is called after each single-UID retry of a refused chunk (tests).
	afterRetry func()
	// afterChunk is called after every chunk of an apply (tests).
	afterChunk func()

	// archiveFolder is accounts.ArchiveFolder; tests replace it.
	archiveFolder func(pattern string, year int, delimiter string) (string, error)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) llmEnabled() bool { return s.LLM != nil && s.LLM.Enabled() }

func (s *Service) guard() CopyGuard {
	if s.Guard != nil {
		return s.Guard
	}
	return noGuard{}
}

func (s *Service) archiveName(pattern string, year int, delimiter string) (string, error) {
	if s.archiveFolder != nil {
		return s.archiveFolder(pattern, year, delimiter)
	}
	return accounts.ArchiveFolder(pattern, year, delimiter)
}

// loadAccount returns the IMAP account and its connection, or the error the
// handler maps.
func (s *Service) loadAccount(ctx context.Context, userID, accountID string) (accounts.Account, imapx.ConnParams, error) {
	acc, err := s.Accounts.Get(ctx, userID, accountID)
	if err != nil {
		return accounts.Account{}, imapx.ConnParams{}, err
	}
	if acc.Kind != accounts.KindIMAP {
		return accounts.Account{}, imapx.ConnParams{}, accounts.ErrNotIMAP
	}
	if !acc.Enabled {
		return accounts.Account{}, imapx.ConnParams{}, ErrAccountDisabled
	}
	params, err := s.Accounts.Credentials(ctx, userID, accountID)
	return acc, params, err
}

// inbox is what the read-only phase collects. It lives only in the request.
type inbox struct {
	folders  []imapx.Folder
	caps     imapx.Caps
	validity uint32
	msgs     []imapx.InboxMessage
	// ruled are the mails a rule matched; rest the others, the only ones
	// whose excerpts are read and that go to the LLM.
	ruled    map[uint32]Rule
	rest     []imapx.InboxMessage
	excerpts map[uint32]string
	hasMore  bool
	nextUID  uint32
}

// readInbox connects read-only, reads the folders and the next mails of the
// inbox, matches them against the rules and closes the connection before
// the caller talks to the LLM. Excerpts are read only for unmatched mails.
func (s *Service) readInbox(ctx context.Context, params imapx.ConnParams, afterUID uint32, rules []Rule, excerpts bool) (inbox, error) {
	in := inbox{ruled: map[uint32]Rule{}}
	sess, err := s.Dialer.Connect(ctx, params)
	if err != nil {
		return in, err
	}
	defer sess.Close()
	if in.folders, err = sess.Folders(); err != nil {
		return in, err
	}
	in.caps = sess.Caps()
	st, err := sess.Examine("INBOX")
	if err != nil {
		return in, err
	}
	in.validity = st.UIDValidity
	uids, err := sess.UIDsAbove(afterUID)
	if err != nil {
		return in, err
	}
	if len(uids) > MaxProposalMails {
		uids = uids[:MaxProposalMails]
		in.hasMore = true
		in.nextUID = uids[len(uids)-1]
	}
	all, err := sess.InboxMeta(uids)
	if err != nil {
		return in, err
	}
	for _, m := range all {
		if m.Deleted {
			continue
		}
		in.msgs = append(in.msgs, m)
		if r, ok := matchRule(rules, m.From.Address, m.Subject); ok {
			in.ruled[m.UID] = r
		} else {
			in.rest = append(in.rest, m)
		}
	}
	if !excerpts {
		return in, nil
	}
	raw, err := sess.FetchExcerpts(in.rest, textExcerptBytes, htmlExcerptBytes)
	if err != nil {
		return in, err
	}
	in.excerpts = make(map[uint32]string, len(in.rest))
	for _, m := range in.rest {
		if b, ok := raw[m.UID]; ok {
			in.excerpts[m.UID] = mailparse.Excerpt(b, m.Text.Encoding, m.Text.Charset, m.Text.HTML, ExcerptRunes)
		}
	}
	return in, nil
}

// Propose reads the next mails of the inbox, applies the mailbox's rules and
// asks the LLM, when one is configured, for an action for every mail no rule
// matched; without an LLM those are keep/no_rule. It changes
// nothing on the server; it stores only the hit counts of the rules.
func (s *Service) Propose(ctx context.Context, userID, accountID string, afterUID uint32) (Proposal, error) {
	start := time.Now()
	acc, params, err := s.loadAccount(ctx, userID, accountID)
	if err != nil {
		return Proposal{}, err
	}
	release, ok := s.Reserve(accountID)
	if !ok {
		return Proposal{}, ErrBusy
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, ProposeTimeout)
	defer cancel()

	var rules []Rule
	if s.Rules != nil {
		if rules, err = s.Rules.Enabled(ctx, userID, accountID); err != nil {
			s.Logger.Error("reading the triage rules failed", "user_id", userID, "account_id", accountID, "error", err)
			return Proposal{}, err
		}
	}
	useLLM := s.llmEnabled()
	in, err := s.readInbox(ctx, params, afterUID, rules, useLLM)
	if err != nil {
		s.Logger.Info("triage read failed", "user_id", userID, "account_id", accountID, "code", imapx.Code(err))
		return Proposal{}, err
	}

	cfg := *acc.Triage
	targets := cfg.Targets()
	delimiter := delimiterOf(in.folders)
	trash := resolveTrash(cfg.TrashFolder, in.folders)
	p := Proposal{
		UIDValidity:  in.validity,
		CanApply:     in.caps.Move || in.caps.UIDPlus,
		Gmail:        in.caps.Gmail,
		Targets:      make([]TargetInfo, len(targets)),
		Items:        []Item{},
		Destinations: []Destination{},
		HasMore:      in.hasMore,
		NextAfterUID: in.nextUID,
	}
	for i, t := range targets {
		p.Targets[i] = TargetInfo{Key: t.Key, Label: t.Label, Folder: t.Folder}
	}
	if trash != "" {
		p.TrashFolder = &trash
		p.TrashInBackup = imapx.Covers(acc.Folders, trash, delimiter)
	}

	o := offer{dispositions: []string{DispKeep}}
	for _, t := range targets {
		o.keys = append(o.keys, t.Key)
	}
	if _, err := s.archiveName(cfg.ArchivePattern, 2000, delimiter); err == nil {
		o.dispositions = append(o.dispositions, DispArchive)
	}
	if trash != "" {
		o.dispositions = append(o.dispositions, DispTrash)
	}

	run := classification{decisions: map[uint32]decision{}}
	if useLLM {
		run = s.classify(ctx, in, targets, o)
	} else {
		for _, m := range in.rest {
			run.decisions[m.UID] = decision{disposition: DispKeep, reason: ReasonNoRule, source: SourceNone}
		}
	}
	hits := map[string]int{}
	for uid, r := range in.ruled {
		run.decisions[uid] = ruleDecision(r, o)
		hits[r.ID]++
	}
	copied, err := s.guard().Copied(ctx, accountID, in.validity, uidsOf(in.msgs))
	if err != nil {
		s.Logger.Error("reading the triage run log failed", "user_id", userID, "account_id", accountID, "error", err)
		return Proposal{}, err
	}
	p.LLMError = run.llmError

	archives := map[string]bool{}
	for _, m := range in.msgs {
		item := s.buildItem(m, run.decisions[m.UID], copied[m.UID], cfg, delimiter, in.caps.Gmail)
		if item.ArchiveFolder != "" {
			archives[item.ArchiveFolder] = true
		}
		p.Items = append(p.Items, item)
	}
	p.Destinations = destinations(in.folders, targets, trash, archives)
	if s.Rules != nil {
		if err := s.Rules.RecordHits(ctx, accountID, hits, s.now()); err != nil {
			s.Logger.Error("recording triage rule hits failed", "user_id", userID, "account_id", accountID, "error", err)
		}
	}

	s.Logger.Info("triage proposed", "user_id", userID, "account_id", accountID, "mails", len(p.Items),
		"rule_matched", len(in.ruled), "batches", run.batches, "llm_calls", run.calls, "llm_error", run.llmError, "duration", time.Since(start).String())
	return p, nil
}

func uidsOf(msgs []imapx.InboxMessage) []uint32 {
	out := make([]uint32, len(msgs))
	for i, m := range msgs {
		out[i] = m.UID
	}
	return out
}

// decision is the validated outcome for one mail.
type decision struct {
	copyTo      []string
	disposition string
	reason      string
	source      string
	ruleID      string
}

// ruleDecision turns a matched rule into a decision within the offer: keys
// of targets removed since are dropped, and trash without a known Trash
// folder becomes keep.
func ruleDecision(r Rule, o offer) decision {
	d := decision{copyTo: []string{}, disposition: r.Disposition, reason: ReasonRule, source: SourceRule, ruleID: r.ID}
	for _, k := range r.CopyTo {
		if slices.Contains(o.keys, k) {
			d.copyTo = append(d.copyTo, k)
		}
	}
	if d.disposition == DispTrash && !slices.Contains(o.dispositions, DispTrash) {
		d.disposition, d.reason = DispKeep, ReasonTrashUnavailable
	}
	return d
}

type classification struct {
	decisions map[uint32]decision
	llmError  string
	batches   int
	calls     int
}

// classify sends the mails no rule matched in batches and returns a decision
// for every one.
// Mails the model did not answer usably after maxAttempts get keep with
// llm_unusable; after a transport failure the rest gets keep with
// llm_failed and no more calls are made.
func (s *Service) classify(ctx context.Context, in inbox, targets []accounts.Target, o offer) classification {
	res := classification{decisions: map[uint32]decision{}}
	tin := make([]targetInput, len(targets))
	for i, t := range targets {
		tin[i] = targetInput{Key: t.Key, Label: t.Label}
	}
	keepAll := func(msgs []imapx.InboxMessage, reason string) {
		for _, m := range msgs {
			res.decisions[m.UID] = decision{disposition: DispKeep, reason: reason, source: SourceLLM}
		}
	}
	for batch := range slices.Chunk(in.rest, BatchSize) {
		res.batches++
		if res.llmError != "" {
			keepAll(batch, ReasonLLMFailed)
			continue
		}
		pending := batch
		for attempt := 0; attempt < maxAttempts && len(pending) > 0 && res.llmError == ""; attempt++ {
			res.calls++
			accepted, err := s.askBatch(ctx, pending, in.excerpts, tin, o)
			if err != nil {
				res.llmError = llmErrorCode(err)
				break
			}
			var next []imapx.InboxMessage
			for i, m := range pending {
				if it, ok := accepted[i+1]; ok {
					res.decisions[m.UID] = decision{copyTo: it.CopyTo, disposition: it.Disposition, reason: it.Reason, source: SourceLLM}
				} else {
					next = append(next, m)
				}
			}
			pending = next
		}
		if res.llmError != "" {
			keepAll(pending, ReasonLLMFailed)
		} else {
			keepAll(pending, ReasonLLMUnusable)
		}
	}
	return res
}

// askBatch asks for one batch; ids are 1..len(batch). It returns the usable
// items by id, or an error for a failed call. Output the model got wrong
// (unusable, refused, truncated) is not an error: those mails are simply
// not in the result.
func (s *Service) askBatch(ctx context.Context, batch []imapx.InboxMessage, excerpts map[uint32]string, targets []targetInput, o offer) (map[int]llmItem, error) {
	mails := make([]mailInput, len(batch))
	for i, m := range batch {
		mails[i] = mailInput{
			ID:          i + 1,
			From:        addressInput{Name: m.From.Name, Address: m.From.Address},
			Subject:     m.Subject,
			Date:        archive.SortDate(m.Date, m.InternalDate, s.now()).UTC().Format("2006-01-02"),
			Attachments: inputAttachments(m.Attachments),
			Excerpt:     excerpts[m.UID],
		}
	}
	body, err := buildInput(mails, targets, o)
	if err != nil {
		return nil, err
	}
	raw, err := s.LLM.Extract(ctx, llm.Request{
		Operation: "triage.propose",
		System:    System,
		Input:     body,
		Schema:    schemaFor(o, len(batch)),
		Validate: func(raw json.RawMessage) error {
			_, err := decodeAnswer(raw)
			return err
		},
	})
	switch {
	case errors.Is(err, llm.ErrInvalidOutput), errors.Is(err, llm.ErrRefused), errors.Is(err, llm.ErrTruncated):
		return nil, nil
	case err != nil:
		return nil, err
	}
	answer, err := decodeAnswer(raw)
	if err != nil {
		return nil, nil
	}
	accepted, _ := validateAnswer(answer, len(batch), o)
	return accepted, nil
}

func llmErrorCode(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return LLMTimeout
	}
	return LLMFailed
}

// buildItem turns a decision into the proposal item. Targets already copied
// in an earlier run are not offered again; an archive disposition whose
// folder cannot be resolved falls back to keep. On Gmail, trash of a mail
// with copies (now or from an earlier run) becomes archive, else keep.
func (s *Service) buildItem(m imapx.InboxMessage, d decision, done map[string]bool, cfg accounts.TriageConfig, delimiter string, gmail bool) Item {
	if d.disposition == "" {
		d = decision{disposition: DispKeep, reason: ReasonLLMFailed, source: SourceLLM}
	}
	date := archive.SortDate(m.Date, m.InternalDate, s.now()).UTC()
	item := Item{
		UID:            m.UID,
		From:           mailparse.Address{Name: m.From.Name, Address: m.From.Address},
		Subject:        m.Subject,
		Date:           date,
		HasAttachments: len(m.Attachments) > 0,
		Attachments:    m.Attachments,
		CopyTo:         []string{},
		CopiedBefore:   len(done) > 0,
		Disposition:    d.disposition,
		Reason:         d.reason,
		Source:         d.source,
		RuleID:         d.ruleID,
	}
	if item.Attachments == nil {
		item.Attachments = []imapx.AttachmentInfo{}
	}
	for _, t := range cfg.Targets() {
		if slices.Contains(d.copyTo, t.Key) && !done[t.Key] {
			item.CopyTo = append(item.CopyTo, t.Key)
		}
	}
	// The folder is resolved for every mail, so the user can switch a kept
	// mail to archive and see where it would go.
	folder, err := s.archiveName(cfg.ArchivePattern, date.Year(), delimiter)
	switch {
	case err == nil:
		item.ArchiveFolder = folder
	case item.Disposition == DispArchive:
		item.Disposition, item.Reason = DispKeep, ReasonArchiveUnavailable
	}
	if gmail && item.Disposition == DispTrash && (len(item.CopyTo) > 0 || len(done) > 0) {
		item.Disposition, item.Reason = DispKeep, ReasonGmailCopyTrash
		if item.ArchiveFolder != "" {
			item.Disposition = DispArchive
		}
	}
	return item
}

func destinations(folders []imapx.Folder, targets []accounts.Target, trash string, archives map[string]bool) []Destination {
	existing := folderSet(folders)
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, t := range targets {
		add(t.Folder)
	}
	add(trash)
	archiveNames := make([]string, 0, len(archives))
	for a := range archives {
		archiveNames = append(archiveNames, a)
	}
	slices.Sort(archiveNames)
	for _, a := range archiveNames {
		add(a)
	}
	out := make([]Destination, len(names))
	for i, n := range names {
		out[i] = Destination{Folder: n, Exists: existing[n]}
	}
	return out
}
