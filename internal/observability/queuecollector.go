package observability

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type QueueStats struct {
	DueCount    int
	LeasedCount int
	AgeSeconds  float64
}

type QueueStore interface {
	QueueStats(ctx context.Context) (QueueStats, error)
}

type QueueCollector struct {
	store   QueueStore
	timeout time.Duration
	depth   *prometheus.Desc
	age     *prometheus.Desc
	leased  *prometheus.Desc
}

func NewQueueCollector(store QueueStore, timeout time.Duration) *QueueCollector {
	return &QueueCollector{
		store:   store,
		timeout: timeout,
		depth: prometheus.NewDesc(
			"relayforge_queue_depth",
			"Number of deliveries due for an attempt.", nil, nil),
		age: prometheus.NewDesc(
			"relayforge_queue_oldest_age_seconds",
			"Age of the oldest due delivery in seconds.", nil, nil),
		leased: prometheus.NewDesc(
			"relayforge_queue_leased",
			"Number of deliveries currently under an active lease.", nil, nil),
	}
}

func (c *QueueCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.depth
	ch <- c.age
	ch <- c.leased
}

func (c *QueueCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	stats, err := c.store.QueueStats(ctx)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.depth, prometheus.GaugeValue, float64(stats.DueCount))
	ch <- prometheus.MustNewConstMetric(c.age, prometheus.GaugeValue, stats.AgeSeconds)
	ch <- prometheus.MustNewConstMetric(c.leased, prometheus.GaugeValue, float64(stats.LeasedCount))
}
