package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type mockStore struct {
	result      IngestionResult
	err         error
	gotHash     []byte
	gotPayload  []byte
	ingestCalls int
}

func (m *mockStore) Ingest(_ context.Context, _, _, _ string, requestHash, payload []byte, _ time.Time) (IngestionResult, error) {
	m.ingestCalls++
	m.gotHash = requestHash
	m.gotPayload = payload
	return m.result, m.err
}

func (m *mockStore) FindByIdempotencyKey(context.Context, string, string, []byte) (IngestionResult, bool, error) {
	return IngestionResult{}, false, nil
}

func (m *mockStore) GetEvent(context.Context, string, string) (Event, error) {
	return Event{}, ErrNotFound
}

func (m *mockStore) ListEvents(context.Context, string, Cursor, int) ([]Event, bool, error) {
	return nil, false, nil
}

func (m *mockStore) GetDelivery(context.Context, string, string) (Delivery, error) {
	return Delivery{}, ErrNotFound
}

func (m *mockStore) ListDeliveries(context.Context, string, Cursor, int) ([]Delivery, bool, error) {
	return nil, false, nil
}

func TestServiceIngestUsesCanonicalPayload(t *testing.T) {
	store := &mockStore{result: IngestionResult{EventID: "event-1", DeliveriesCreated: 2}}
	service := NewService(store, 1024)

	result, err := service.Ingest(context.Background(), "tenant-1", "key-1", "invoice.paid",
		json.RawMessage(`{"b":2, "a":1}`))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if result.EventID != "event-1" || result.DeliveriesCreated != 2 {
		t.Errorf("result = %+v", result)
	}
	if string(store.gotPayload) != `{"a":1,"b":2}` {
		t.Errorf("stored payload = %s", store.gotPayload)
	}
	if !bytes.Equal(store.gotHash, HashCanonical("invoice.paid", store.gotPayload)) {
		t.Error("stored hash does not match canonical request")
	}
}

func TestServiceRejectsOversizedPayloadBeforeStore(t *testing.T) {
	store := &mockStore{}
	service := NewService(store, 4)
	_, err := service.Ingest(context.Background(), "tenant-1", "key-1", "invoice.paid",
		json.RawMessage(`{"large":true}`))
	if !errors.Is(err, ErrInvalidPayload) {
		t.Errorf("error = %v, want ErrInvalidPayload", err)
	}
	if store.ingestCalls != 0 {
		t.Error("store was called for oversized payload")
	}
}

func TestServicePropagatesIdempotencyConflict(t *testing.T) {
	store := &mockStore{err: ErrIdempotencyConflict}
	service := NewService(store, 1024)
	_, err := service.Ingest(context.Background(), "tenant-1", "key-1", "invoice.paid", json.RawMessage(`{}`))
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Errorf("error = %v, want ErrIdempotencyConflict", err)
	}
}
