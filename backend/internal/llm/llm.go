// Package llm asks the operator-configured OpenAI-compatible endpoint for
// structured answers. Prompts and model output are private mail data: they
// are never logged and never part of an error message.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrDisabled      = errors.New("llm: disabled")
	ErrInvalidOutput = errors.New("llm: invalid output")
	ErrRefused       = errors.New("llm: request refused")
	ErrTruncated     = errors.New("llm: output truncated")
)

// APIError is a non-2xx response from the endpoint. It carries only the
// status code: the upstream message may echo the prompt.
type APIError struct {
	StatusCode int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("llm: endpoint returned %d", e.StatusCode)
}

// Schema is a strict JSON schema the answer must follow.
type Schema struct {
	Name       string
	Definition json.RawMessage
}

// Request describes one extraction. Operation is a short label for tests
// and diagnostics.
type Request struct {
	Operation string
	System    string
	Input     string
	Schema    Schema
	// Validate is a semantic check of the answer; a failure counts as
	// invalid output and is retried once by Client.
	Validate func(json.RawMessage) error
}

type Extractor interface {
	Extract(ctx context.Context, req Request) (json.RawMessage, error)
	Enabled() bool
}

type Config struct {
	BaseURL string
	Model   string
	APIKey  string
	Timeout time.Duration
}

// New returns a Client, or Disabled when no base URL is configured.
func New(cfg Config) Extractor {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return Disabled{}
	}
	return NewClient(cfg)
}

type Disabled struct{}

func (Disabled) Extract(context.Context, Request) (json.RawMessage, error) {
	return nil, ErrDisabled
}

func (Disabled) Enabled() bool { return false }
