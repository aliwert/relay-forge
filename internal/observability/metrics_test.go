package observability

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

type fakeQueueStore struct {
	stats QueueStats
	err   error
}

func (s fakeQueueStore) QueueStats(context.Context) (QueueStats, error) {
	return s.stats, s.err
}

func TestMetricsRecordScrapeAndNoSecrets(t *testing.T) {
	m := NewMetrics()
	m.ObserveHTTP("POST", "/v1/events", 202, 10*time.Millisecond)
	if got := testutil.ToFloat64(m.httpRequests.WithLabelValues("POST", "/v1/events", "2xx")); got != 1 {
		t.Errorf("http requests = %v, want 1", got)
	}
	m.ObserveEvent("accepted")
	m.ObserveAttempt("retry_wait", "timeout", 20*time.Millisecond)
	m.ObserveRetry("timeout")
	m.ObserveClaim("claimed")
	m.ObserveRecovery("ok")
	m.ObservePoll("empty")
	m.SetInFlight(3)

	if got := testutil.ToFloat64(m.eventsIngested.WithLabelValues("accepted")); got != 1 {
		t.Errorf("events = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.deliveryAttempts.WithLabelValues("retry_wait", "timeout")); got != 1 {
		t.Errorf("attempts = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.retriesScheduled.WithLabelValues("timeout")); got != 1 {
		t.Errorf("retries = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.workerInFlight); got != 3 {
		t.Errorf("in-flight = %v, want 3", got)
	}

	recorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", recorder.Code)
	}
	for _, name := range []string{
		"relayforge_http_requests_total",
		"relayforge_events_ingested_total",
		"relayforge_delivery_attempts_total",
		"relayforge_retries_scheduled_total",
		"relayforge_worker_in_flight",
	} {
		if !strings.Contains(recorder.Body.String(), name) {
			t.Errorf("scrape missing %s", name)
		}
	}
	if strings.Contains(recorder.Body.String(), "super-secret-value") {
		t.Error("scrape leaked a secret value")
	}
}

func TestQueueCollector(t *testing.T) {
	collector := NewQueueCollector(fakeQueueStore{stats: QueueStats{DueCount: 4, LeasedCount: 2, AgeSeconds: 12.5}}, time.Second)
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("Register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	values := map[string]float64{}
	for _, family := range families {
		if len(family.Metric) > 0 && family.Metric[0].Gauge != nil {
			values[family.GetName()] = family.Metric[0].Gauge.GetValue()
		}
	}
	if values["relayforge_queue_depth"] != 4 || values["relayforge_queue_leased"] != 2 || values["relayforge_queue_oldest_age_seconds"] != 12.5 {
		t.Errorf("queue metrics = %v", values)
	}

	failing := NewQueueCollector(fakeQueueStore{err: errors.New("db down")}, time.Second)
	registry = prometheus.NewRegistry()
	if err := registry.Register(failing); err != nil {
		t.Fatalf("Register failing collector: %v", err)
	}
	if _, err := registry.Gather(); err != nil {
		t.Errorf("failing collector should not fail Gather: %v", err)
	}
}

func TestStatusClass(t *testing.T) {
	tests := map[int]string{200: "2xx", 302: "3xx", 404: "4xx", 503: "5xx", 0: "unknown"}
	for status, want := range tests {
		if got := statusClass(status); got != want {
			t.Errorf("statusClass(%d) = %q, want %q", status, got, want)
		}
	}
}

func TestRouteLabelIsBounded(t *testing.T) {
	if got := routeLabel("/v1/events/1234"); got != "/v1/events/{id}" {
		t.Errorf("route = %q", got)
	}
	if got := routeLabel("/v1/deliveries/1234/attempts"); got != "/v1/deliveries/{id}/attempts" {
		t.Errorf("route = %q", got)
	}
	if got := routeLabel("/v1/unknown/abc"); got != "unmatched" {
		t.Errorf("route = %q", got)
	}
}
