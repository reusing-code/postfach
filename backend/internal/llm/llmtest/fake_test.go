package llmtest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/llm"
)

func TestFakeQueue(t *testing.T) {
	boom := errors.New("boom")
	f := New(JSON(map[string]string{"answer": "42"}), Error(boom))

	got, err := f.Extract(t.Context(), llm.Request{Operation: "op", Input: "in"})
	if err != nil || string(got) != `{"answer":"42"}` {
		t.Fatalf("first = %s, %v", got, err)
	}
	if _, err := f.Extract(t.Context(), llm.Request{Input: "second"}); !errors.Is(err, boom) {
		t.Errorf("second err = %v, want boom", err)
	}
	if _, err := f.Extract(t.Context(), llm.Request{}); !errors.Is(err, ErrNoResponse) {
		t.Errorf("third err = %v, want ErrNoResponse", err)
	}
	reqs := f.Requests()
	if len(reqs) != 3 || reqs[0].Operation != "op" || reqs[1].Input != "second" {
		t.Errorf("requests = %+v", reqs)
	}
}

func TestFakeFuncAndDisabled(t *testing.T) {
	f := &Fake{Func: func(req llm.Request) (json.RawMessage, error) {
		return json.RawMessage(`{"answer":"` + req.Input + `"}`), nil
	}}
	got, err := f.Extract(t.Context(), llm.Request{Input: "echo"})
	if err != nil || string(got) != `{"answer":"echo"}` {
		t.Fatalf("got %s, %v", got, err)
	}

	off := &Fake{Disabled: true}
	if off.Enabled() {
		t.Error("Enabled() = true for disabled fake")
	}
	if _, err := off.Extract(t.Context(), llm.Request{}); !errors.Is(err, llm.ErrDisabled) {
		t.Errorf("err = %v, want ErrDisabled", err)
	}
}

func TestFakeHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New(JSON(1)).Extract(ctx, llm.Request{}); !errors.Is(err, context.Canceled) {
		t.Error("cancelled context accepted")
	}
}
