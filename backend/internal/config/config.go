package config

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"

	"github.com/caarlos0/env/v11"
)

type Config struct {
	Port        int    `env:"PORT"        envDefault:"8080"`
	DataDir     string `env:"DATA_DIR"    envDefault:"./data"`
	LogFormat   string `env:"LOG_FORMAT"  envDefault:"text"`
	LogLevel    string `env:"LOG_LEVEL"   envDefault:"info"`
	CORSOrigin  string `env:"CORS_ORIGIN"`
	StaticDir   string `env:"STATIC_DIR"`
	Environment string `env:"ENVIRONMENT" envDefault:"development"`
}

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
	return cfg, nil
}

func (c Config) validate() error {
	switch {
	case c.Port < 1 || c.Port > 65535:
		return errors.New("PORT must be between 1 and 65535")
	case strings.TrimSpace(c.DataDir) == "":
		return errors.New("DATA_DIR must not be empty")
	case c.LogFormat != "text" && c.LogFormat != "json":
		return errors.New("LOG_FORMAT must be text or json")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("LOG_LEVEL must be debug, info, warn or error")
	}
	return nil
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
