package imapx

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
)

// metaChunk is the most UIDs one metadata or excerpt FETCH names.
const metaChunk = 50

// CapGmail is Gmail's extension capability; it marks a server where folders
// are labels of one message.
const CapGmail imap.Cap = "X-GM-EXT-1"

// Caps are the server capabilities triage depends on. Gmail is a server
// with X-GM-EXT-1.
type Caps struct{ Move, UIDPlus, Gmail bool }

// Caps reports MOVE, UIDPLUS and X-GM-EXT-1. It may issue CAPABILITY once.
func (s *Session) Caps() Caps {
	caps := s.client.Caps()
	return Caps{Move: caps.Has(imap.CapMove), UIDPlus: caps.Has(imap.CapUIDPlus), Gmail: caps.Has(CapGmail)}
}

// Address is a sender; Address is lower-cased.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// AttachmentInfo is the name (possibly empty) and the lower-cased content
// type of an attachment part.
type AttachmentInfo struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
}

// TextPart locates the body text of a message: Path is the IMAP part path
// (empty when the message has no text part).
type TextPart struct {
	Path     []int
	Encoding string
	Charset  string
	HTML     bool
}

// InboxMessage is what triage knows about one message before any body text
// is read.
type InboxMessage struct {
	UID          uint32
	InternalDate time.Time
	// Date is the ENVELOPE date; zero when missing or unparseable.
	Date        time.Time
	From        Address
	Subject     string
	Deleted     bool
	Attachments []AttachmentInfo
	Text        TextPart
}

func readErr(err error) error {
	if _, ok := errors.AsType[*imap.Error](err); ok {
		return coded(CodeProtocolError, err)
	}
	return connErr(err)
}

// InboxMeta fetches UID, FLAGS, INTERNALDATE, ENVELOPE and BODYSTRUCTURE
// (at most 50 UIDs per FETCH). UIDs that no longer exist are absent.
func (s *Session) InboxMeta(uids []uint32) ([]InboxMessage, error) {
	var out []InboxMessage
	for chunk := range slices.Chunk(uids, metaChunk) {
		msgs, err := s.client.Fetch(uidSet(chunk), &imap.FetchOptions{
			UID: true, Flags: true, InternalDate: true, Envelope: true, BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		}).Collect()
		if err != nil {
			return nil, readErr(err)
		}
		for _, m := range msgs {
			if m.UID == 0 {
				continue
			}
			im := InboxMessage{UID: uint32(m.UID), InternalDate: m.InternalDate, Deleted: slices.Contains(m.Flags, imap.FlagDeleted)}
			if env := m.Envelope; env != nil {
				im.Date, im.Subject = env.Date, env.Subject
				if len(env.From) > 0 {
					im.From = Address{Name: env.From[0].Name, Address: strings.ToLower(env.From[0].Addr())}
				}
			}
			im.Attachments, im.Text = walkStructure(m.BodyStructure)
			out = append(out, im)
		}
	}
	slices.SortFunc(out, func(a, b InboxMessage) int { return int(a.UID) - int(b.UID) })
	return out, nil
}

// walkStructure lists the attachments and picks the text part: the first
// text/plain that is not an attachment, else the first text/html. Multipart
// containers are only walked through; message/rfc822 parts are ignored.
func walkStructure(bs imap.BodyStructure) ([]AttachmentInfo, TextPart) {
	attachments := []AttachmentInfo{}
	var plain, html *TextPart
	if bs == nil {
		return attachments, TextPart{}
	}
	bs.Walk(func(path []int, part imap.BodyStructure) bool {
		leaf, ok := part.(*imap.BodyStructureSinglePart)
		if !ok {
			return true
		}
		mediaType := leaf.MediaType()
		if mediaType == "message/rfc822" || mediaType == "message/global" {
			return false
		}
		name := leaf.Filename()
		disposition := ""
		if d := leaf.Disposition(); d != nil {
			disposition = strings.ToLower(d.Value)
		}
		isText := strings.HasPrefix(mediaType, "text/")
		inlineNoName := disposition == "inline" && name == ""
		attachment := disposition == "attachment" || name != "" || (!isText && !(inlineNoName && leaf.ID != ""))
		if attachment {
			attachments = append(attachments, AttachmentInfo{Name: name, ContentType: mediaType})
			return false
		}
		if !isText {
			return false
		}
		tp := &TextPart{Path: slices.Clone(path), Encoding: strings.ToLower(leaf.Encoding), Charset: leaf.Params["charset"], HTML: mediaType == "text/html"}
		switch {
		case mediaType == "text/plain" && plain == nil:
			plain = tp
		case tp.HTML && html == nil:
			html = tp
		}
		return false
	})
	switch {
	case plain != nil:
		return attachments, *plain
	case html != nil:
		return attachments, *html
	}
	return attachments, TextPart{}
}

// FetchExcerpts reads the first textBytes (plain) or htmlBytes (HTML) of each
// message's text part with BODY.PEEK[part]<0.N>, one FETCH per part path and
// kind and chunk of 50 UIDs. The bytes are still transfer-encoded and may be
// cut anywhere. Messages without a text part, or that vanished, are absent.
func (s *Session) FetchExcerpts(msgs []InboxMessage, textBytes, htmlBytes int) (map[uint32][]byte, error) {
	type group struct {
		part []int
		html bool
		uids []uint32
	}
	var groups []*group
	index := map[string]*group{}
	for _, m := range msgs {
		if len(m.Text.Path) == 0 {
			continue
		}
		key := fmt.Sprint(m.Text.Path, m.Text.HTML)
		g, ok := index[key]
		if !ok {
			g = &group{part: m.Text.Path, html: m.Text.HTML}
			index[key] = g
			groups = append(groups, g)
		}
		g.uids = append(g.uids, m.UID)
	}
	out := map[uint32][]byte{}
	for _, g := range groups {
		size := textBytes
		if g.html {
			size = htmlBytes
		}
		for chunk := range slices.Chunk(g.uids, metaChunk) {
			section := &imap.FetchItemBodySection{Part: g.part, Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: int64(size)}}
			fetched, err := s.client.Fetch(uidSet(chunk), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
			if err != nil {
				return nil, readErr(err)
			}
			for _, m := range fetched {
				if m.UID == 0 || len(m.BodySection) == 0 {
					continue
				}
				out[uint32(m.UID)] = m.BodySection[0].Bytes
			}
		}
	}
	return out, nil
}

// HasFolder reports whether LIST knows a folder with exactly this name.
func (s *Session) HasFolder(name string) (bool, error) {
	cmd := s.client.List("", name, nil)
	found := false
	for data := cmd.Next(); data != nil; data = cmd.Next() {
		if data.Mailbox == name {
			found = true
		}
	}
	if err := cmd.Close(); err != nil {
		return false, readErr(err)
	}
	return found, nil
}

// Covers reports whether a backup with these selections would back up the
// folder, whether or not it exists yet: selected directly (INBOX
// case-insensitively) or below a selection that includes subfolders, by the
// given hierarchy delimiter.
func Covers(selections []Selection, name, delimiter string) bool {
	for _, sel := range selections {
		if sameFolder(sel.Name, name) {
			return true
		}
		if sel.IncludeSubfolders && delimiter != "" && strings.HasPrefix(name, sel.Name+delimiter) {
			return true
		}
	}
	return false
}
