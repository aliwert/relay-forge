package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeStore struct {
	counts map[string]int
	err    error
}

func (s *fakeStore) IncrementRateLimit(_ context.Context, tenantID, bucket string, window time.Time) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	key := tenantID + "|" + bucket + "|" + window.Format(time.RFC3339)
	s.counts[key]++
	return s.counts[key], nil
}

func TestAllow(t *testing.T) {
	store := &fakeStore{counts: make(map[string]int)}
	service := NewService(store)
	service.now = func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }

	for i := 0; i < 3; i++ {
		allowed, err := service.Allow(context.Background(), "tenant-a", BucketEvents, 3)
		if err != nil || !allowed {
			t.Fatalf("request %d: allowed = %v, err = %v", i, allowed, err)
		}
	}
	allowed, err := service.Allow(context.Background(), "tenant-a", BucketEvents, 3)
	if err != nil || allowed {
		t.Errorf("over-limit request allowed = %v, err = %v", allowed, err)
	}
	allowed, err = service.Allow(context.Background(), "tenant-b", BucketEvents, 3)
	if err != nil || !allowed {
		t.Errorf("tenant B must have its own bucket: %v, %v", allowed, err)
	}
	allowed, err = service.Allow(context.Background(), "tenant-a", BucketReplays, 1)
	if err != nil || !allowed {
		t.Errorf("replay bucket must be independent: %v, %v", allowed, err)
	}
}

func TestAllowStoreError(t *testing.T) {
	service := NewService(&fakeStore{err: errors.New("db down")})
	allowed, err := service.Allow(context.Background(), "tenant-a", BucketEvents, 5)
	if allowed || !errors.Is(err, ErrStore) {
		t.Errorf("allowed = %v, err = %v; want store error", allowed, err)
	}
}
