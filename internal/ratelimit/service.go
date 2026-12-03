package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	BucketEvents  = "events"
	BucketReplays = "replays"
)

var ErrStore = errors.New("rate limit store failed")

type Store interface {
	IncrementRateLimit(ctx context.Context, tenantID, bucket string, window time.Time) (int, error)
}

type Service struct {
	store Store
	now   func() time.Time
}

func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

func (s *Service) Allow(ctx context.Context, tenantID, bucket string, limit int) (bool, error) {
	if limit < 1 {
		return false, errors.New("rate limit must be at least 1")
	}
	window := s.now().UTC().Truncate(time.Minute)
	count, err := s.store.IncrementRateLimit(ctx, tenantID, bucket, window)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrStore, err)
	}
	return count <= limit, nil
}
