package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/reusing-code/postfach/backend/internal/cryptoutil"
)

type Config struct {
	Port        int    `env:"PORT"        envDefault:"8080"`
	DataDir     string `env:"DATA_DIR"    envDefault:"./data"`
	LogFormat   string `env:"LOG_FORMAT"  envDefault:"text"`
	LogLevel    string `env:"LOG_LEVEL"   envDefault:"info"`
	CORSOrigin  string `env:"CORS_ORIGIN"`
	StaticDir   string `env:"STATIC_DIR"`
	Environment string `env:"ENVIRONMENT" envDefault:"development"`
	JWTSecret   string `env:"JWT_SECRET,required"`

	// AES-GCM key for stored mailbox passwords: 32 bytes, or base64 of 32 bytes.
	EncryptionKey      string `env:"ENCRYPTION_KEY,required"`
	EncryptionKeyBytes []byte `env:"-"`

	// POST /auth/register: unset = open until the first user exists, then
	// closed; true = always open; false = always closed.
	RegistrationEnabled string       `env:"REGISTRATION_ENABLED"`
	Registration        Registration `env:"-"`

	// Per-IP request budget for /auth/login and /auth/register. 0 disables.
	AuthRateLimit  int           `env:"AUTH_RATE_LIMIT"  envDefault:"10"`
	AuthRateWindow time.Duration `env:"AUTH_RATE_WINDOW" envDefault:"1m"`
	// Take client IPs from X-Real-IP / X-Forwarded-For; only enable behind a
	// reverse proxy that sets these headers, as clients can spoof them otherwise.
	TrustProxy bool `env:"TRUST_PROXY" envDefault:"false"`

	// Largest message a backup or import stores (checked by RFC822.SIZE and
	// while streaming); larger ones are skipped as too_large.
	MaxMessageSize int64 `env:"MAX_MESSAGE_SIZE" envDefault:"104857600"`
	// "Back up all" for every user at this interval; 0 disables it.
	BackupInterval time.Duration `env:"BACKUP_INTERVAL" envDefault:"0"`

	// OpenAI-compatible endpoint for inbox triage; an empty base URL turns
	// the feature off.
	LLMBaseURL string        `env:"LLM_BASE_URL"`
	LLMModel   string        `env:"LLM_MODEL"`
	LLMAPIKey  string        `env:"LLM_API_KEY"`
	LLMTimeout time.Duration `env:"LLM_TIMEOUT" envDefault:"60s"`
}

func (c Config) LLMEnabled() bool { return c.LLMBaseURL != "" }

const (
	MinMaxMessageSize = 1 << 20
	MaxMaxMessageSize = 1 << 30
	// MinBackupInterval is the shortest BACKUP_INTERVAL besides 0.
	MinBackupInterval = 5 * time.Minute
)

// Load reads the config from the environment. Errors name the variable but
// never its value, since values may be secrets.
func Load() (Config, error) {
	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		return cfg, sanitize(err)
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	registration, err := parseRegistration(cfg.RegistrationEnabled)
	if err != nil {
		return cfg, err
	}
	cfg.Registration = registration
	key, err := cryptoutil.NormalizeEncryptionKey(cfg.EncryptionKey)
	if err != nil {
		return cfg, errors.New("ENCRYPTION_KEY must be 32 bytes or base64 for 32 bytes")
	}
	cfg.EncryptionKeyBytes = key
	return cfg, nil
}

// MinJWTSecretBytes is the shortest JWT_SECRET accepted (HS256 keys
// should be at least as long as the hash).
const MinJWTSecretBytes = 32

// Registration says who may use POST /auth/register.
type Registration int

const (
	// RegistrationFirstUser is open while no user exists.
	RegistrationFirstUser Registration = iota
	RegistrationOpen
	RegistrationClosed
)

func parseRegistration(raw string) (Registration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return RegistrationFirstUser, nil
	}
	open, err := strconv.ParseBool(raw)
	switch {
	case err != nil:
		return 0, errors.New("REGISTRATION_ENABLED must be true, false or unset")
	case open:
		return RegistrationOpen, nil
	default:
		return RegistrationClosed, nil
	}
}

func (c Config) validate() error {
	switch {
	case c.Port < 1 || c.Port > 65535:
		return errors.New("PORT must be between 1 and 65535")
	case strings.TrimSpace(c.DataDir) == "":
		return errors.New("DATA_DIR must not be empty")
	case c.LogFormat != "text" && c.LogFormat != "json":
		return errors.New("LOG_FORMAT must be text or json")
	case len(c.JWTSecret) < MinJWTSecretBytes:
		return fmt.Errorf("JWT_SECRET must be at least %d bytes", MinJWTSecretBytes)
	case c.AuthRateLimit < 0:
		return errors.New("AUTH_RATE_LIMIT must not be negative")
	case c.AuthRateWindow <= 0:
		return errors.New("AUTH_RATE_WINDOW must be positive")
	case c.MaxMessageSize < MinMaxMessageSize || c.MaxMessageSize > MaxMaxMessageSize:
		return errors.New("MAX_MESSAGE_SIZE must be between 1048576 (1 MiB) and 1073741824 (1 GiB) bytes")
	case c.BackupInterval != 0 && c.BackupInterval < MinBackupInterval:
		return errors.New("BACKUP_INTERVAL must be 0 (off) or at least 5m")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("LOG_LEVEL must be debug, info, warn or error")
	}
	return c.validateLLM()
}

func (c Config) validateLLM() error {
	switch {
	case !c.LLMEnabled() && (c.LLMModel != "" || c.LLMAPIKey != ""):
		return errors.New("LLM_MODEL or LLM_API_KEY is set but LLM_BASE_URL is not")
	case c.LLMEnabled() && c.LLMModel == "":
		return errors.New("LLM_BASE_URL is set but LLM_MODEL is not")
	case c.LLMEnabled() && !isHTTPURL(c.LLMBaseURL):
		return errors.New("LLM_BASE_URL must be an absolute http(s) URL")
	case c.LLMEnabled() && c.LLMTimeout <= 0:
		return errors.New("LLM_TIMEOUT must be positive")
	}
	return nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// sanitize turns an env parse error into one that names the variables only.
// The library's own messages may quote the offending value.
func sanitize(err error) error {
	var errs []error
	if agg, ok := errors.AsType[env.AggregateError](err); ok {
		errs = agg.Errors
	} else {
		errs = []error{err}
	}
	msgs := make([]string, 0, len(errs))
	for _, e := range errs {
		msgs = append(msgs, describe(e))
	}
	return errors.New(strings.Join(msgs, "; "))
}

func describe(err error) string {
	if e, ok := errors.AsType[env.ParseError](err); ok {
		return fmt.Sprintf("invalid value for %s", envName(e.Name))
	}
	if e, ok := errors.AsType[env.VarIsNotSetError](err); ok {
		return fmt.Sprintf("%s is required", e.Key)
	}
	if e, ok := errors.AsType[env.EmptyVarError](err); ok {
		return fmt.Sprintf("%s is required", e.Key)
	}
	return "invalid configuration"
}

// envName maps a Config field name to its env variable.
func envName(field string) string {
	f, ok := reflect.TypeFor[Config]().FieldByName(field)
	if !ok {
		return field
	}
	name, _, _ := strings.Cut(f.Tag.Get("env"), ",")
	if name == "" {
		return field
	}
	return name
}

func (c Config) SlogLevel() slog.Level {
	switch c.LogLevel {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
