package messages

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/mailparse"
	"github.com/reusing-code/postfach/backend/internal/middleware"
	"github.com/reusing-code/postfach/backend/internal/render"
)

type attachmentView struct {
	PartID      string `json:"partId"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"`
}

type detailResponse struct {
	ID                   int64                    `json:"id"`
	MessageID            string                   `json:"messageId"`
	Date                 time.Time                `json:"date"`
	From                 mailparse.Address        `json:"from"`
	To                   []mailparse.Address      `json:"to"`
	Cc                   []mailparse.Address      `json:"cc"`
	ReplyTo              []mailparse.Address      `json:"replyTo"`
	Subject              string                   `json:"subject"`
	Size                 int64                    `json:"size"`
	Broken               bool                     `json:"broken"`
	Locations            []archive.LocationDetail `json:"locations"`
	Attachments          []attachmentView         `json:"attachments"`
	Text                 string                   `json:"text"`
	TextTruncated        bool                     `json:"textTruncated"`
	HTML                 string                   `json:"html"`
	RemoteContentBlocked int                      `json:"remoteContentBlocked"`
}

func nonNil(a []mailparse.Address) []mailparse.Address {
	if a == nil {
		return []mailparse.Address{}
	}
	return a
}

// open loads a message of the user and opens its verified file. On failure
// it has answered the request.
func (h *Handler) open(w http.ResponseWriter, r *http.Request) (archive.MessageRow, *os.File, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", "invalid message id")
		return archive.MessageRow{}, nil, false
	}
	m, err := h.store.Message(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return archive.MessageRow{}, nil, false
	}
	f, err := h.blobs.Open(m.SHA256)
	if err != nil {
		code := "blob_missing"
		if errors.Is(err, blobstore.ErrCorrupt) {
			code = "blob_corrupt"
		}
		h.logger.Error("message file unusable", "message", m.ID, "code", code)
		httputil.WriteError(h.logger, w, http.StatusInternalServerError, code, "the stored message file is missing or damaged")
		return archive.MessageRow{}, nil, false
	}
	return m, f, true
}

// Get answers GET /messages/{id}: headers, locations, attachments, the text
// body and the sanitised HTML body (?remote=1 keeps https images).
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	m, f, ok := h.open(w, r)
	if !ok {
		return
	}
	defer f.Close()
	p := mailparse.Parse(f, mailparse.ViewLimits)
	locations, err := h.store.Locations(r.Context(), m.ID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	resp := detailResponse{
		ID: m.ID, MessageID: p.MessageID, Date: m.SortDate, From: p.From, To: nonNil(p.To), Cc: nonNil(p.Cc), ReplyTo: nonNil(p.ReplyTo),
		Subject: p.Subject, Size: m.Size, Broken: p.Broken, Locations: locations, Text: p.Text, TextTruncated: p.TextTruncated,
		Attachments: []attachmentView{},
	}
	if !p.Date.IsZero() {
		resp.Date = p.Date
	}
	for _, a := range p.Attachments {
		resp.Attachments = append(resp.Attachments, attachmentView{PartID: a.PartID, FileName: a.FileName, ContentType: a.ContentType, Size: a.Size, Inline: a.Inline})
	}
	if p.HTML != "" {
		remote := r.URL.Query().Get("remote") == "1"
		res := render.Sanitize(p.HTML, render.Options{AllowRemote: remote, Inline: h.inlineImages(f, p)})
		resp.HTML, resp.RemoteContentBlocked = res.HTML, res.RemoteBlocked
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httputil.WriteJSON(h.logger, w, http.StatusOK, resp)
}

// inlineImages decodes the inline images a cid: reference may point to,
// within the render limits.
func (h *Handler) inlineImages(f *os.File, p mailparse.Parsed) map[string]render.InlineImage {
	out := map[string]render.InlineImage{}
	total := 0
	for _, a := range p.Attachments {
		if a.ContentID == "" || !strings.HasPrefix(a.ContentType, "image/") || a.Size > render.MaxInlineImage || total+int(a.Size) > render.MaxInlineTotal {
			continue
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return out
		}
		_, body, err := mailparse.OpenPart(f, a.PartID, mailparse.ViewLimits.MaxDepth)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(body, render.MaxInlineImage+1))
		if err != nil || len(data) > render.MaxInlineImage {
			continue
		}
		total += len(data)
		out[a.ContentID] = render.InlineImage{ContentType: a.ContentType, Data: data}
	}
	return out
}

var partIDPattern = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){0,15}$`)

// contentTypes that a browser could execute or render as a document are
// served as application/octet-stream.
var unsafeTypes = map[string]bool{
	"text/html": true, "application/xhtml+xml": true, "image/svg+xml": true, "text/xml": true, "application/xml": true,
	"text/javascript": true, "application/javascript": true, "application/x-javascript": true, "text/ecmascript": true,
	"application/ecmascript": true, "multipart/x-mixed-replace": true, "application/x-shockwave-flash": true,
	"application/pdf+xml": true, "text/xsl": true, "message/rfc822": true,
}

func safeContentType(ct string) string {
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType == "" || unsafeTypes[mediaType] || strings.HasSuffix(mediaType, "+xml") || !strings.Contains(mediaType, "/") {
		return "application/octet-stream"
	}
	return mediaType
}

// safeFileName strips paths, control characters and quotes and caps the
// length; empty becomes fallback.
func safeFileName(name, fallback string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '"' || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	for len(name) > 150 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	return name
}

func downloadHeaders(w http.ResponseWriter, contentType, fileName string) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
}

// Attachment answers GET /messages/{id}/attachments/{partId}: the decoded
// part, always as a download, never as something the browser renders.
func (h *Handler) Attachment(w http.ResponseWriter, r *http.Request) {
	partID := r.PathValue("partId")
	if !partIDPattern.MatchString(partID) {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", "invalid part id")
		return
	}
	_, f, ok := h.open(w, r)
	if !ok {
		return
	}
	defer f.Close()
	att, body, err := mailparse.OpenPart(f, partID, mailparse.ViewLimits.MaxDepth)
	if err != nil {
		httputil.StoreError(h.logger, w, fmt.Errorf("part: %w", db.ErrNotFound))
		return
	}
	downloadHeaders(w, safeContentType(att.ContentType), safeFileName(att.FileName, "attachment-"+partID))
	if _, err := io.Copy(w, body); err != nil {
		h.logger.Warn("sending attachment failed", "error", err)
	}
}

// Raw answers GET /messages/{id}/raw with the original bytes.
func (h *Handler) Raw(w http.ResponseWriter, r *http.Request) {
	m, f, ok := h.open(w, r)
	if !ok {
		return
	}
	defer f.Close()
	downloadHeaders(w, "message/rfc822", fmt.Sprintf("message-%d.eml", m.ID))
	w.Header().Set("Content-Length", strconv.FormatInt(m.Size, 10))
	if _, err := io.Copy(w, f); err != nil {
		h.logger.Warn("sending message failed", "error", err)
	}
}
