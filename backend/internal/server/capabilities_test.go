package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/llm/llmtest"
)

func TestCapabilities(t *testing.T) {
	for name, tc := range map[string]struct {
		opts []testOption
		want bool
	}{
		"default":        {nil, false},
		"disabled fake":  {[]testOption{withServer(WithLLM(&llmtest.Fake{Disabled: true}))}, false},
		"enabled fake":   {[]testOption{withServer(WithLLM(llmtest.New()))}, true},
		"configured URL": {[]testOption{withConfig(func(c *config.Config) { c.LLMBaseURL, c.LLMModel = "http://127.0.0.1:1", "m" })}, true},
	} {
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t, append([]testOption{withConfig(func(c *config.Config) { c.Registration = config.RegistrationOpen })}, tc.opts...)...)
			_, token := a.register(t, "max@example.com")
			rec := a.request(t, http.MethodGet, "/api/v1/capabilities", token, "")
			expectStatus(t, rec, http.StatusOK)
			var got Capabilities
			decode(t, rec, &got)
			if got.LLM != tc.want {
				t.Errorf("llm = %v, want %v", got.LLM, tc.want)
			}
			expectStatus(t, a.request(t, http.MethodGet, "/api/v1/capabilities", "", ""), http.StatusUnauthorized)
		})
	}
}

func TestStartupLogsLLMStateWithoutConfiguration(t *testing.T) {
	const urlCanary, keyCanary = "http://canary-llm-host.invalid/v1", "canary-llm-key"
	logs, logger := captureLogs()
	newTestApp(t, withLogger(logger), withConfig(func(c *config.Config) {
		c.LLMBaseURL, c.LLMModel, c.LLMAPIKey = urlCanary, "canary-llm-model", keyCanary
	}))
	out := logs.String()
	if !strings.Contains(out, "llm enabled") {
		t.Errorf("no startup line:\n%s", out)
	}
	for _, c := range []string{"canary-llm-host", keyCanary, "canary-llm-model"} {
		if strings.Contains(out, c) {
			t.Errorf("logs contain %q:\n%s", c, out)
		}
	}

	logs, logger = captureLogs()
	newTestApp(t, withLogger(logger))
	if !strings.Contains(logs.String(), "llm disabled") {
		t.Errorf("no startup line:\n%s", logs)
	}
}
