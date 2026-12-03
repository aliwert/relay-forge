package observability

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	registry         *prometheus.Registry
	httpRequests     *prometheus.CounterVec
	httpDuration     *prometheus.HistogramVec
	eventsIngested   *prometheus.CounterVec
	deliveryAttempts *prometheus.CounterVec
	deliveryLatency  *prometheus.HistogramVec
	retriesScheduled *prometheus.CounterVec
	workerClaims     *prometheus.CounterVec
	workerRecoveries *prometheus.CounterVec
	workerPolls      *prometheus.CounterVec
	workerInFlight   prometheus.Gauge
}

func NewMetrics() *Metrics {
	registry := prometheus.NewRegistry()
	m := &Metrics{
		registry: registry,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_http_requests_total",
			Help: "HTTP requests handled by the service.",
		}, []string{"method", "route", "status_class"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "relayforge_http_request_duration_seconds",
			Help:    "HTTP request duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		eventsIngested: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_events_ingested_total",
			Help: "Event ingestion attempts by outcome.",
		}, []string{"result"}),
		deliveryAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_delivery_attempts_total",
			Help: "Delivery attempts by final state and error code.",
		}, []string{"state", "error_code"}),
		deliveryLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "relayforge_delivery_attempt_duration_seconds",
			Help:    "Outbound delivery attempt duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"state"}),
		retriesScheduled: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_retries_scheduled_total",
			Help: "Retries scheduled by error code.",
		}, []string{"error_code"}),
		workerClaims: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_worker_claims_total",
			Help: "Delivery claim attempts by result.",
		}, []string{"result"}),
		workerRecoveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_worker_recoveries_total",
			Help: "Expired lease recovery attempts by result.",
		}, []string{"result"}),
		workerPolls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relayforge_worker_polls_total",
			Help: "Worker poll cycles by result.",
		}, []string{"result"}),
		workerInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "relayforge_worker_in_flight",
			Help: "Number of deliveries currently being processed by this worker.",
		}),
	}
	registry.MustRegister(
		m.httpRequests, m.httpDuration, m.eventsIngested, m.deliveryAttempts,
		m.deliveryLatency, m.retriesScheduled, m.workerClaims, m.workerRecoveries,
		m.workerPolls, m.workerInFlight,
	)
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *Metrics) RegisterQueueCollector(store QueueStore, timeout time.Duration) {
	m.registry.MustRegister(NewQueueCollector(store, timeout))
}

func (m *Metrics) ObserveHTTP(method, route string, status int, duration time.Duration) {
	m.httpRequests.WithLabelValues(method, route, statusClass(status)).Inc()
	m.httpDuration.WithLabelValues(method, route).Observe(duration.Seconds())
}

func (m *Metrics) ObserveEvent(result string) {
	m.eventsIngested.WithLabelValues(result).Inc()
}

func (m *Metrics) ObserveAttempt(state, errorCode string, duration time.Duration) {
	if errorCode == "" {
		errorCode = "none"
	}
	m.deliveryAttempts.WithLabelValues(state, errorCode).Inc()
	m.deliveryLatency.WithLabelValues(state).Observe(duration.Seconds())
}

func (m *Metrics) ObserveRetry(errorCode string) {
	if errorCode == "" {
		errorCode = "none"
	}
	m.retriesScheduled.WithLabelValues(errorCode).Inc()
}

func (m *Metrics) ObserveClaim(result string) {
	m.workerClaims.WithLabelValues(result).Inc()
}

func (m *Metrics) ObserveRecovery(result string) {
	m.workerRecoveries.WithLabelValues(result).Inc()
}

func (m *Metrics) ObservePoll(result string) {
	m.workerPolls.WithLabelValues(result).Inc()
}

func (m *Metrics) SetInFlight(count int) {
	m.workerInFlight.Set(float64(count))
}

func statusClass(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500:
		return "5xx"
	default:
		return "unknown"
	}
}
