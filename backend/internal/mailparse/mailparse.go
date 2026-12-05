// Package mailparse extracts what Postfach stores and indexes from a raw
// message: decoded headers, the text and HTML bodies (capped) and the list of
// attachments with IMAP part numbers. It streams the message, so attachments
// are measured but never held in memory, and it never fails: a broken MIME
// structure falls back to the raw text.
package mailparse

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/text/encoding/charmap"
)

type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type Attachment struct {
	PartID      string `json:"partId"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"`
	ContentID   string `json:"contentId,omitempty"`
}

type Parsed struct {
	MessageID     string
	Date          time.Time
	From          Address
	To, Cc        []Address
	ReplyTo       []Address
	Subject       string
	Text          string
	HTML          string
	TextTruncated bool
	Attachments   []Attachment
	Broken        bool
}

// Limits caps what Parse keeps.
type Limits struct {
	MaxText  int
	MaxHTML  int
	MaxDepth int
}

// IndexLimits are used when a message is stored and indexed.
var IndexLimits = Limits{MaxText: 1 << 20, MaxHTML: 4 << 20, MaxDepth: 8}

// ViewLimits are used when a message is shown.
var ViewLimits = Limits{MaxText: 2 << 20, MaxHTML: 4 << 20, MaxDepth: 8}

// MaxHeaderBytes caps the header block of the message and of each part.
const MaxHeaderBytes = 1 << 20

// Parse reads a whole message. It never fails: on a MIME error Broken is set
// and Text holds the raw body (as UTF-8, Windows-1252 guessed for invalid
// bytes), capped at MaxText.
func Parse(r io.Reader, lim Limits) Parsed {
	// The start of the raw message is kept for the fallback text.
	capture := &capped{max: lim.MaxText + MaxHeaderBytes}
	r = io.TeeReader(r, capture)
	var p Parsed

	e, err := message.ReadWithOptions(r, &message.ReadOptions{MaxHeaderBytes: MaxHeaderBytes})
	if e == nil {
		io.Copy(io.Discard, r)
		p.Broken = true
		p.Text, p.TextTruncated = rawBody(capture, lim.MaxText)
		return p
	}
	readHeaders(&p, mail.Header{Header: e.Header})

	w := walker{lim: lim, p: &p}
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		w.broken = true
	}
	w.entity(e, "", 0, false)
	io.Copy(io.Discard, r)
	if w.broken {
		p.Broken = true
		if p.Text == "" && p.HTML == "" {
			p.Text, p.TextTruncated = rawBody(capture, lim.MaxText)
		}
	}
	if p.Attachments == nil {
		p.Attachments = []Attachment{}
	}
	return p
}

type walker struct {
	lim    Limits
	p      *Parsed
	broken bool
}

// entity walks e; id is its IMAP part number ("" for the top-level
// message). nested is true inside an attached message, whose bodies are not
// the message's own.
func (w *walker) entity(e *message.Entity, id string, depth int, nested bool) {
	mediaType, _, err := e.Header.ContentType()
	if err != nil || mediaType == "" {
		mediaType = "text/plain"
	}
	mediaType = strings.ToLower(mediaType)

	if mr := e.MultipartReader(); mr != nil {
		if depth >= w.lim.MaxDepth {
			io.Copy(io.Discard, e.Body)
			return
		}
		for i := 1; ; i++ {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				w.broken = true
				break
			}
			w.entity(part, childID(id, i), depth+1, nested)
		}
		return
	}

	if id == "" {
		id = "1"
	}
	disp, dispParams, _ := e.Header.ContentDisposition()
	disp = strings.ToLower(disp)
	name := fileName(e.Header, dispParams)
	contentID := strings.Trim(strings.TrimSpace(e.Header.Get("Content-Id")), "<>")

	isText := mediaType == "text/plain" || mediaType == "text/html"
	if isText && disp != "attachment" && name == "" && !nested {
		if mediaType == "text/plain" && w.p.Text == "" {
			w.p.Text, w.p.TextTruncated = readCapped(e.Body, w.lim.MaxText)
			return
		}
		if mediaType == "text/html" && w.p.HTML == "" {
			w.p.HTML, _ = readCapped(e.Body, w.lim.MaxHTML)
			return
		}
		io.Copy(io.Discard, e.Body)
		return
	}
	if isText && disp != "attachment" && name == "" && nested {
		io.Copy(io.Discard, e.Body)
		return
	}

	att := Attachment{PartID: id, FileName: name, ContentType: mediaType, ContentID: contentID}
	att.Inline = disp != "attachment" && contentID != ""
	if mediaType == "message/rfc822" && depth < w.lim.MaxDepth {
		counter := &countingReader{r: e.Body}
		inner, err := message.ReadWithOptions(counter, &message.ReadOptions{MaxHeaderBytes: MaxHeaderBytes})
		if inner != nil {
			if att.FileName == "" {
				h := mail.Header{Header: inner.Header}
				if subject, err := h.Subject(); err == nil && subject != "" {
					att.FileName = subject + ".eml"
				}
			}
			if inner.MultipartReader() != nil {
				w.entity(inner, id, depth+1, true)
			} else {
				w.entity(inner, id+".1", depth+1, true)
			}
		} else if err != nil {
			w.broken = true
		}
		io.Copy(io.Discard, counter)
		att.Size = counter.n
	} else {
		n, err := io.Copy(io.Discard, e.Body)
		if err != nil {
			w.broken = true
		}
		att.Size = n
	}
	if att.FileName == "" && mediaType == "message/rfc822" {
		att.FileName = "message.eml"
	}
	w.p.Attachments = append(w.p.Attachments, att)
}

func childID(parent string, i int) string {
	if parent == "" {
		return fmt.Sprint(i)
	}
	return fmt.Sprintf("%s.%d", parent, i)
}

var wordDecoder = mime.WordDecoder{CharsetReader: message.CharsetReader}

// fileName is the RFC 2231 filename of the disposition, else the name
// parameter of the content type, RFC 2047 decoded.
func fileName(h message.Header, dispParams map[string]string) string {
	name := dispParams["filename"]
	if name == "" {
		ah := mail.AttachmentHeader{Header: h}
		if n, err := ah.Filename(); err == nil {
			name = n
		}
	}
	if name == "" {
		_, params, _ := h.ContentType()
		name = params["name"]
	}
	if decoded, err := wordDecoder.DecodeHeader(name); err == nil {
		name = decoded
	}
	return cleanText(strings.TrimSpace(name))
}

func readHeaders(p *Parsed, h mail.Header) {
	if id, err := h.MessageID(); err == nil && id != "" {
		p.MessageID = id
	} else {
		p.MessageID = strings.Trim(strings.TrimSpace(h.Get("Message-Id")), "<>")
	}
	p.MessageID = cleanText(p.MessageID)
	if d, err := h.Date(); err == nil {
		p.Date = d.UTC()
	}
	if s, err := h.Subject(); err == nil {
		p.Subject = s
	} else {
		p.Subject = h.Get("Subject")
	}
	p.Subject = cleanText(p.Subject)
	if from := addresses(h, "From"); len(from) > 0 {
		p.From = from[0]
	}
	p.To = addresses(h, "To")
	p.Cc = addresses(h, "Cc")
	p.ReplyTo = addresses(h, "Reply-To")
}

func addresses(h mail.Header, key string) []Address {
	list, err := h.AddressList(key)
	if err != nil {
		// 8-bit or otherwise broken headers: retry on the cleaned text.
		raw := cleanText(strings.TrimSpace(h.Get(key)))
		if raw == "" {
			return []Address{}
		}
		if list, err = mail.ParseAddressList(raw); err != nil {
			if decoded, err := wordDecoder.DecodeHeader(raw); err == nil {
				raw = cleanText(decoded)
			}
			return []Address{{Name: raw}}
		}
	}
	out := make([]Address, 0, len(list))
	for _, a := range list {
		out = append(out, Address{Name: cleanText(a.Name), Address: strings.ToLower(cleanText(a.Address))})
	}
	return out
}

// cleanText makes s valid UTF-8, reading invalid bytes as Windows-1252.
func cleanText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	decoded, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return strings.ToValidUTF8(s, "�")
	}
	return decoded
}

// readCapped reads r up to max bytes (cut at a rune boundary) and drains the
// rest; truncated reports a cut.
func readCapped(r io.Reader, max int) (string, bool) {
	buf := &capped{max: max}
	io.Copy(buf, r)
	return truncate(cleanText(string(trimPartialRune(buf.buf.Bytes()))), max), buf.over
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// trimPartialRune drops a UTF-8 sequence cut off by a cap, so valid UTF-8
// is not mistaken for another charset.
func trimPartialRune(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	for k := 1; k <= 3 && k <= len(b); k++ {
		if utf8.Valid(b[:len(b)-k]) {
			return b[:len(b)-k]
		}
	}
	return b
}

// rawBody is the captured raw message without its header block.
func rawBody(c *capped, max int) (string, bool) {
	b := c.buf.Bytes()
	if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
		b = b[i+4:]
	} else if i := bytes.Index(b, []byte("\n\n")); i >= 0 {
		b = b[i+2:]
	}
	s := cleanText(string(trimPartialRune(b)))
	return truncate(s, max), len(s) > max || c.over
}

// capped keeps the first max bytes written and counts whether more came.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	if len(p) > room {
		c.over = true
	}
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// IndexText is the text indexed for search: the plain body, else the HTML
// body as text, capped at max bytes.
func IndexText(p Parsed, max int) string {
	if strings.TrimSpace(p.Text) != "" {
		return truncate(p.Text, max)
	}
	if p.HTML != "" {
		return HTMLToText(p.HTML, max)
	}
	return ""
}

var ErrPartNotFound = errors.New("part not found")

// OpenPart finds the leaf part partID and returns its description and its
// decoded body, read from r (which must stay open while the body is read).
func OpenPart(r io.Reader, partID string, maxDepth int) (Attachment, io.Reader, error) {
	e, err := message.ReadWithOptions(bufio.NewReader(r), &message.ReadOptions{MaxHeaderBytes: MaxHeaderBytes})
	if e == nil {
		return Attachment{}, nil, fmt.Errorf("%w: %v", ErrPartNotFound, err)
	}
	return find(e, "", partID, 0, maxDepth)
}

func find(e *message.Entity, id, want string, depth, maxDepth int) (Attachment, io.Reader, error) {
	if depth > maxDepth {
		return Attachment{}, nil, ErrPartNotFound
	}
	if mr := e.MultipartReader(); mr != nil {
		for i := 1; ; i++ {
			part, err := mr.NextPart()
			if err != nil {
				return Attachment{}, nil, ErrPartNotFound
			}
			cid := childID(id, i)
			if cid == want || strings.HasPrefix(want, cid+".") {
				return find(part, cid, want, depth+1, maxDepth)
			}
			io.Copy(io.Discard, part.Body)
		}
	}
	if id == "" {
		id = "1"
	}
	mediaType, _, _ := e.Header.ContentType()
	mediaType = strings.ToLower(mediaType)
	if id == want {
		_, dispParams, _ := e.Header.ContentDisposition()
		disp, _, _ := e.Header.ContentDisposition()
		contentID := strings.Trim(strings.TrimSpace(e.Header.Get("Content-Id")), "<>")
		att := Attachment{PartID: id, FileName: fileName(e.Header, dispParams), ContentType: mediaType, ContentID: contentID,
			Inline: !strings.EqualFold(disp, "attachment") && contentID != ""}
		return att, e.Body, nil
	}
	if mediaType == "message/rfc822" && strings.HasPrefix(want, id+".") {
		inner, _ := message.ReadWithOptions(e.Body, &message.ReadOptions{MaxHeaderBytes: MaxHeaderBytes})
		if inner == nil {
			return Attachment{}, nil, ErrPartNotFound
		}
		if inner.MultipartReader() != nil {
			return find(inner, id, want, depth+1, maxDepth)
		}
		return find(inner, id+".1", want, depth+1, maxDepth)
	}
	return Attachment{}, nil, ErrPartNotFound
}
