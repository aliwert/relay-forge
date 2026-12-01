package observability

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestLoggingGeneratesRequestID(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	handler := RequestLogging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(RequestIDHeader) != "bad\nid" {
			t.Errorf("handler saw mutated request header: %q", r.Header.Get(RequestIDHeader))
		}
		w.WriteHeader(http.StatusCreated)
	}))

	request := httptest.NewRequest(http.MethodPost, "/v1/events", nil)
	request.Header.Set(RequestIDHeader, "bad\nid")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	id := recorder.Header().Get(RequestIDHeader)
	if len(id) != 32 {
		t.Errorf("request id = %q, want 32 hex characters", id)
	}
	if recorder.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201", recorder.Code)
	}
	for _, fragment := range []string{`"request_id":"` + id + `"`, `"status":201`, `"path":"/v1/events"`} {
		if !strings.Contains(logs.String(), fragment) {
			t.Errorf("log output missing %s: %s", fragment, logs.String())
		}
	}
}

func TestRequestLoggingPreservesValidRequestID(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	handler := RequestLogging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	request := httptest.NewRequest(http.MethodGet, "/health/live", nil)
	request.Header.Set(RequestIDHeader, "client-123")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if got := recorder.Header().Get(RequestIDHeader); got != "client-123" {
		t.Errorf("request id = %q, want client-123", got)
	}
	if recorder.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", recorder.Code)
	}
	if !strings.Contains(logs.String(), `"status":204`) {
		t.Errorf("log output missing status: %s", logs.String())
	}
}
