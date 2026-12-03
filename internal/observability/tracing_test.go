package observability

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestConfigureTracingDisabled(t *testing.T) {
	shutdown, err := ConfigureTracing(false, "relayforge", "test", &bytes.Buffer{})
	if err != nil {
		t.Fatalf("ConfigureTracing: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestConfigureTracingEnabledExportsSpans(t *testing.T) {
	previous := otel.GetTracerProvider()
	defer otel.SetTracerProvider(previous)

	var output bytes.Buffer
	shutdown, err := ConfigureTracing(true, "relayforge", "test", &output)
	if err != nil {
		t.Fatalf("ConfigureTracing: %v", err)
	}
	_, span := Tracer("relayforge/test").Start(context.Background(), "unit.span")
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if !strings.Contains(output.String(), "unit.span") {
		t.Errorf("exported spans = %q, want unit.span", output.String())
	}
}

func TestRequestLoggingPropagatesTraceContext(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer otel.SetTracerProvider(previous)

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	handler := RequestLogging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/v1/events", nil)
	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: trace.FlagsSampled,
	})
	propagation.TraceContext{}.Inject(trace.ContextWithSpanContext(context.Background(), remote),
		propagation.HeaderCarrier(req.Header))

	handler.ServeHTTP(httptest.NewRecorder(), req)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	if spans[0].SpanContext().TraceID() != remote.TraceID() {
		t.Errorf("span trace id = %s, want %s", spans[0].SpanContext().TraceID(), remote.TraceID())
	}
	if !strings.Contains(logs.String(), remote.TraceID().String()) {
		t.Errorf("log output missing trace id: %s", logs.String())
	}
	if strings.Contains(logs.String(), "Authorization") {
		t.Errorf("log output contains authorization header: %s", logs.String())
	}
}
