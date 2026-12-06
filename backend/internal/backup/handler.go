package backup

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

// HistoryLimit is how many runs GET /accounts/{id}/runs returns.
const HistoryLimit = 50

type Handler struct {
	manager  *Manager
	runs     *RunStore
	accounts *accounts.Store
	logger   *slog.Logger
}

func NewHandler(m *Manager, runs *RunStore, accts *accounts.Store, logger *slog.Logger) *Handler {
	return &Handler{manager: m, runs: runs, accounts: accts, logger: logger}
}

func (h *Handler) startError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrRunning):
		httputil.WriteError(h.logger, w, http.StatusConflict, "backup_running", "a backup of this mailbox is running")
	case errors.Is(err, ErrDisabled):
		httputil.WriteError(h.logger, w, http.StatusConflict, "account_disabled", "the mailbox is disabled")
	case errors.Is(err, ErrNotIMAP):
		httputil.WriteError(h.logger, w, http.StatusConflict, "not_imap", "this account is an import and has no mailbox connection")
	case errors.Is(err, ErrNotStarted), errors.Is(err, context.Canceled):
		httputil.WriteError(h.logger, w, http.StatusServiceUnavailable, "shutting_down", "the server is shutting down")
	default:
		httputil.StoreError(h.logger, w, err)
	}
}

// Start begins a backup of one account: 202 {runId}.
func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	runID, err := h.manager.Start(r.Context(), middleware.GetUserID(r.Context()), id.String(), TriggerManual)
	if err != nil {
		h.startError(w, err)
		return
	}
	h.logger.Info("backup started", "run_id", runID, "account_id", id.String())
	httputil.WriteJSON(h.logger, w, http.StatusAccepted, map[string]string{"runId": runID})
}

// StartAll queues every enabled mailbox: 202 {queued: [accountId]}.
func (h *Handler) StartAll(w http.ResponseWriter, r *http.Request) {
	queued, err := h.manager.StartAll(r.Context(), middleware.GetUserID(r.Context()), TriggerAll)
	if err != nil {
		h.startError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusAccepted, map[string]any{"queued": queued})
}

// List returns the newest runs of an account.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	if _, err := h.accounts.Get(r.Context(), userID, id.String()); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	items, err := h.runs.ListByAccount(r.Context(), userID, id.String(), HistoryLimit)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"items": items})
}

// Get returns one run with its folders and issues.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "runId", "invalid run id")
	if !ok {
		return
	}
	run, err := h.runs.Get(r.Context(), middleware.GetUserID(r.Context()), id.String())
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, run)
}

// Decorator adds the backup state and the last run to accounts.
type Decorator struct {
	manager *Manager
	runs    *RunStore
}

func NewDecorator(m *Manager, runs *RunStore) *Decorator { return &Decorator{manager: m, runs: runs} }

func (d *Decorator) Reserve(accountID string) (func(), bool) { return d.manager.Reserve(accountID) }

func (d *Decorator) Decorate(ctx context.Context, userID string, accs []accounts.Account) error {
	last, err := d.runs.LastByAccount(ctx, userID)
	if err != nil {
		return err
	}
	for i := range accs {
		state, runID := d.manager.Active(accs[i].ID)
		accs[i].Backup = &accounts.BackupStatus{State: state, RunID: runID}
		if r, ok := last[accs[i].ID]; ok {
			accs[i].LastRun = r
		}
	}
	return nil
}
