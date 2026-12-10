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

// Apply is POST /accounts/{id}/triage/apply: 200 with a result per mail,
// also when some mails failed.
func (h *Handler) Apply(w http.ResponseWriter, r *http.Request) {
	if h.llmDisabled(w) {
		return
	}
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	var req ApplyRequest
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := req.Validate(); err != nil {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	res, err := h.svc.Apply(r.Context(), middleware.GetUserID(r.Context()), id.String(), req.Items)
	if err != nil {
		h.writeError(w, id.String(), err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, res)
}

// Runs is GET /accounts/{id}/triage/runs: the log of applied triage, newest
// first.
func (h *Handler) Runs(w http.ResponseWriter, r *http.Request) {
	if h.llmDisabled(w) {
		return
	}
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	if _, err := h.svc.Accounts.Get(r.Context(), userID, id.String()); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	runs, err := h.svc.Runs.ListByAccount(r.Context(), userID, id.String(), HistoryLimit)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"items": runs})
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
	case errors.Is(err, ErrApplyUnsupported):
		httputil.WriteError(h.logger, w, http.StatusConflict, "apply_unsupported", "the server supports neither MOVE nor UIDPLUS, so mail cannot be changed safely")
	case errors.Is(err, ErrShuttingDown):
		httputil.WriteError(h.logger, w, http.StatusServiceUnavailable, "shutting_down", "the server is shutting down")
	case errors.Is(err, ErrRuleExists):
		httputil.WriteError(h.logger, w, http.StatusConflict, "rule_exists", "a rule with this match exists")
	case errors.Is(err, ErrRuleLimit):
		httputil.WriteError(h.logger, w, http.StatusConflict, "rule_limit", "the mailbox has the maximum number of rules")
	case errors.Is(err, ErrUnknownTarget):
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "unknown_target", "a copy target is not configured for this mailbox")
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
