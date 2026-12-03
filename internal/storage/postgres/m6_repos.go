package postgres

import (
	"context"
	"fmt"

	"github.com/aliwert/relay-forge/internal/observability"
)

func (s *Store) QueueStats(ctx context.Context) (stats observability.QueueStats, err error) {
	ctx, span := startDBSpan(ctx, "db.queue_stats")
	defer func() { endDBSpan(span, err) }()

	err = s.pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE state IN ('pending', 'retry_wait'))::int,
			count(*) FILTER (WHERE state = 'leased')::int,
			COALESCE(EXTRACT(EPOCH FROM (
			    now() - min(next_attempt_at) FILTER (WHERE state IN ('pending', 'retry_wait'))
			)), 0)
		FROM deliveries`).Scan(&stats.DueCount, &stats.LeasedCount, &stats.AgeSeconds)
	if err != nil {
		return observability.QueueStats{}, fmt.Errorf("query queue stats: %w", err)
	}
	return stats, nil
}
