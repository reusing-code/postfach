package imapfake

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-message/textproto"
)

type session struct {
	srv         *Server
	conn        *imapserver.Conn
	selected    string
	readOnly    bool
	pendingDrop bool
}

var _ imapserver.SessionMove = (*session)(nil)

func refuse() error {
	return &imap.Error{Type: imap.StatusResponseTypeNo, Text: ServerText + ": refused"}
}

func (s *session) Close() error { return nil }

// rec records a command and, when DropOnCommand armed it, closes the
// connection instead of letting the command run.
func (s *session) rec(c Call) error {
	if c.Folder == "" {
		c.Folder = s.selected
	}
	if s.srv.recordCall(c) {
		s.conn.NetConn().Close()
		return errors.New("imapfake: connection dropped")
	}
	return nil
}

func readOnlyError() error {
	return &imap.Error{Type: imap.StatusResponseTypeNo, Code: "READ-ONLY", Text: ServerText + ": mailbox is read-only"}
}

// uidList expands the literal UIDs of a UID set ("*" resolves to maxUID).
func uidList(numSet imap.NumSet, maxUID uint32) []uint32 {
	set, ok := numSet.(imap.UIDSet)
	if !ok {
		return nil
	}
	var out []uint32
	for _, r := range staticUIDSet(set, maxUID) {
		for u := uint32(r.Start); u <= uint32(r.Stop) && len(out) < 1<<16; u++ {
			out = append(out, u)
		}
	}
	return out
}

func (s *session) Login(username, password string) error {
	s.srv.record("LOGIN")
	if username != s.srv.user || password != s.srv.password {
		return &imap.Error{
			Type: imap.StatusResponseTypeNo,
			Code: imap.ResponseCodeAuthenticationFailed,
			Text: ServerText + ": bad credentials for " + username,
		}
	}
	return nil
}

func (s *session) Select(name string, options *imap.SelectOptions) (*imap.SelectData, error) {
	verb := "SELECT"
	if options != nil && options.ReadOnly {
		verb = "EXAMINE"
	}
	s.srv.recordCall(Call{Verb: verb, Folder: name})
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[name]
	if !ok || hasAttr(f.attrs, imap.MailboxAttrNoSelect) {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: ServerText + ": no such folder"}
	}
	s.selected = name
	s.readOnly = options != nil && options.ReadOnly
	return &imap.SelectData{
		Flags:          []imap.Flag{imap.FlagSeen, imap.FlagAnswered, imap.FlagFlagged, imap.FlagDeleted, imap.FlagDraft},
		PermanentFlags: []imap.Flag{imap.FlagSeen, imap.FlagAnswered, imap.FlagFlagged, imap.FlagDeleted, imap.FlagDraft},
		NumMessages:    uint32(len(f.messages)),
		UIDNext:        f.uidNext,
		UIDValidity:    f.uidValidity,
		ReadOnly:       options != nil && options.ReadOnly,
	}, nil
}

func (s *session) Unselect() error {
	s.selected = ""
	s.readOnly = false
	return nil
}

func (s *session) List(w *imapserver.ListWriter, ref string, patterns []string, options *imap.ListOptions) error {
	s.srv.record("LIST")
	if len(patterns) == 1 && patterns[0] == "" {
		return w.WriteList(&imap.ListData{Attrs: []imap.MailboxAttr{imap.MailboxAttrNoSelect}, Delim: s.srv.delim})
	}
	s.srv.mu.Lock()
	var out []*imap.ListData
	for _, f := range s.srv.sortedFolders() {
		match := false
		for _, p := range patterns {
			if imapserver.MatchList(f.name, s.srv.delim, ref, p) {
				match = true
			}
		}
		if !match {
			continue
		}
		attrs := f.attrs
		if s.srv.specialUse && hasReturnOptions(options) && !options.ReturnSpecialUse {
			attrs = withoutSpecialUse(attrs)
		}
		data := &imap.ListData{Mailbox: f.name, Delim: s.srv.delim, Attrs: attrs}
		if options != nil && options.ReturnStatus != nil && !hasAttr(f.attrs, imap.MailboxAttrNoSelect) {
			data.Status = f.status(options.ReturnStatus)
		}
		out = append(out, data)
	}
	s.srv.mu.Unlock()
	for _, d := range out {
		if err := w.WriteList(d); err != nil {
			return err
		}
	}
	return nil
}

func hasReturnOptions(o *imap.ListOptions) bool {
	return o != nil && (o.ReturnStatus != nil || o.ReturnSubscribed || o.ReturnChildren || o.ReturnSpecialUse)
}

var specialUseAttrs = []imap.MailboxAttr{
	imap.MailboxAttrAll, imap.MailboxAttrArchive, imap.MailboxAttrDrafts, imap.MailboxAttrFlagged,
	imap.MailboxAttrJunk, imap.MailboxAttrSent, imap.MailboxAttrTrash, imap.MailboxAttrImportant,
}

func withoutSpecialUse(attrs []imap.MailboxAttr) []imap.MailboxAttr {
	var out []imap.MailboxAttr
	for _, a := range attrs {
		if !slices.Contains(specialUseAttrs, a) {
			out = append(out, a)
		}
	}
	return out
}

func (s *session) Status(name string, options *imap.StatusOptions) (*imap.StatusData, error) {
	s.srv.record("STATUS")
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[name]
	if !ok {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: ServerText + ": no such folder"}
	}
	return f.status(options), nil
}

func (f *folder) status(options *imap.StatusOptions) *imap.StatusData {
	data := &imap.StatusData{Mailbox: f.name}
	if options.NumMessages {
		n := uint32(len(f.messages))
		data.NumMessages = &n
	}
	if options.UIDNext {
		data.UIDNext = f.uidNext
	}
	if options.UIDValidity {
		data.UIDValidity = f.uidValidity
	}
	return data
}

func (s *Server) sortedFolders() []*folder {
	names := make([]string, 0, len(s.folders))
	for n := range s.folders {
		names = append(names, n)
	}
	slices.Sort(names)
	out := make([]*folder, 0, len(names))
	for _, n := range names {
		out = append(out, s.folders[n])
	}
	return out
}

func (s *session) Search(kind imapserver.NumKind, criteria *imap.SearchCriteria, _ *imap.SearchOptions) (*imap.SearchData, error) {
	verb := "SEARCH"
	if kind == imapserver.NumKindUID {
		verb = "UID SEARCH"
	}
	if err := s.rec(Call{Verb: verb}); err != nil {
		return nil, err
	}
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		return nil, refuse()
	}
	maxUID := uint32(f.uidNext) - 1
	var uids imap.UIDSet
	var seqs imap.SeqSet
	data := &imap.SearchData{}
	for i, m := range f.messages {
		seq := uint32(i + 1)
		if !matches(criteria, seq, m.uid, uint32(len(f.messages)), maxUID) {
			continue
		}
		num := seq
		if kind == imapserver.NumKindUID {
			num = uint32(m.uid)
			uids.AddNum(m.uid)
		} else {
			seqs.AddNum(seq)
		}
		if data.Min == 0 || num < data.Min {
			data.Min = num
		}
		data.Max = max(data.Max, num)
		data.Count++
	}
	if kind == imapserver.NumKindUID {
		data.All = uids
	} else {
		data.All = seqs
	}
	return data, nil
}

// matches supports the sequence and UID criteria; others match everything.
func matches(c *imap.SearchCriteria, seq uint32, uid imap.UID, maxSeq, maxUID uint32) bool {
	for _, set := range c.SeqNum {
		static := staticSeqSet(set, maxSeq)
		if !static.Contains(seq) {
			return false
		}
	}
	for _, set := range c.UID {
		static := staticUIDSet(set, maxUID)
		if !static.Contains(uid) {
			return false
		}
	}
	return true
}

// staticUIDSet resolves "*" to the highest UID like a real server, so
// "n:*" with n above the highest UID still contains the highest UID.
func staticUIDSet(set imap.UIDSet, maxUID uint32) imap.UIDSet {
	out := make(imap.UIDSet, len(set))
	for i, r := range set {
		start, stop := uint32(r.Start), uint32(r.Stop)
		staticRange(&start, &stop, maxUID)
		out[i] = imap.UIDRange{Start: imap.UID(start), Stop: imap.UID(stop)}
	}
	return out
}

func staticSeqSet(set imap.SeqSet, maxSeq uint32) imap.SeqSet {
	out := make(imap.SeqSet, len(set))
	for i, r := range set {
		start, stop := r.Start, r.Stop
		staticRange(&start, &stop, maxSeq)
		out[i] = imap.SeqRange{Start: start, Stop: stop}
	}
	return out
}

func staticRange(start, stop *uint32, maxNum uint32) {
	dyn := false
	if *start == 0 {
		*start, dyn = maxNum, true
	}
	if *stop == 0 {
		*stop, dyn = maxNum, true
	}
	if dyn && *start > *stop {
		*start, *stop = *stop, *start
	}
}

type fetchItem struct {
	seq uint32
	msg *message
}

func (s *session) Fetch(w *imapserver.FetchWriter, numSet imap.NumSet, options *imap.FetchOptions) error {
	_, byUID := numSet.(imap.UIDSet)
	verb := "FETCH"
	if byUID {
		verb = "UID FETCH"
	}
	if err := s.rec(Call{Verb: verb}); err != nil {
		return err
	}

	s.srv.mu.Lock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		s.srv.mu.Unlock()
		return refuse()
	}
	if gone := s.srv.expunge[s.selected]; len(options.BodySection) > 0 && len(gone) > 0 {
		f.messages = slices.DeleteFunc(f.messages, func(m *message) bool { return gone[m.uid] })
		delete(s.srv.expunge, s.selected)
	}
	items := selectItems(f, numSet)
	refused := s.srv.refused[s.selected]
	s.srv.mu.Unlock()

	wantsBody := len(options.BodySection) > 0
	for _, it := range items {
		if wantsBody && refused[it.msg.uid] {
			return refuse()
		}
		if err := s.fetchOne(w, it, options); err != nil {
			return err
		}
	}
	return nil
}

func selectItems(f *folder, numSet imap.NumSet) []fetchItem {
	maxUID := uint32(f.uidNext) - 1
	var items []fetchItem
	for i, m := range f.messages {
		seq := uint32(i + 1)
		var in bool
		switch set := numSet.(type) {
		case imap.UIDSet:
			static := staticUIDSet(set, maxUID)
			in = static.Contains(m.uid)
		case imap.SeqSet:
			static := staticSeqSet(set, uint32(len(f.messages)))
			in = static.Contains(seq)
		}
		if in {
			items = append(items, fetchItem{seq, m})
		}
	}
	return items
}

func (s *session) fetchOne(w *imapserver.FetchWriter, it fetchItem, options *imap.FetchOptions) error {
	m := it.msg
	rw := w.CreateMessage(it.seq)
	s.srv.mu.Lock()
	omit := s.srv.omitUID[s.selected][m.uid] && len(options.BodySection) > 0
	s.srv.mu.Unlock()
	if !omit {
		rw.WriteUID(m.uid)
	}
	if options.InternalDate {
		rw.WriteInternalDate(m.internalDate)
	}
	if options.RFC822Size {
		size := m.size
		if m.reportedSize > 0 {
			size = m.reportedSize
		}
		rw.WriteRFC822Size(size)
	}
	if options.Envelope || options.BodyStructure != nil {
		raw, err := m.bytes()
		if err != nil {
			return err
		}
		if options.Envelope {
			h, _ := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(raw)))
			rw.WriteEnvelope(imapserver.ExtractEnvelope(h))
		}
		if options.BodyStructure != nil {
			rw.WriteBodyStructure(imapserver.ExtractBodyStructure(bytes.NewReader(raw)))
		}
	}
	markSeen := false
	for _, bs := range options.BodySection {
		if !bs.Peek {
			markSeen = true
		}
		if err := s.writeSection(rw, m, bs); err != nil {
			return err
		}
	}
	if markSeen {
		s.srv.mu.Lock()
		m.flags[imap.FlagSeen] = true
		s.srv.mu.Unlock()
	}
	if options.Flags {
		rw.WriteFlags(s.srv.Flags(s.selected, uint32(m.uid)))
	}
	if err := rw.Close(); err != nil {
		return err
	}
	if s.dropDue() {
		s.conn.NetConn().Close()
		return errors.New("imapfake: connection dropped")
	}
	return nil
}

// dropDue counts a served body and reports whether the connection must drop
// now (after the whole response of the message was written).
func (s *session) dropDue() bool {
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	if !s.pendingDrop {
		return false
	}
	s.pendingDrop = false
	return true
}

func isFullBody(bs *imap.FetchItemBodySection) bool {
	return bs.Specifier == imap.PartSpecifierNone && len(bs.Part) == 0 && bs.Partial == nil
}

func (s *session) writeSection(rw *imapserver.FetchResponseWriter, m *message, bs *imap.FetchItemBodySection) error {
	if !isFullBody(bs) {
		raw, err := m.bytes()
		if err != nil {
			return err
		}
		buf := imapserver.ExtractBodySection(bytes.NewReader(raw), bs)
		wc := rw.WriteBodySection(bs, int64(len(buf)))
		if _, err := wc.Write(buf); err != nil {
			return err
		}
		return wc.Close()
	}

	wc := rw.WriteBodySection(bs, m.size)
	var err error
	if m.gen != nil {
		err = m.gen(wc)
	} else {
		_, err = wc.Write(m.raw)
	}
	if err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}

	s.srv.mu.Lock()
	s.srv.bodyFetches++
	if s.srv.dropAfter > 0 {
		s.srv.dropAfter--
		s.pendingDrop = s.srv.dropAfter == 0
	}
	s.srv.mu.Unlock()
	return nil
}

func (m *message) bytes() ([]byte, error) {
	if m.gen == nil {
		return m.raw, nil
	}
	var buf bytes.Buffer
	err := m.gen(&buf)
	return buf.Bytes(), err
}

func (s *session) Create(name string, _ *imap.CreateOptions) error {
	if err := s.rec(Call{Verb: "CREATE", Dest: name}); err != nil {
		return err
	}
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	if _, ok := s.srv.folders[name]; ok {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAlreadyExists, Text: ServerText + ": exists"}
	}
	if s.srv.refuseMake[name] {
		return refuse()
	}
	s.srv.folders[name] = &folder{name: name, uidValidity: s.srv.nextValid, uidNext: 1}
	s.srv.nextValid++
	return nil
}
func (s *session) Delete(string) error { s.srv.record("DELETE"); return refuse() }
func (s *session) Rename(string, string, *imap.RenameOptions) error {
	s.srv.record("RENAME")
	return refuse()
}
func (s *session) Subscribe(string) error   { s.srv.record("SUBSCRIBE"); return refuse() }
func (s *session) Unsubscribe(string) error { s.srv.record("UNSUBSCRIBE"); return refuse() }

// Append stores the message in an existing folder with the given flags and
// INTERNALDATE (now when absent). It needs no selected folder.
func (s *session) Append(name string, r imap.LiteralReader, options *imap.AppendOptions) (*imap.AppendData, error) {
	c := Call{Verb: "APPEND", Dest: name, Size: r.Size()}
	if options != nil {
		c.Flags, c.Date = slices.Clone(options.Flags), options.Time
	}
	if err := s.rec(c); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[name]
	if !ok || hasAttr(f.attrs, imap.MailboxAttrNoSelect) {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate, Text: ServerText + ": no such folder"}
	}
	if s.srv.refuseAppend[name] {
		return nil, refuse()
	}
	date := c.Date
	if date.IsZero() {
		date = time.Now()
	}
	m := &message{uid: f.uidNext, raw: raw, size: int64(len(raw)), internalDate: date, flags: map[imap.Flag]bool{}}
	for _, fl := range c.Flags {
		m.flags[fl] = true
	}
	f.uidNext++
	f.messages = append(f.messages, m)
	if s.srv.noUIDPlus {
		return &imap.AppendData{}, nil
	}
	return &imap.AppendData{UID: m.uid, UIDValidity: f.uidValidity}, nil
}

func (s *session) Poll(*imapserver.UpdateWriter, bool) error { return nil }

func (s *session) Idle(_ *imapserver.UpdateWriter, stop <-chan struct{}) error {
	s.srv.record("IDLE")
	<-stop
	return nil
}

func (s *session) Expunge(w *imapserver.ExpungeWriter, uids *imap.UIDSet) error {
	verb := "EXPUNGE"
	if uids != nil {
		verb = "UID EXPUNGE"
	}
	call := Call{Verb: verb}
	if uids != nil {
		call.UIDs = uidList(*uids, 1<<31)
	}
	if err := s.rec(call); err != nil {
		return err
	}
	if s.readOnly {
		return readOnlyError()
	}
	if uids != nil && s.srv.noUIDPlus {
		return refuse()
	}
	s.srv.mu.Lock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		s.srv.mu.Unlock()
		return refuse()
	}
	var set imap.UIDSet
	if uids != nil {
		set = staticUIDSet(*uids, uint32(f.uidNext)-1)
	}
	seqs := removeMessages(f, func(m *message) bool {
		return m.flags[imap.FlagDeleted] && (uids == nil || set.Contains(m.uid))
	})
	s.srv.mu.Unlock()
	for _, seq := range seqs {
		if err := w.WriteExpunge(seq); err != nil {
			return err
		}
	}
	return nil
}

// removeMessages removes the matching messages and returns the sequence
// numbers to report, each already adjusted for the earlier removals.
func removeMessages(f *folder, match func(*message) bool) []uint32 {
	var seqs []uint32
	kept := f.messages[:0:0]
	removed := 0
	for i, m := range f.messages {
		if match(m) {
			seqs = append(seqs, uint32(i+1-removed))
			removed++
			continue
		}
		kept = append(kept, m)
	}
	f.messages = kept
	return seqs
}

func uidPrefix(numSet imap.NumSet, cmd string) string {
	if _, ok := numSet.(imap.UIDSet); ok {
		return "UID " + cmd
	}
	return cmd
}

func (s *session) Store(w *imapserver.FetchWriter, numSet imap.NumSet, flags *imap.StoreFlags, _ *imap.StoreOptions) error {
	op := map[imap.StoreFlagsOp]string{imap.StoreFlagsSet: "FLAGS", imap.StoreFlagsAdd: "+FLAGS", imap.StoreFlagsDel: "-FLAGS"}[flags.Op]
	if flags.Silent {
		op += ".SILENT"
	}
	s.srv.mu.Lock()
	var maxUID uint32
	if f, ok := s.srv.folders[s.selected]; ok {
		maxUID = uint32(f.uidNext) - 1
	}
	s.srv.mu.Unlock()
	if err := s.rec(Call{Verb: uidPrefix(numSet, "STORE"), UIDs: uidList(numSet, maxUID), Op: op, Flags: slices.Clone(flags.Flags)}); err != nil {
		return err
	}
	if s.readOnly {
		return readOnlyError()
	}
	s.srv.mu.Lock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		s.srv.mu.Unlock()
		return refuse()
	}
	items := selectItems(f, numSet)
	for _, it := range items {
		if flags.Op == imap.StoreFlagsSet {
			it.msg.flags = map[imap.Flag]bool{}
		}
		for _, fl := range flags.Flags {
			it.msg.flags[fl] = flags.Op != imap.StoreFlagsDel
			if flags.Op == imap.StoreFlagsDel {
				delete(it.msg.flags, fl)
			}
		}
	}
	s.srv.mu.Unlock()
	if flags.Silent {
		return nil
	}
	for _, it := range items {
		rw := w.CreateMessage(it.seq)
		rw.WriteUID(it.msg.uid)
		rw.WriteFlags(s.srv.Flags(s.selected, uint32(it.msg.uid)))
		if err := rw.Close(); err != nil {
			return err
		}
	}
	return nil
}

// copyInto copies the messages of the set into dest (which must exist) and
// returns the COPYUID data. The caller holds the server lock.
func (s *session) copyInto(f *folder, items []fetchItem, dest string) (*imap.CopyData, error) {
	d, ok := s.srv.folders[dest]
	if !ok {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate, Text: ServerText + ": no such folder"}
	}
	if s.srv.refuseCopy[dest] {
		return nil, refuse()
	}
	data := &imap.CopyData{UIDValidity: d.uidValidity}
	for _, it := range items {
		c := *it.msg
		c.flags = maps.Clone(it.msg.flags)
		c.uid = d.uidNext
		d.uidNext++
		d.messages = append(d.messages, &c)
		data.SourceUIDs.AddNum(it.msg.uid)
		data.DestUIDs.AddNum(c.uid)
	}
	if s.srv.noUIDPlus {
		return nil, nil
	}
	return data, nil
}

func (s *session) Copy(numSet imap.NumSet, dest string) (*imap.CopyData, error) {
	if err := s.recMove(numSet, "COPY", dest); err != nil {
		return nil, err
	}
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		return nil, refuse()
	}
	return s.copyInto(f, selectItems(f, numSet), dest)
}

func (s *session) recMove(numSet imap.NumSet, cmd, dest string) error {
	s.srv.mu.Lock()
	var maxUID uint32
	if f, ok := s.srv.folders[s.selected]; ok {
		maxUID = uint32(f.uidNext) - 1
	}
	s.srv.mu.Unlock()
	if err := s.rec(Call{Verb: uidPrefix(numSet, cmd), Dest: dest, UIDs: uidList(numSet, maxUID)}); err != nil {
		return err
	}
	if s.readOnly {
		return readOnlyError()
	}
	return nil
}

func (s *session) Move(w *imapserver.MoveWriter, numSet imap.NumSet, dest string) error {
	if err := s.recMove(numSet, "MOVE", dest); err != nil {
		return err
	}
	if s.srv.noMove {
		return refuse()
	}
	s.srv.mu.Lock()
	f, ok := s.srv.folders[s.selected]
	if !ok {
		s.srv.mu.Unlock()
		return refuse()
	}
	items := selectItems(f, numSet)
	data, err := s.copyInto(f, items, dest)
	if err != nil {
		s.srv.mu.Unlock()
		return err
	}
	moved := map[*message]bool{}
	for _, it := range items {
		moved[it.msg] = true
	}
	seqs := removeMessages(f, func(m *message) bool { return moved[m] })
	s.srv.mu.Unlock()
	if data != nil {
		if err := w.WriteCopyData(data); err != nil {
			return err
		}
	}
	for _, seq := range seqs {
		if err := w.WriteExpunge(seq); err != nil {
			return err
		}
	}
	return nil
}

func hasAttr(attrs []imap.MailboxAttr, attr imap.MailboxAttr) bool {
	for _, a := range attrs {
		if strings.EqualFold(string(a), string(attr)) {
			return true
		}
	}
	return false
}
