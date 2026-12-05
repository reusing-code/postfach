package imapfake

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
)

type session struct {
	srv         *Server
	conn        *imapserver.Conn
	selected    string
	pendingDrop bool
}

var _ imapserver.SessionMove = (*session)(nil)

func refuse() error {
	return &imap.Error{Type: imap.StatusResponseTypeNo, Text: ServerText + ": refused"}
}

func (s *session) Close() error { return nil }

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
	if options != nil && options.ReadOnly {
		s.srv.record("EXAMINE")
	} else {
		s.srv.record("SELECT")
	}
	s.srv.mu.Lock()
	defer s.srv.mu.Unlock()
	f, ok := s.srv.folders[name]
	if !ok || hasAttr(f.attrs, imap.MailboxAttrNoSelect) {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: ServerText + ": no such folder"}
	}
	s.selected = name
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
		data := &imap.ListData{Mailbox: f.name, Delim: s.srv.delim, Attrs: f.attrs}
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
	if kind == imapserver.NumKindUID {
		s.srv.record("UID SEARCH")
	} else {
		s.srv.record("SEARCH")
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
	if byUID {
		s.srv.record("UID FETCH")
	} else {
		s.srv.record("FETCH")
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

func (s *session) Create(string, *imap.CreateOptions) error { s.srv.record("CREATE"); return refuse() }
func (s *session) Delete(string) error                      { s.srv.record("DELETE"); return refuse() }
func (s *session) Rename(string, string, *imap.RenameOptions) error {
	s.srv.record("RENAME")
	return refuse()
}
func (s *session) Subscribe(string) error   { s.srv.record("SUBSCRIBE"); return refuse() }
func (s *session) Unsubscribe(string) error { s.srv.record("UNSUBSCRIBE"); return refuse() }

func (s *session) Append(_ string, r imap.LiteralReader, _ *imap.AppendOptions) (*imap.AppendData, error) {
	s.srv.record("APPEND")
	io.Copy(io.Discard, r)
	return nil, refuse()
}

func (s *session) Poll(*imapserver.UpdateWriter, bool) error { return nil }

func (s *session) Idle(_ *imapserver.UpdateWriter, stop <-chan struct{}) error {
	s.srv.record("IDLE")
	<-stop
	return nil
}

func (s *session) Expunge(_ *imapserver.ExpungeWriter, uids *imap.UIDSet) error {
	if uids != nil {
		s.srv.record("UID EXPUNGE")
	} else {
		s.srv.record("EXPUNGE")
	}
	return refuse()
}

func uidPrefix(numSet imap.NumSet, cmd string) string {
	if _, ok := numSet.(imap.UIDSet); ok {
		return "UID " + cmd
	}
	return cmd
}

func (s *session) Store(_ *imapserver.FetchWriter, numSet imap.NumSet, _ *imap.StoreFlags, _ *imap.StoreOptions) error {
	s.srv.record(uidPrefix(numSet, "STORE"))
	return refuse()
}

func (s *session) Copy(numSet imap.NumSet, _ string) (*imap.CopyData, error) {
	s.srv.record(uidPrefix(numSet, "COPY"))
	return nil, refuse()
}

func (s *session) Move(_ *imapserver.MoveWriter, numSet imap.NumSet, _ string) error {
	s.srv.record(uidPrefix(numSet, "MOVE"))
	return refuse()
}

func hasAttr(attrs []imap.MailboxAttr, attr imap.MailboxAttr) bool {
	for _, a := range attrs {
		if strings.EqualFold(string(a), string(attr)) {
			return true
		}
	}
	return false
}
