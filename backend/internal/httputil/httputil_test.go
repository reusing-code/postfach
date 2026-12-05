package httputil

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reusing-code/postfach/backend/internal/db"
)

func jsonRequest(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
}

func TestReadJSON_RefusesBodyOverLimit(t *testing.T) {
	big := `{"name":"` + strings.Repeat("a", MaxJSONBytes) + `"}`
	var v struct{ Name string }
	err := ReadJSON(jsonRequest(big), &v)
	if !IsTooLarge(err) {
		t.Fatalf("err = %v, want a too-large error", err)
	}

	rec := httptest.NewRecorder()
	BodyError(slog.New(slog.DiscardHandler), rec, err, "invalid request body")
	var resp map[string]string
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if rec.Code != http.StatusRequestEntityTooLarge || resp["code"] != "body_too_large" {
		t.Errorf("response = %d %v", rec.Code, resp)
	}
}

func TestReadJSON_AcceptsBodyWithinLimit(t *testing.T) {
	var v struct{ Name string }
	if err := ReadJSON(jsonRequest(`{"name":"`+strings.Repeat("a", MaxJSONBytes-100)+`"}`), &v); err != nil {
		t.Fatalf("err = %v", err)
	}
	if err := ReadJSONLimit(jsonRequest(`{"name":"abcdef"}`), &v, 8); !IsTooLarge(err) {
		t.Errorf("custom limit: err = %v", err)
	}
}

func TestBodyError_OtherErrorsAreBadRequest(t *testing.T) {
	var v struct{ Name string }
	err := ReadJSON(jsonRequest(`{"other":1}`), &v)
	rec := httptest.NewRecorder()
	BodyError(slog.New(slog.DiscardHandler), rec, err, "invalid request body")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid request body") {
		t.Errorf("response = %d %s", rec.Code, rec.Body.String())
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(slog.New(slog.DiscardHandler), rec, http.StatusConflict, "backup_running", "a backup is running")
	var resp map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || resp["code"] != "backup_running" || resp["error"] != "a backup is running" {
		t.Errorf("response = %d %v", rec.Code, resp)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
}

func TestStoreError(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("account: %w", db.ErrNotFound), http.StatusNotFound, "not_found"},
		{db.ErrConflict, http.StatusConflict, "conflict"},
		{errors.New("disk full"), http.StatusInternalServerError, "internal_error"},
	} {
		rec := httptest.NewRecorder()
		StoreError(logger, rec, tt.err)
		var resp map[string]string
		_ = json.NewDecoder(rec.Body).Decode(&resp)
		if rec.Code != tt.status || resp["code"] != tt.code {
			t.Errorf("%v: %d %v", tt.err, rec.Code, resp)
		}
		if strings.Contains(rec.Body.String(), "disk full") {
			t.Error("internal error text leaked")
		}
	}
}
