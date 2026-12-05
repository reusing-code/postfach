package middleware

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

type contextKey string

const userIDKey contextKey = "userID"

func SetUserID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, userIDKey, id)
}

func GetUserID(ctx context.Context) string {
	if id, ok := ctx.Value(userIDKey).(string); ok {
		return id
	}
	return ""
}

type authConfig struct {
	versions TokenVersions
	logger   *slog.Logger
}

type AuthOption func(*authConfig)

// WithAuthLogger sets the logger for internal verification errors.
func WithAuthLogger(l *slog.Logger) AuthOption { return func(c *authConfig) { c.logger = l } }

// Auth requires a valid session JWT ("Authorization: Bearer <jwt>") and puts
// its user ID into the request context.
func Auth(secret []byte, opts ...AuthOption) Middleware {
	cfg := authConfig{logger: slog.Default()}
	for _, o := range opts {
		o(&cfg)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			userID, status := cfg.authenticateJWT(r.Context(), secret, tokenStr)
			switch status {
			case http.StatusUnauthorized:
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			case http.StatusInternalServerError:
				writeJSONError(w, http.StatusInternalServerError, "internal error")
				return
			}
			next.ServeHTTP(w, r.WithContext(SetUserID(r.Context(), userID)))
		})
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
