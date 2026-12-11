package accounts

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

// ConnectTimeout bounds a connection test or folder listing.
const ConnectTimeout = 30 * time.Second

// BackupInfo adds backup state to accounts and reserves an account against
// backups while it is deleted (implemented by the backup package; accounts
// does not import it).
type BackupInfo interface {
	// Reserve fails when a backup of the account is queued or running;
	// otherwise the caller must call release.
	Reserve(accountID string) (release func(), ok bool)
	Decorate(ctx context.Context, userID string, accs []Account) error
}

type Handler struct {
	store  *Store
	dialer imapx.Dialer
	logger *slog.Logger
	backup BackupInfo
}

func NewHandler(store *Store, dialer imapx.Dialer, logger *slog.Logger) *Handler {
	return &Handler{store: store, dialer: dialer, logger: logger}
}

// SetBackupInfo enables the backup decoration and the busy check on delete.
func (h *Handler) SetBackupInfo(b BackupInfo) { h.backup = b }

func (h *Handler) decorate(r *http.Request, accs []Account) error {
	if h.backup == nil {
		return nil
	}
	return h.backup.Decorate(r.Context(), middleware.GetUserID(r.Context()), accs)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.List(r.Context(), middleware.GetUserID(r.Context()))
	if err == nil {
		err = h.decorate(r, items)
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	a, err := h.store.Get(r.Context(), middleware.GetUserID(r.Context()), id.String())
	if err == nil {
		one := []Account{a}
		err = h.decorate(r, one)
		a = one[0]
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, a)
}

func (h *Handler) readInput(w http.ResponseWriter, r *http.Request) (Input, bool) {
	var in Input
	if err := httputil.ReadJSON(r, &in); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return in, false
	}
	return in, true
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	in, ok := h.readInput(w, r)
	if !ok {
		return
	}
	if err := in.Validate(true); err != nil {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	a, err := h.store.Create(r.Context(), middleware.GetUserID(r.Context()), in)
	if errors.Is(err, ErrInvalidCopyAccount) {
		invalidCopyAccount(h.logger, w)
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	h.logger.Info("account created", "account_id", a.ID)
	httputil.WriteJSON(h.logger, w, http.StatusCreated, a)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	in, ok := h.readInput(w, r)
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	cur, err := h.store.Get(r.Context(), userID, id.String())
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	switch cur.Kind {
	case KindImport:
		if !in.onlyNameAndEnabled() {
			notIMAP(h.logger, w)
			return
		}
		if _, err := validName(in.Name); err != nil {
			httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
			return
		}
	default:
		if err := in.Validate(false); err != nil {
			httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
			return
		}
	}
	a, err := h.store.Update(r.Context(), userID, id.String(), in)
	if errors.Is(err, ErrNotIMAP) {
		notIMAP(h.logger, w)
		return
	}
	if errors.Is(err, ErrPasswordRequired) {
		passwordRequired(h.logger, w)
		return
	}
	if errors.Is(err, ErrInvalidCopyAccount) {
		invalidCopyAccount(h.logger, w)
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, a)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	if h.backup != nil {
		if _, err := h.store.Get(r.Context(), userID, id.String()); err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		release, ok := h.backup.Reserve(id.String())
		if !ok {
			httputil.WriteError(h.logger, w, http.StatusConflict, "backup_running", "a backup of this mailbox is running")
			return
		}
		defer release()
	}
	if err := h.store.Delete(r.Context(), userID, id.String()); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	h.logger.Info("account deleted", "account_id", id.String())
	w.WriteHeader(http.StatusNoContent)
}

func passwordRequired(logger *slog.Logger, w http.ResponseWriter) {
	httputil.WriteError(logger, w, http.StatusBadRequest, "password_required",
		"the stored password is only used for the stored server, port, security and username; enter the password")
}

func invalidCopyAccount(logger *slog.Logger, w http.ResponseWriter) {
	httputil.WriteError(logger, w, http.StatusBadRequest, "invalid_copy_account", ErrInvalidCopyAccount.Error())
}

func notIMAP(logger *slog.Logger, w http.ResponseWriter) {
	httputil.WriteError(logger, w, http.StatusConflict, "not_imap", "this account is an import and has no mailbox connection")
}

// TestConnection logs in with the entered connection: 200 {ok:true} or 422
// with a fixed code.
func (h *Handler) TestConnection(w http.ResponseWriter, r *http.Request) {
	_, accountID, done, ok := h.connect(w, r)
	if !ok {
		return
	}
	done()
	h.logger.Info("connection test succeeded", "account_id", accountID)
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]bool{"ok": true})
}

// Folders lists the folders of the entered connection.
func (h *Handler) Folders(w http.ResponseWriter, r *http.Request) {
	sess, accountID, done, ok := h.connect(w, r)
	if !ok {
		return
	}
	defer done()
	folders, err := sess.Folders()
	if err != nil {
		h.connError(w, accountID, err)
		return
	}
	if imapx.Truncated(folders) {
		h.logger.Warn("folder list truncated", "account_id", accountID, "limit", imapx.MaxFolders)
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"folders": folders})
}

// connect decodes a ConnInput, fills in the stored password for an account
// ID and logs in. The session ends with ConnectTimeout, the request, or the
// returned done. On failure it has answered the request.
func (h *Handler) connect(w http.ResponseWriter, r *http.Request) (*imapx.Session, string, func(), bool) {
	var in ConnInput
	if err := httputil.ReadJSON(r, &in); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return nil, "", nil, false
	}
	if err := in.Validate(); err != nil {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
		return nil, "", nil, false
	}
	params := imapx.ConnParams{Host: in.Host, Port: in.Port, Security: imapx.Security(in.Security), Username: in.Username}
	if in.Password != nil {
		params.Password = *in.Password
	}
	if in.AccountID != "" {
		id, err := uuid.Parse(in.AccountID)
		if err != nil {
			httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", "invalid account id")
			return nil, "", nil, false
		}
		userID := middleware.GetUserID(r.Context())
		acc, err := h.store.Get(r.Context(), userID, id.String())
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return nil, "", nil, false
		}
		if acc.Kind != KindIMAP {
			notIMAP(h.logger, w)
			return nil, "", nil, false
		}
		if in.Password == nil {
			if !sameConnection(acc, in.Host, in.Port, in.Security, in.Username) {
				passwordRequired(h.logger, w)
				return nil, "", nil, false
			}
			stored, err := h.store.Credentials(r.Context(), userID, id.String())
			switch {
			case errors.Is(err, ErrUndecryptable):
				h.logger.Warn("stored password cannot be decrypted", "account_id", id.String())
				httputil.WriteError(h.logger, w, http.StatusUnprocessableEntity, "credentials_unreadable", connMessages["credentials_unreadable"])
				return nil, "", nil, false
			case err != nil:
				httputil.StoreError(h.logger, w, err)
				return nil, "", nil, false
			}
			params.Password = stored.Password
		}
		in.AccountID = id.String()
	}

	ctx, cancel := context.WithTimeout(r.Context(), ConnectTimeout)
	sess, err := h.dialer.Connect(ctx, params)
	if err != nil {
		cancel()
		h.connError(w, in.AccountID, err)
		return nil, "", nil, false
	}
	return sess, in.AccountID, func() { sess.Close(); cancel() }, true
}

var connMessages = map[string]string{
	imapx.CodeAuthFailed:     "the server refused the username or password",
	imapx.CodeConnectFailed:  "the server could not be reached",
	imapx.CodeTLSFailed:      "the secure connection failed (certificate or TLS)",
	imapx.CodeTLSRequired:    "the server expects an encrypted connection; set the security to TLS or STARTTLS",
	imapx.CodeTimeout:        "the server did not answer in time",
	imapx.CodeProtocolError:  "the server answered unexpectedly",
	imapx.CodeFolderMissing:  "the folder does not exist on the server",
	"credentials_unreadable": "the stored password cannot be decrypted; enter it again",
}

// ConnMessage is the fixed message of a connection error code, the same one
// the connection test returns; unknown codes read as a protocol error.
func ConnMessage(code string) string {
	if m, ok := connMessages[code]; ok {
		return m
	}
	return connMessages[imapx.CodeProtocolError]
}

// connError answers 422 with the fixed code; the cause is never logged or
// returned, since it may hold server text.
func (h *Handler) connError(w http.ResponseWriter, accountID string, err error) {
	code := imapx.Code(err)
	h.logger.Info("connection failed", "account_id", accountID, "code", code)
	httputil.WriteError(h.logger, w, http.StatusUnprocessableEntity, code, connMessages[code])
}
