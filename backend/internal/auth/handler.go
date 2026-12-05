package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/middleware"
	"golang.org/x/crypto/bcrypt"
)

const (
	minPasswordBytes = 8
	// bcrypt only takes 72 bytes and refuses longer input.
	maxPasswordBytes = 72
	minEmailBytes    = 3
	maxEmailBytes    = 254
	// TokenLifetime is how long a session JWT is valid.
	TokenLifetime = 7 * 24 * time.Hour
)

// checkNewPassword returns the client error for an unusable new password.
func checkNewPassword(password string) string {
	switch {
	case len(password) < minPasswordBytes:
		return "password must be at least 8 characters"
	case len(password) > maxPasswordBytes:
		return "password must be at most 72 bytes"
	}
	return ""
}

func checkEmail(email string) string {
	if len(email) < minEmailBytes || len(email) > maxEmailBytes || strings.Count(email, "@") != 1 ||
		strings.HasPrefix(email, "@") || strings.HasSuffix(email, "@") || strings.ContainsFunc(email, isSpaceOrControl) {
		return "invalid email address"
	}
	return ""
}

func isSpaceOrControl(r rune) bool { return r <= ' ' || r == 0x7f }

type Handler struct {
	store        *Store
	logger       *slog.Logger
	jwtSecret    []byte
	registration config.Registration
	bcryptCost   int
	// registerMu makes the first-user check and the create one step.
	registerMu sync.Mutex
}

func NewHandler(store *Store, logger *slog.Logger, jwtSecret []byte, registration config.Registration) *Handler {
	return &Handler{store: store, logger: logger, jwtSecret: jwtSecret, registration: registration, bcryptCost: bcrypt.DefaultCost}
}

func (h *Handler) registrationOpen(ctx context.Context) (bool, error) {
	switch h.registration {
	case config.RegistrationOpen:
		return true, nil
	case config.RegistrationClosed:
		return false, nil
	}
	hasUsers, err := h.store.HasUsers(ctx)
	return !hasUsers, err
}

func (h *Handler) internalError(w http.ResponseWriter, msg string, err error) {
	h.logger.Error(msg, "error", err)
	httputil.WriteError(h.logger, w, http.StatusInternalServerError, "internal_error", "internal error")
}

type configResponse struct {
	RegistrationOpen bool `json:"registrationOpen"`
}

// Config tells the login page whether it may offer registration.
func (h *Handler) Config(w http.ResponseWriter, r *http.Request) {
	open, err := h.registrationOpen(r.Context())
	if err != nil {
		h.internalError(w, "checking registration", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httputil.WriteJSON(h.logger, w, http.StatusOK, configResponse{RegistrationOpen: open})
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type authResponse struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	h.registerMu.Lock()
	defer h.registerMu.Unlock()
	open, err := h.registrationOpen(r.Context())
	if err != nil {
		h.internalError(w, "checking registration", err)
		return
	}
	if !open {
		httputil.WriteError(h.logger, w, http.StatusForbidden, "registration_closed", "registration is closed")
		return
	}

	var req credentials
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if msg := checkEmail(req.Email); msg != "" {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	if msg := checkNewPassword(req.Password); msg != "" {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", msg)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), h.bcryptCost)
	if err != nil {
		h.internalError(w, "hashing password", err)
		return
	}
	user := User{ID: uuid.NewString(), Email: req.Email, PasswordHash: string(hash), CreatedAt: time.Now().UTC().Truncate(time.Second)}
	if err := h.store.Create(r.Context(), user); err != nil {
		if errors.Is(err, db.ErrConflict) {
			httputil.WriteError(h.logger, w, http.StatusConflict, "email_taken", "email already registered")
			return
		}
		h.internalError(w, "creating user", err)
		return
	}

	token, err := h.issueToken(user.ID, user.TokenVersion)
	if err != nil {
		h.internalError(w, "issuing token", err)
		return
	}
	h.logger.Info("user registered", "user_id", user.ID)
	httputil.WriteJSON(h.logger, w, http.StatusCreated, authResponse{Token: token, User: user})
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req credentials
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || req.Password == "" {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", "email and password are required")
		return
	}

	user, err := h.store.ByEmail(r.Context(), req.Email)
	switch {
	case errors.Is(err, db.ErrNotFound):
		// Same work and answer as a wrong password, so the response does not
		// reveal which emails exist.
		bcrypt.CompareHashAndPassword(dummyHash(), []byte(req.Password))
		h.invalidCredentials(w)
		return
	case err != nil:
		h.internalError(w, "looking up user", err)
		return
	}
	if len(req.Password) > maxPasswordBytes || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)) != nil {
		h.invalidCredentials(w)
		return
	}

	token, err := h.issueToken(user.ID, user.TokenVersion)
	if err != nil {
		h.internalError(w, "issuing token", err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, authResponse{Token: token, User: user})
}

// dummyHash is compared against when the email is unknown.
var dummyHash = sync.OnceValue(func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte("postfach-dummy-password"), bcrypt.DefaultCost)
	return hash
})

func (h *Handler) invalidCredentials(w http.ResponseWriter) {
	httputil.WriteError(h.logger, w, http.StatusUnauthorized, "invalid_credentials", "invalid credentials")
}

// Me returns the signed-in user.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	user, err := h.store.ByID(r.Context(), middleware.GetUserID(r.Context()))
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]User{"user": user})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// ChangePassword sets a new password and ends every other session. A wrong
// current password is 403 wrong_password, not 401, so the UI keeps the
// session.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", "currentPassword and newPassword are required")
		return
	}
	if msg := checkNewPassword(req.NewPassword); msg != "" {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", msg)
		return
	}

	user, err := h.store.ByID(r.Context(), middleware.GetUserID(r.Context()))
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		httputil.WriteError(h.logger, w, http.StatusForbidden, "wrong_password", "current password is incorrect")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), h.bcryptCost)
	if err != nil {
		h.internalError(w, "hashing password", err)
		return
	}
	version, err := h.store.SetPassword(r.Context(), user.ID, string(hash))
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	// The bump ends every other session; this one continues with a new token.
	token, err := h.issueToken(user.ID, version)
	if err != nil {
		h.internalError(w, "issuing token", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]string{"token": token})
}

func (h *Handler) issueToken(userID string, version int) (string, error) {
	now := time.Now()
	claims := middleware.JWTClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			ExpiresAt: jwt.NewNumericDate(now.Add(TokenLifetime)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
		TokenVersion: version,
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(h.jwtSecret)
}
