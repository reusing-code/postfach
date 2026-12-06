package config

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

const testJWTSecret = "0123456789abcdef0123456789abcdef"

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", testJWTSecret)
	t.Setenv("ENCRYPTION_KEY", testEncryptionKey)
}

const testEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64 of 32 bytes

func TestLoadDefaults(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 8080 || cfg.DataDir != "./data" || cfg.LogFormat != "text" || cfg.LogLevel != "info" || cfg.Environment != "development" {
		t.Errorf("defaults = %+v", cfg)
	}
	if cfg.MaxMessageSize != 100<<20 || cfg.BackupInterval != 0 {
		t.Errorf("backup defaults = %d %v", cfg.MaxMessageSize, cfg.BackupInterval)
	}
	if cfg.AuthRateLimit != 10 || cfg.AuthRateWindow != time.Minute || cfg.TrustProxy || cfg.Registration != RegistrationFirstUser {
		t.Errorf("auth defaults = %+v", cfg)
	}
}

func TestLoadErrorNamesVariableNotValue(t *testing.T) {
	setRequired(t)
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
		{"short jwt secret", "JWT_SECRET", "short", "JWT_SECRET"},
		{"negative rate limit", "AUTH_RATE_LIMIT", "-1", "AUTH_RATE_LIMIT"},
		{"zero rate window", "AUTH_RATE_WINDOW", "0s", "AUTH_RATE_WINDOW"},
		{"bad rate window", "AUTH_RATE_WINDOW", "soon", "AUTH_RATE_WINDOW"},
		{"bad trust proxy", "TRUST_PROXY", "perhaps", "TRUST_PROXY"},
		{"message size too small", "MAX_MESSAGE_SIZE", "1000", "MAX_MESSAGE_SIZE"},
		{"message size too big", "MAX_MESSAGE_SIZE", "2147483648", "MAX_MESSAGE_SIZE"},
		{"message size not a number", "MAX_MESSAGE_SIZE", "big", "MAX_MESSAGE_SIZE"},
		{"interval too short", "BACKUP_INTERVAL", "1m", "BACKUP_INTERVAL"},
		{"interval not a duration", "BACKUP_INTERVAL", "daily", "BACKUP_INTERVAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequired(t)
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

func TestLoadEncryptionKey(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || string(cfg.EncryptionKeyBytes) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("base64 key: %q, %v", cfg.EncryptionKeyBytes, err)
	}
	t.Setenv("ENCRYPTION_KEY", "fedcba9876543210fedcba9876543210")
	if cfg, err := Load(); err != nil || string(cfg.EncryptionKeyBytes) != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("raw key: %v", err)
	}
	t.Setenv("ENCRYPTION_KEY", "too-short-key-canary")
	_, err = Load()
	if err == nil || !strings.Contains(err.Error(), "ENCRYPTION_KEY") || strings.Contains(err.Error(), "too-short-key-canary") {
		t.Fatalf("short key: %v", err)
	}
	os.Unsetenv("ENCRYPTION_KEY")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ENCRYPTION_KEY is required") {
		t.Fatalf("missing key: %v", err)
	}
}

func TestLoadJWTSecretRequired(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", testEncryptionKey)
	os.Unsetenv("JWT_SECRET")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "JWT_SECRET is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadSecretNeverInError(t *testing.T) {
	setRequired(t)
	t.Setenv("JWT_SECRET", "short-secret-canary")
	_, err := Load()
	if err == nil || strings.Contains(err.Error(), "short-secret-canary") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRegistration(t *testing.T) {
	tests := []struct {
		value   string
		unset   bool
		want    Registration
		wantErr bool
	}{
		{unset: true, want: RegistrationFirstUser},
		{value: "", want: RegistrationFirstUser},
		{value: "true", want: RegistrationOpen},
		{value: "1", want: RegistrationOpen},
		{value: "false", want: RegistrationClosed},
		{value: "maybe", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			setRequired(t)
			t.Setenv("REGISTRATION_ENABLED", tt.value)
			if tt.unset {
				os.Unsetenv("REGISTRATION_ENABLED")
			}
			cfg, err := Load()
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "REGISTRATION_ENABLED") || strings.Contains(err.Error(), "maybe") {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil || cfg.Registration != tt.want {
				t.Fatalf("Registration = %v, err = %v, want %v", cfg.Registration, err, tt.want)
			}
		})
	}
}

func TestLoadBackupSettings(t *testing.T) {
	setRequired(t)
	t.Setenv("BACKUP_INTERVAL", "6h")
	t.Setenv("MAX_MESSAGE_SIZE", "1048576")
	cfg, err := Load()
	if err != nil || cfg.BackupInterval != 6*time.Hour || cfg.MaxMessageSize != 1<<20 {
		t.Fatalf("cfg = %v %d, %v", cfg.BackupInterval, cfg.MaxMessageSize, err)
	}
}

func TestLoadLLM(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.LLMEnabled() || cfg.LLMTimeout != time.Minute {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}

	t.Setenv("LLM_BASE_URL", "https://llm.example.com/v1")
	t.Setenv("LLM_MODEL", "some-model")
	t.Setenv("LLM_API_KEY", "key")
	t.Setenv("LLM_TIMEOUT", "90s")
	cfg, err = Load()
	if err != nil || !cfg.LLMEnabled() || cfg.LLMModel != "some-model" || cfg.LLMAPIKey != "key" || cfg.LLMTimeout != 90*time.Second {
		t.Fatalf("enabled: %+v, %v", cfg, err)
	}
}

func TestLoadLLMValidation(t *testing.T) {
	const canary = "canary-llm-value"
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"model without base URL", map[string]string{"LLM_MODEL": canary}, "LLM_MODEL or LLM_API_KEY is set but LLM_BASE_URL is not"},
		{"key without base URL", map[string]string{"LLM_API_KEY": canary}, "LLM_MODEL or LLM_API_KEY is set but LLM_BASE_URL is not"},
		{"base URL without model", map[string]string{"LLM_BASE_URL": "https://llm.example.com"}, "LLM_BASE_URL is set but LLM_MODEL is not"},
		{"relative base URL", map[string]string{"LLM_BASE_URL": "llm/" + canary, "LLM_MODEL": "m"}, "LLM_BASE_URL must be an absolute http(s) URL"},
		{"other scheme", map[string]string{"LLM_BASE_URL": "ftp://" + canary, "LLM_MODEL": "m"}, "LLM_BASE_URL must be an absolute http(s) URL"},
		{"zero timeout", map[string]string{"LLM_BASE_URL": "https://llm.example.com", "LLM_MODEL": "m", "LLM_TIMEOUT": "0s"}, "LLM_TIMEOUT must be positive"},
		{"bad timeout", map[string]string{"LLM_BASE_URL": "https://llm.example.com", "LLM_MODEL": "m", "LLM_TIMEOUT": canary}, "LLM_TIMEOUT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequired(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), canary) {
				t.Errorf("error %q contains the value", err)
			}
		})
	}
}
