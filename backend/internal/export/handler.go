package export

import (
	"database/sql"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

type Handler struct {
	db      *sql.DB
	blobs   *blobstore.Store
	tickets *Tickets
	logger  *slog.Logger
	now     func() time.Time
}

func NewHandler(sqlDB *sql.DB, blobs *blobstore.Store, tickets *Tickets, logger *slog.Logger) *Handler {
	return &Handler{db: sqlDB, blobs: blobs, tickets: tickets, logger: logger, now: time.Now}
}

type ticketInput struct {
	AccountID string `json:"accountId"`
}

func (in *ticketInput) Validate() error {
	if in.AccountID == "" {
		return nil
	}
	id, err := uuid.Parse(in.AccountID)
	if err != nil {
		return errors.New("invalid account id")
	}
	in.AccountID = id.String()
	return nil
}

type ticketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// CreateTicket answers POST /export/tickets with {accountId?}: a ticket for
// GET /export/download, for the whole archive or one mailbox.
func (h *Handler) CreateTicket(w http.ResponseWriter, r *http.Request) {
	in, ok := httputil.Decode[ticketInput](h.logger, w, r)
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	if in.AccountID != "" {
		var exists bool
		err := h.db.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT 1 FROM accounts WHERE id = ? AND user_id = ?)", in.AccountID, userID).Scan(&exists)
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		if !exists {
			httputil.StoreError(h.logger, w, db.ErrNotFound)
			return
		}
	}
	if h.tickets.Running(userID) {
		writeRunning(h.logger, w)
		return
	}
	id, tk := h.tickets.Issue(userID, in.AccountID)
	w.Header().Set("Cache-Control", "no-store")
	httputil.WriteJSON(h.logger, w, http.StatusCreated, ticketResponse{Ticket: id, ExpiresAt: tk.Expires.UTC()})
}

func writeRunning(logger *slog.Logger, w http.ResponseWriter) {
	httputil.WriteError(logger, w, http.StatusConflict, "export_running", "an export is already running")
}

// Download answers GET /export/download?ticket=… (public: the ticket is the
// credential) with the archive as a streamed .tar.gz.
func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	tk, ok := h.tickets.Redeem(r.URL.Query().Get("ticket"))
	if !ok {
		httputil.WriteError(h.logger, w, http.StatusGone, "ticket_invalid", "the download link is invalid or expired")
		return
	}
	if !h.tickets.Begin(tk.UserID) {
		writeRunning(h.logger, w)
		return
	}
	defer h.tickets.End(tk.UserID)

	start := time.Now()
	s, err := Load(r.Context(), h.db, tk.UserID, tk.AccountID, h.now())
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "application/gzip")
	hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.FileName()}))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	hd.Set("Cache-Control", "private, no-store")
	// Reverse proxies must pass the stream on instead of buffering it.
	hd.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	res, err := Write(r.Context(), w, s, h.blobs)
	attrs := []any{"user", tk.UserID, "scope", s.Scope, "messages", res.Messages, "problems", len(res.Problems),
		"bytes", res.Bytes, "duration", time.Since(start).String()}
	if tk.AccountID != "" {
		attrs = append(attrs, "account", tk.AccountID)
	}
	switch {
	case r.Context().Err() != nil:
		h.logger.Info("export aborted by the client", attrs...)
	case err != nil:
		h.logger.Error("export failed", append(attrs, "error", err)...)
	default:
		h.logger.Info("export finished", attrs...)
	}
}
