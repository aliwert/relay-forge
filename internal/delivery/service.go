package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/aliwert/relay-forge/internal/events"
)

type Claim struct {
	DeliveryID              string
	TenantID                string
	EventID                 string
	EndpointID              string
	EventType               string
	Payload                 []byte
	EndpointURL             string
	SigningSecretCiphertext []byte
	SigningSecretVersion    int
	AttemptNumber           int
	LeaseOwner              string
	LeaseToken              string
	LeaseExpiresAt          time.Time
}

type Attempt struct {
	ID            string
	DeliveryID    string
	AttemptNumber int
	Outcome       string
	StatusCode    int
	ErrorCode     string
	Excerpt       string
	StartedAt     time.Time
	FinishedAt    time.Time
	DurationMS    int64
}

type DeliveryView struct {
	ID               string
	TenantID         string
	EventID          string
	EndpointID       string
	State            string
	ReplayGeneration int
	ReplayOf         string
}

type ReplayResult struct {
	DeliveryID string
	Generation int
}

type Store interface {
	ClaimDue(ctx context.Context, owner string, leaseDuration time.Duration, now time.Time, limit int) ([]Claim, error)
	Finalize(ctx context.Context, tenantID, deliveryID, leaseToken, state string, nextAttemptAt time.Time, outcome Outcome, now time.Time) error
	RecoverExpired(ctx context.Context, now time.Time, limit int) error
	GetDeliveryView(ctx context.Context, tenantID, id string) (DeliveryView, error)
	Replay(ctx context.Context, tenantID, id, replayedByKeyID string, now time.Time) (ReplayResult, error)
	ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]Attempt, bool, error)
}

type Metrics interface {
	ObserveAttempt(state, errorCode string, duration time.Duration)
	ObserveRetry(errorCode string)
}

type Service struct {
	store      Store
	maxExcerpt int64
	policy     RetryPolicy
	now        func() time.Time
	metrics    Metrics
}

func NewService(store Store, maxExcerpt int64, policy RetryPolicy, metrics ...Metrics) *Service {
	service := &Service{store: store, maxExcerpt: maxExcerpt, policy: policy, now: time.Now}
	if len(metrics) > 0 {
		service.metrics = metrics[0]
	}
	return service
}

func (s *Service) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) ([]Claim, error) {
	claims, err := s.store.ClaimDue(ctx, owner, leaseDuration, s.now().UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("claim deliveries: %w", err)
	}
	return claims, nil
}

func (s *Service) Finalize(ctx context.Context, tenantID, deliveryID, leaseToken string, attemptNumber int, outcome Outcome) error {
	state, nextAttemptAt := s.policy.Plan(outcome, attemptNumber)
	if !ValidTransition(StateLeased, state) {
		return ErrInvalidTransition
	}
	if int64(len(outcome.ResponseExcerpt)) > s.maxExcerpt {
		outcome.ResponseExcerpt = outcome.ResponseExcerpt[:s.maxExcerpt]
	}
	if err := s.store.Finalize(ctx, tenantID, deliveryID, leaseToken, state, nextAttemptAt, outcome, s.now().UTC()); err != nil {
		return fmt.Errorf("finalize delivery: %w", err)
	}
	if s.metrics != nil {
		s.metrics.ObserveAttempt(state, outcome.ErrorCode, outcome.Duration)
		if state == StateRetryWait {
			s.metrics.ObserveRetry(outcome.ErrorCode)
		}
	}
	return nil
}

func (s *Service) RecoverExpired(ctx context.Context, limit int) error {
	if err := s.store.RecoverExpired(ctx, s.now().UTC(), limit); err != nil {
		return fmt.Errorf("recover expired leases: %w", err)
	}
	return nil
}

func (s *Service) Replay(ctx context.Context, tenantID, deliveryID, replayedByKeyID string) (ReplayResult, error) {
	view, err := s.store.GetDeliveryView(ctx, tenantID, deliveryID)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("get delivery: %w", err)
	}
	if view.State != StateDelivered && view.State != StateDeadLettered {
		return ReplayResult{}, ErrInvalidState
	}
	result, err := s.store.Replay(ctx, tenantID, deliveryID, replayedByKeyID, s.now().UTC())
	if err != nil {
		return ReplayResult{}, fmt.Errorf("replay delivery: %w", err)
	}
	return result, nil
}

func (s *Service) ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]Attempt, bool, error) {
	attempts, hasMore, err := s.store.ListAttempts(ctx, tenantID, deliveryID, cursor, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list attempts: %w", err)
	}
	return attempts, hasMore, nil
}
