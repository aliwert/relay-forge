package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/observability"
)

func testServer(readiness Readiness) *Server {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.HTTPConfig{
		Addr:              "127.0.0.1:0",
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       time.Second,
		WriteTimeout:      time.Second,
		IdleTimeout:       time.Second,
		ShutdownTimeout:   time.Second,
		ReadinessTimeout:  time.Second,
	}
	return NewServer(cfg, logger, readiness)
}

func TestHealthEndpoints(t *testing.T) {
	server := testServer(ReadinessFunc(func(context.Context) error { return nil }))

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if recorder.Code != http.StatusOK {
		t.Errorf("live status = %d, want 200", recorder.Code)
	}
	assertHealthBody(t, recorder.Body.String(), "ok")
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache-control = %q, want no-store", recorder.Header().Get("Cache-Control"))
	}
	if recorder.Header().Get("X-Request-ID") == "" {
		t.Error("missing X-Request-ID header")
	}

	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if recorder.Code != http.StatusOK {
		t.Errorf("ready status = %d, want 200", recorder.Code)
	}
	assertHealthBody(t, recorder.Body.String(), "ok")
}

func TestReadinessFailureDoesNotLeakError(t *testing.T) {
	server := testServer(ReadinessFunc(func(context.Context) error {
		return errors.New("secret database host:5432 refused")
	}))

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("ready status = %d, want 503", recorder.Code)
	}
	assertHealthBody(t, recorder.Body.String(), "not_ready")
	if strings.Contains(recorder.Body.String(), "secret database host") {
		t.Errorf("readiness response leaked internal error: %s", recorder.Body.String())
	}
}

func TestServeWaitsForInFlightRequestOnShutdown(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := testServer(ReadinessFunc(func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- server.Serve(ctx, listener)
	}()

	type responseResult struct {
		status int
		body   string
		err    error
	}
	responseDone := make(chan responseResult, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String() + "/health/ready")
		if err != nil {
			responseDone <- responseResult{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		responseDone <- responseResult{status: response.StatusCode, body: string(body), err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request never reached readiness check")
	}

	cancel()
	select {
	case err := <-serveDone:
		t.Fatalf("Serve returned before in-flight request finished: %v", err)
	default:
	}

	close(release)
	select {
	case result := <-responseDone:
		if result.err != nil {
			t.Fatalf("in-flight request: %v", result.err)
		}
		if result.status != http.StatusOK {
			t.Fatalf("in-flight status = %d, want 200", result.status)
		}
		assertHealthBody(t, result.body, "ok")
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request did not finish")
	}
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not shut down")
	}
}

func assertHealthBody(t *testing.T, body, want string) {
	t.Helper()
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode health body %q: %v", body, err)
	}
	if payload.Status != want {
		t.Errorf("status = %q, want %q", payload.Status, want)
	}
}

func TestHealthIncludesMode(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := NewServerWithOptions(testConfig(), logger,
		ReadinessFunc(func(context.Context) error { return nil }), ServerOptions{Mode: "api"})
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("live status = %d", recorder.Code)
	}
	assertHealthBody(t, recorder.Body.String(), "ok")
	if !strings.Contains(recorder.Body.String(), "api") {
		t.Errorf("health body missing mode: %s", recorder.Body.String())
	}
}

func TestMetricsEndpointRequiresTokenAndHidesSecrets(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := observability.NewMetrics()
	metrics.ObserveEvent("accepted")
	server := NewServerWithOptions(testConfig(), logger,
		ReadinessFunc(func(context.Context) error { return nil }),
		ServerOptions{Metrics: metrics, MetricsToken: "metrics-secret-value", Mode: "api"})

	unauthorized := httptest.NewRecorder()
	server.Handler().ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized metrics status = %d", unauthorized.Code)
	}

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	request.Header.Set("Authorization", "Bearer metrics-secret-value")
	authorized := httptest.NewRecorder()
	server.Handler().ServeHTTP(authorized, request)
	if authorized.Code != http.StatusOK {
		t.Fatalf("authorized metrics status = %d", authorized.Code)
	}
	if !strings.Contains(authorized.Body.String(), "relayforge_events_ingested_total") {
		t.Errorf("scrape missing event metric: %s", authorized.Body.String())
	}
	if strings.Contains(authorized.Body.String(), "metrics-secret-value") {
		t.Errorf("metrics scrape leaked token: %s", authorized.Body.String())
	}
}

func TestSuccessResponsesAreNotCacheable(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeJSON(recorder, http.StatusCreated, map[string]string{"signing_secret": "shown-once"})
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache-control = %q, want no-store", recorder.Header().Get("Cache-Control"))
	}
	if strings.Contains(recorder.Body.String(), "shown-once") == false {
		t.Error("test response body unexpectedly empty")
	}
}

func testConfig() config.HTTPConfig {
	return config.HTTPConfig{
		Addr:              "127.0.0.1:0",
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       time.Second,
		WriteTimeout:      time.Second,
		IdleTimeout:       time.Second,
		ShutdownTimeout:   time.Second,
		ReadinessTimeout:  time.Second,
	}
}
