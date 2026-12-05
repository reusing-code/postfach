// Package messages serves the archive over HTTP: search, the folder list,
// message detail with sanitised HTML, and downloads.
package messages

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

type Handler struct {
	store  *archive.Store
	blobs  *blobstore.Store
	logger *slog.Logger
}

func NewHandler(store *archive.Store, blobs *blobstore.Store, logger *slog.Logger) *Handler {
	return &Handler{store: store, blobs: blobs, logger: logger}
}

type searchResponse struct {
	Items    []archive.Hit `json:"items"`
	Total    int           `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
}

func invalid(logger *slog.Logger, w http.ResponseWriter, msg string) {
	httputil.WriteError(logger, w, http.StatusBadRequest, "invalid_query", msg)
}

// Search answers GET /messages. It logs nothing on success, since the query
// parameters are private.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := archive.SearchParams{
		UserID:   middleware.GetUserID(r.Context()),
		Q:        q.Get("q"),
		Folder:   q.Get("folder"),
		From:     q.Get("from"),
		To:       q.Get("to"),
		Page:     1,
		PageSize: DefaultPageSize,
	}
	if v := q.Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1_000_000 {
			invalid(h.logger, w, "page must be a positive number")
			return
		}
		p.Page = n
	}
	if v := q.Get("pageSize"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxPageSize {
			invalid(h.logger, w, "pageSize must be between 1 and 200")
			return
		}
		p.PageSize = n
	}
	if v := q.Get("accountId"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			invalid(h.logger, w, "invalid accountId")
			return
		}
		p.AccountID = id.String()
	}
	for _, d := range []struct {
		name string
		dst  **time.Time
	}{{"dateFrom", &p.DateFrom}, {"dateTo", &p.DateTo}} {
		if v := q.Get(d.name); v != "" {
			t, err := time.Parse(time.DateOnly, v)
			if err != nil {
				invalid(h.logger, w, d.name+" must be YYYY-MM-DD")
				return
			}
			*d.dst = &t
		}
	}
	if v := q.Get("hasAttachments"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			invalid(h.logger, w, "hasAttachments must be true or false")
			return
		}
		p.HasAttachments = &b
	}
	switch q.Get("sort") {
	case "", "relevance":
	case "date":
		p.SortDate = true
	default:
		invalid(h.logger, w, "sort must be relevance or date")
		return
	}
	for _, v := range []string{p.Folder, p.From, p.To} {
		if len(v) > archive.MaxQueryBytes {
			httputil.WriteError(h.logger, w, http.StatusBadRequest, "query_too_long", "search text too long")
			return
		}
	}

	items, total, err := h.store.Search(r.Context(), p)
	if errors.Is(err, archive.ErrQueryTooLong) {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "query_too_long", "search text too long")
		return
	}
	if err != nil {
		h.logger.Error("search failed", "error", err)
		httputil.WriteError(h.logger, w, http.StatusInternalServerError, "internal_error", "internal error")
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, searchResponse{Items: items, Total: total, Page: p.Page, PageSize: p.PageSize})
}

// Folders answers GET /archive/folders.
func (h *Handler) Folders(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.Folders(r.Context(), middleware.GetUserID(r.Context()))
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"items": items})
}
