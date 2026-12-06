package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const canary = "canary-secret-text"

var testSchema = Schema{Name: "answer", Definition: json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}`)}

func completion(content string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": "stop"}}})
	return string(b)
}

func newClient(t *testing.T, h http.HandlerFunc, apiKey string, timeout time.Duration) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(Config{BaseURL: srv.URL + "/v1/", Model: "m", APIKey: apiKey, Timeout: timeout})
}

func TestRequestShape(t *testing.T) {
	var gotPath, gotAuth string
	var body map[string]any
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, completion(`{"a":"x"}`))
	}, "key-1", time.Second)
	out, err := c.Extract(t.Context(), Request{System: "sys", Input: "in", Schema: testSchema})
	if err != nil || string(out) != `{"a":"x"}` {
		t.Fatalf("out = %s, %v", out, err)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer key-1" {
		t.Errorf("path %q auth %q", gotPath, gotAuth)
	}
	if body["model"] != "m" {
		t.Errorf("model = %v", body["model"])
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || msgs[1].(map[string]any)["content"] != "in" {
		t.Errorf("messages = %v", msgs)
	}
	rf := body["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["strict"] != true || js["name"] != "answer" || js["schema"] == nil {
		t.Errorf("response_format = %v", rf)
	}
}

func TestNoAuthorizationWithoutKey(t *testing.T) {
	var has bool
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, has = r.Header["Authorization"]
		io.WriteString(w, completion(`{"a":"x"}`))
	}, "", time.Second)
	if _, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema}); err != nil || has {
		t.Errorf("err %v, authorization sent: %v", err, has)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, "", 50*time.Millisecond)
	defer close(release)
	_, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Extract(ctx, Request{Input: "in", Schema: testSchema}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel err = %v", err)
	}
}

func TestInvalidOutputIsRetriedOnce(t *testing.T) {
	var calls atomic.Int32
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		io.WriteString(w, completion("not json "+canary))
	}, "", time.Second)
	_, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema})
	if !errors.Is(err, ErrInvalidOutput) || calls.Load() != 2 || strings.Contains(err.Error(), canary) {
		t.Errorf("err %v after %d calls", err, calls.Load())
	}

	calls.Store(0)
	c = newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, completion("[1]"))
			return
		}
		io.WriteString(w, completion(` {"a":"y"} `))
	}, "", time.Second)
	out, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema})
	if err != nil || string(out) != `{"a":"y"}` || calls.Load() != 2 {
		t.Errorf("out %s err %v calls %d", out, err, calls.Load())
	}
}

func TestValidateFailureIsRetried(t *testing.T) {
	var calls atomic.Int32
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, completion(`{"a":"bad"}`))
			return
		}
		io.WriteString(w, completion(`{"a":"good"}`))
	}, "", time.Second)
	validate := func(raw json.RawMessage) error {
		if strings.Contains(string(raw), "bad") {
			return errors.New("bad " + canary)
		}
		return nil
	}
	out, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema, Validate: validate})
	if err != nil || string(out) != `{"a":"good"}` {
		t.Fatalf("out %s err %v", out, err)
	}
	calls.Store(-10)
	_, err = c.Extract(t.Context(), Request{Input: "in", Schema: testSchema, Validate: func(json.RawMessage) error { return errors.New(canary) }})
	if !errors.Is(err, ErrInvalidOutput) || strings.Contains(err.Error(), canary) {
		t.Errorf("err = %v", err)
	}
}

func TestAPIErrorCarriesOnlyTheStatus(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusUnauthorized} {
		c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"`+canary+`"}}`)
		}, "", time.Second)
		_, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status || strings.Contains(err.Error(), canary) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}

func TestRefusalAndTruncation(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"refusal":        {`{"choices":[{"message":{"refusal":"no"},"finish_reason":"stop"}]}`, ErrRefused},
		"content filter": {`{"choices":[{"message":{"content":"x"},"finish_reason":"content_filter"}]}`, ErrRefused},
		"truncated":      {`{"choices":[{"message":{"content":"{"},"finish_reason":"length"}]}`, ErrTruncated},
	} {
		c := newClient(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, tc.body) }, "", time.Second)
		if _, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema}); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestTransportErrorHasNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c := NewClient(Config{BaseURL: url + "/" + canary, Model: "m", Timeout: time.Second})
	_, err := c.Extract(t.Context(), Request{Input: "in", Schema: testSchema})
	if err == nil || strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), url) {
		t.Errorf("err = %v", err)
	}
}

func TestRequestNeedsASchema(t *testing.T) {
	c := NewClient(Config{BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: time.Second})
	if _, err := c.Extract(t.Context(), Request{Input: "in"}); err == nil {
		t.Error("request without schema accepted")
	}
}

func TestDisabled(t *testing.T) {
	ex := New(Config{})
	if ex.Enabled() {
		t.Error("Enabled() with no base URL")
	}
	if _, err := ex.Extract(t.Context(), Request{}); !errors.Is(err, ErrDisabled) {
		t.Errorf("err = %v", err)
	}
	if !New(Config{BaseURL: "http://x", Model: "m", Timeout: time.Second}).Enabled() {
		t.Error("not enabled with a base URL")
	}
}
