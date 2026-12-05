package config

import (
	"log/slog"
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 8080 || cfg.DataDir != "./data" || cfg.LogFormat != "text" || cfg.LogLevel != "info" || cfg.Environment != "development" {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadErrorNamesVariableNotValue(t *testing.T) {
	t.Setenv("PORT", "abc-secret")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted a non-numeric PORT")
	}
	if !strings.Contains(err.Error(), "PORT") {
		t.Errorf("error %q does not name PORT", err)
	}
	if strings.Contains(err.Error(), "abc-secret") {
		t.Errorf("error %q contains the value", err)
	}
}

func TestLoadValidation(t *testing.T) {
	tests := []struct {
		name, key, value, want string
	}{
		{"port range", "PORT", "70000", "PORT"},
		{"log format", "LOG_FORMAT", "xml", "LOG_FORMAT"},
		{"log level", "LOG_LEVEL", "verbose", "LOG_LEVEL"},
		{"data dir", "DATA_DIR", " ", "DATA_DIR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.key, tt.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one naming %s", err, tt.want)
			}
		})
	}
}

func TestSlogLevel(t *testing.T) {
	for level, want := range map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError} {
		if got := (Config{LogLevel: level}).SlogLevel(); got != want {
			t.Errorf("%s: %v, want %v", level, got, want)
		}
	}
}
