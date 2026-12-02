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

type Store interface {
	ClaimDue(ctx context.Context, owner string, leaseDuration time.Duration, now time.Time, limit int) ([]Claim, error)
	Finalize(ctx context.Context, tenantID, deliveryID, leaseToken string, outcome Outcome, now time.Time) error
	ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]Attempt, bool, error)
}

type Service struct {
	store      Store
	maxExcerpt int64
	now        func() time.Time
}

func NewService(store Store, maxExcerpt int64) *Service {
	return &Service{store: store, maxExcerpt: maxExcerpt, now: time.Now}
}

func (s *Service) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) ([]Claim, error) {
	claims, err := s.store.ClaimDue(ctx, owner, leaseDuration, s.now().UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("claim deliveries: %w", err)
	}
	return claims, nil
}

func (s *Service) Finalize(ctx context.Context, tenantID, deliveryID, leaseToken string, outcome Outcome) error {
	state := StateDeadLettered
	if outcome.Outcome == OutcomeSuccess {
		state = StateDelivered
	}
	if !ValidTransition(StateLeased, state) {
		return ErrInvalidTransition
	}
	if int64(len(outcome.ResponseExcerpt)) > s.maxExcerpt {
		outcome.ResponseExcerpt = outcome.ResponseExcerpt[:s.maxExcerpt]
	}
	if err := s.store.Finalize(ctx, tenantID, deliveryID, leaseToken, outcome, s.now().UTC()); err != nil {
		return fmt.Errorf("finalize delivery: %w", err)
	}
	return nil
}

func (s *Service) ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]Attempt, bool, error) {
	attempts, hasMore, err := s.store.ListAttempts(ctx, tenantID, deliveryID, cursor, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list attempts: %w", err)
	}
	return attempts, hasMore, nil
}
