package observability

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const RequestIDHeader = "X-Request-ID"

func RequestLogging(logger *slog.Logger, metrics ...*Metrics) func(http.Handler) http.Handler {
	var m *Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID, err := resolveRequestID(r)
			if err != nil {
				logger.ErrorContext(r.Context(), "generate request id", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}

			w.Header().Set(RequestIDHeader, requestID)
			route := routeLabel(r.URL.Path)
			ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			ctx, span := Tracer("relayforge/http").Start(ctx, r.Method+" "+route,
				trace.WithAttributes(
					attribute.String("http.method", r.Method),
					attribute.String("http.route", route),
					attribute.String("request.id", requestID),
				))
			defer span.End()
			r = r.WithContext(ctx)
			otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(w.Header()))

			recorder := &statusRecorder{ResponseWriter: w}
			start := time.Now()
			next.ServeHTTP(recorder, r)

			status := recorder.status
			if status == 0 {
				status = http.StatusOK
			}
			if status >= 500 {
				span.SetStatus(codes.Error, "server error")
			}
			span.SetAttributes(attribute.Int("http.status_code", status))

			fields := []any{
				"request_id", requestID,
				"method", r.Method,
				"path", r.URL.Path,
				"route", route,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
			}
			if spanContext := span.SpanContext(); spanContext.IsValid() {
				fields = append(fields, "trace_id", spanContext.TraceID().String(), "span_id", spanContext.SpanID().String())
			}
			logger.InfoContext(ctx, "http request", fields...)

			if m != nil {
				m.ObserveHTTP(r.Method, route, status, time.Since(start))
			}
		})
	}
}

func routeLabel(path string) string {
	switch {
	case path == "/health/live", path == "/health/ready":
		return path
	case path == "/metrics":
		return "/metrics"
	case path == "/v1/tenants", path == "/v1/events", path == "/v1/endpoints", path == "/v1/deliveries", path == "/v1/api-keys":
		return path
	case strings.HasPrefix(path, "/v1/endpoints/"):
		if strings.HasSuffix(path, "/rotate-secret") {
			return "/v1/endpoints/{id}/rotate-secret"
		}
		return "/v1/endpoints/{id}"
	case strings.HasPrefix(path, "/v1/events/"):
		return "/v1/events/{id}"
	case strings.HasPrefix(path, "/v1/deliveries/"):
		if strings.HasSuffix(path, "/attempts") {
			return "/v1/deliveries/{id}/attempts"
		}
		if strings.HasSuffix(path, "/replay") {
			return "/v1/deliveries/{id}/replay"
		}
		return "/v1/deliveries/{id}"
	case strings.HasPrefix(path, "/v1/api-keys/"):
		return "/v1/api-keys/{id}/revoke"
	default:
		return "unmatched"
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func resolveRequestID(r *http.Request) (string, error) {
	incoming := strings.TrimSpace(r.Header.Get(RequestIDHeader))
	if isValidRequestID(incoming) {
		return incoming, nil
	}

	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func isValidRequestID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '-' || char == '_' || char == '.' || char == ':':
		default:
			return false
		}
	}
	return true
}
