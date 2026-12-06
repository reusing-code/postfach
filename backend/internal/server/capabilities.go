package server

import (
	"net/http"

	"github.com/reusing-code/postfach/backend/internal/httputil"
)

// Capabilities tells the SPA which optional features the server offers.
type Capabilities struct {
	LLM bool `json:"llm"`
}

func (s *Server) capabilities(w http.ResponseWriter, _ *http.Request) {
	httputil.WriteJSON(s.logger, w, http.StatusOK, Capabilities{LLM: s.llm.Enabled()})
}
