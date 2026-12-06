package triage

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

// ProposeRequest is the optional body of a propose: the cursor of the
// previous answer.
type ProposeRequest struct {
	AfterUID uint32 `json:"afterUid"`
}

const maxRequestBytes = 4 << 10

// llmDisabled answers 503 and reports whether it did. It runs before any
// account lookup so a disabled feature reveals nothing about accounts.
func (h *Handler) llmDisabled(w http.ResponseWriter) bool {
	if h.svc.LLM != nil && h.svc.LLM.Enabled() {
		return false
	}
	httputil.WriteError(h.logger, w, http.StatusServiceUnavailable, "llm_disabled", "inbox triage is not configured on this server")
	return true
}

// Propose is POST /accounts/{id}/triage.
func (h *Handler) Propose(w http.ResponseWriter, r *http.Request) {
	if h.llmDisabled(w) {
		return
	}
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	var req ProposeRequest
	if err := httputil.ReadJSONLimit(r, &req, maxRequestBytes); err != nil && !errors.Is(err, io.EOF) {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	p, err := h.svc.Propose(r.Context(), middleware.GetUserID(r.Context()), id.String(), req.AfterUID)
	if err != nil {
		h.writeError(w, id.String(), err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, p)
}

// writeError maps a service error to a fixed code; causes may hold server
// text and are never returned or logged.
func (h *Handler) writeError(w http.ResponseWriter, accountID string, err error) {
	var ie *imapx.Error
	switch {
	case errors.Is(err, ErrBusy):
		httputil.WriteError(h.logger, w, http.StatusConflict, "backup_running", "a backup or triage of this mailbox is running")
	case errors.Is(err, ErrAccountDisabled):
		httputil.WriteError(h.logger, w, http.StatusConflict, "account_disabled", "the mailbox is disabled")
	case errors.Is(err, accounts.ErrNotIMAP):
		httputil.WriteError(h.logger, w, http.StatusConflict, "not_imap", "this account is an import and has no mailbox connection")
	case errors.Is(err, accounts.ErrUndecryptable):
		httputil.WriteError(h.logger, w, http.StatusUnprocessableEntity, "credentials_unreadable", accounts.ConnMessage("credentials_unreadable"))
	case errors.As(err, &ie):
		httputil.WriteError(h.logger, w, http.StatusUnprocessableEntity, ie.Code, accounts.ConnMessage(ie.Code))
	default:
		httputil.StoreError(h.logger, w, err)
	}
}
