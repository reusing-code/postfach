package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxRetries       = 1
	maxResponseBytes = 4 << 20
)

// Client calls an OpenAI-compatible chat completions endpoint with a strict
// json_schema response format.
type Client struct {
	baseURL string
	model   string
	apiKey  string
	timeout time.Duration
	http    *http.Client
}

func NewClient(cfg Config) *Client {
	return &Client{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		model:   cfg.Model,
		apiKey:  cfg.APIKey,
		timeout: cfg.Timeout,
		http:    &http.Client{},
	}
}

func (c *Client) Enabled() bool { return true }

func (c *Client) Extract(ctx context.Context, req Request) (json.RawMessage, error) {
	if req.Schema.Name == "" || len(req.Schema.Definition) == 0 {
		return nil, errors.New("llm: request has no schema")
	}
	body, err := c.requestBody(req)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		content, err := c.attempt(ctx, body)
		if err != nil {
			return nil, err
		}
		out, verr := validateOutput(content, req.Validate)
		if verr == nil {
			return out, nil
		}
		if attempt >= maxRetries {
			return nil, verr
		}
	}
}

// validateOutput requires a JSON object; the error never quotes the output.
func validateOutput(content json.RawMessage, validate func(json.RawMessage) error) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: not a JSON object", ErrInvalidOutput)
	}
	if validate != nil {
		if err := validate(trimmed); err != nil {
			return nil, fmt.Errorf("%w: rejected by validation", ErrInvalidOutput)
		}
	}
	return trimmed, nil
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c *Client) requestBody(req Request) ([]byte, error) {
	messages := make([]chatMessage, 0, 2)
	if req.System != "" {
		messages = append(messages, chatMessage{Role: "system", Content: req.System})
	}
	messages = append(messages, chatMessage{Role: "user", Content: req.Input})
	data, err := json.Marshal(map[string]any{
		"model":    c.model,
		"messages": messages,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   req.Schema.Name,
				"strict": true,
				"schema": req.Schema.Definition,
			},
		},
	})
	if err != nil {
		return nil, errors.New("llm: encoding request body")
	}
	return data, nil
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

func (c *Client) attempt(ctx context.Context, body []byte) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("llm: creating request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		// The *url.Error would carry the URL; keep only the cause kind.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("llm: calling endpoint: %w", ctxErr)
		}
		return nil, errors.New("llm: calling endpoint failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{StatusCode: resp.StatusCode}
	}

	var cr chatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&cr); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("llm: reading response: %w", ctxErr)
		}
		return nil, errors.New("llm: malformed response from endpoint")
	}
	if len(cr.Choices) == 0 {
		return nil, errors.New("llm: response has no choices")
	}
	choice := cr.Choices[0]
	switch {
	case choice.Message.Refusal != nil && *choice.Message.Refusal != "":
		return nil, ErrRefused
	case choice.FinishReason == "content_filter":
		return nil, ErrRefused
	case choice.FinishReason == "length":
		return nil, ErrTruncated
	case choice.Message.Content == nil:
		return json.RawMessage{}, nil
	}
	return json.RawMessage(*choice.Message.Content), nil
}
