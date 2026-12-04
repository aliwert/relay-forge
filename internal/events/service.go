package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

type Event struct {
	ID        string
	TenantID  string
	EventType string
	Payload   []byte
	CreatedAt time.Time
}

type Delivery struct {
	ID            string
	TenantID      string
	EventID       string
	EndpointID    string
	State         string
	AttemptCount  int
	NextAttemptAt time.Time
	CreatedAt     time.Time
}

type IngestionResult struct {
	EventID           string
	DeliveriesCreated int
	Replayed          bool
}

type Store interface {
	Ingest(ctx context.Context, tenantID, eventType, idempotencyKey string, requestHash, payload []byte, now time.Time) (IngestionResult, error)
	FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string, requestHash []byte) (IngestionResult, bool, error)
	GetEvent(ctx context.Context, tenantID, id string) (Event, error)
	ListEvents(ctx context.Context, tenantID string, cursor Cursor, limit int) ([]Event, bool, error)
	GetDelivery(ctx context.Context, tenantID, id string) (Delivery, error)
	ListDeliveries(ctx context.Context, tenantID string, cursor Cursor, limit int) ([]Delivery, bool, error)
}

type Service struct {
	store           Store
	maxPayloadBytes int64
}

func NewService(store Store, maxPayloadBytes int64) *Service {
	return &Service{store: store, maxPayloadBytes: maxPayloadBytes}
}

func (s *Service) Ingest(ctx context.Context, tenantID, idempotencyKey, eventType string, data json.RawMessage) (IngestionResult, error) {
	ctx, span := otel.Tracer("relayforge/events").Start(ctx, "events.ingest")
	defer span.End()

	if err := ValidateIdempotencyKey(idempotencyKey); err != nil {
		return IngestionResult{}, err
	}
	canonicalData, err := s.canonical(eventType, data)
	if err != nil {
		return IngestionResult{}, err
	}

	result, err := s.store.Ingest(ctx, tenantID, eventType, idempotencyKey, HashCanonical(eventType, canonicalData), canonicalData, time.Now().UTC())
	if err != nil {
		return IngestionResult{}, fmt.Errorf("ingest event: %w", err)
	}
	span.SetAttributes(
		attribute.String("event.id", result.EventID),
		attribute.Int("deliveries.created", result.DeliveriesCreated),
	)
	return result, nil
}

func (s *Service) Lookup(ctx context.Context, tenantID, idempotencyKey, eventType string, data json.RawMessage) (IngestionResult, bool, error) {
	if err := ValidateIdempotencyKey(idempotencyKey); err != nil {
		return IngestionResult{}, false, err
	}
	canonicalData, err := s.canonical(eventType, data)
	if err != nil {
		return IngestionResult{}, false, err
	}
	result, found, err := s.store.FindByIdempotencyKey(ctx, tenantID, idempotencyKey, HashCanonical(eventType, canonicalData))
	if err != nil {
		return IngestionResult{}, false, fmt.Errorf("lookup event: %w", err)
	}
	return result, found, nil
}

func (s *Service) canonical(eventType string, data json.RawMessage) (json.RawMessage, error) {
	if err := ValidateEventType(eventType); err != nil {
		return nil, err
	}
	if int64(len(data)) > s.maxPayloadBytes {
		return nil, ErrInvalidPayload
	}
	return Canonicalize(data)
}

func (s *Service) GetEvent(ctx context.Context, tenantID, id string) (Event, error) {
	event, err := s.store.GetEvent(ctx, tenantID, id)
	if err != nil {
		return Event{}, fmt.Errorf("get event: %w", err)
	}
	return event, nil
}

func (s *Service) ListEvents(ctx context.Context, tenantID string, cursor Cursor, limit int) ([]Event, bool, error) {
	events, hasMore, err := s.store.ListEvents(ctx, tenantID, cursor, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list events: %w", err)
	}
	return events, hasMore, nil
}

func (s *Service) GetDelivery(ctx context.Context, tenantID, id string) (Delivery, error) {
	delivery, err := s.store.GetDelivery(ctx, tenantID, id)
	if err != nil {
		return Delivery{}, fmt.Errorf("get delivery: %w", err)
	}
	return delivery, nil
}

func (s *Service) ListDeliveries(ctx context.Context, tenantID string, cursor Cursor, limit int) ([]Delivery, bool, error) {
	deliveries, hasMore, err := s.store.ListDeliveries(ctx, tenantID, cursor, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list deliveries: %w", err)
	}
	return deliveries, hasMore, nil
}
