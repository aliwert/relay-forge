package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestIntegrationM2DurableIngestion(t *testing.T) {
	url := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, err := New(ctx, config.DatabaseConfig{URL: url, MaxConns: 8, PingTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 11)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA, _, err := tenantService.Create(ctx, "m2-tenant-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	tenantB, _, err := tenantService.Create(ctx, "m2-tenant-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	endpointA1, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
		URL: "https://a1.example/hooks", EventTypes: []string{"invoice.paid", "invoice.created"},
	})
	if err != nil {
		t.Fatalf("create endpoint A1: %v", err)
	}
	endpointA2, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
		URL: "https://a2.example/hooks", EventTypes: []string{"invoice.paid"},
	})
	if err != nil {
		t.Fatalf("create endpoint A2: %v", err)
	}
	if _, err := endpointService.Create(ctx, tenantB.ID, endpoints.CreateInput{
		URL: "https://b.example/hooks", EventTypes: []string{"invoice.paid"},
	}); err != nil {
		t.Fatalf("create endpoint B: %v", err)
	}

	result, err := eventService.Ingest(ctx, tenantA.ID, "key-paid", "invoice.paid", json.RawMessage(`{"amount":4200,"currency":"USD"}`))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if result.DeliveriesCreated != 2 || result.Replayed {
		t.Errorf("first ingest result = %+v, want 2 deliveries, no replay", result)
	}

	rows, err := db.Pool().Query(ctx, `
		SELECT id, endpoint_id, state, next_attempt_at FROM deliveries
		WHERE tenant_id = $1 AND event_id = $2 ORDER BY endpoint_id`, tenantA.ID, result.EventID)
	if err != nil {
		t.Fatalf("query deliveries: %v", err)
	}
	endpointIDs := map[string]bool{}
	var deliveryA1ID string
	for rows.Next() {
		var deliveryID, endpointID pgtype.UUID
		var state string
		var nextAttempt time.Time
		if err := rows.Scan(&deliveryID, &endpointID, &state, &nextAttempt); err != nil {
			rows.Close()
			t.Fatalf("scan delivery: %v", err)
		}
		if state != "pending" || nextAttempt.IsZero() {
			t.Errorf("unexpected delivery state %q or next_attempt_at %v", state, nextAttempt)
		}
		endpointIDs[endpointID.String()] = true
		if endpointID.String() == endpointA1.ID {
			deliveryA1ID = deliveryID.String()
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("read deliveries: %v", err)
	}
	if len(endpointIDs) != 2 || !endpointIDs[endpointA1.ID] || !endpointIDs[endpointA2.ID] {
		t.Errorf("fan-out endpoints = %v, want %s and %s", endpointIDs, endpointA1.ID, endpointA2.ID)
	}

	replayed, err := eventService.Ingest(ctx, tenantA.ID, "key-paid", "invoice.paid", json.RawMessage(`{"currency":"USD","amount":4200}`))
	if err != nil {
		t.Fatalf("replay ingest: %v", err)
	}
	if !replayed.Replayed || replayed.EventID != result.EventID || replayed.DeliveriesCreated != 2 {
		t.Errorf("replay result = %+v, want original event and 2 deliveries", replayed)
	}

	if _, err := eventService.Ingest(ctx, tenantA.ID, "key-paid", "invoice.paid", json.RawMessage(`{"amount":4201}`)); !errors.Is(err, events.ErrIdempotencyConflict) {
		t.Errorf("conflict error = %v, want ErrIdempotencyConflict", err)
	}

	unmatched, err := eventService.Ingest(ctx, tenantA.ID, "key-unmatched", "unknown.type", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("unmatched ingest: %v", err)
	}
	if unmatched.DeliveriesCreated != 0 {
		t.Errorf("unmatched deliveries = %d, want 0", unmatched.DeliveriesCreated)
	}
	var eventCount int
	if err := db.Pool().QueryRow(ctx, `
		SELECT count(*)::int FROM events WHERE tenant_id = $1 AND idempotency_key = 'key-unmatched'`, tenantA.ID).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Errorf("unmatched event count = %d, %v; want 1", eventCount, err)
	}

	const workers = 12
	outcomes := make(chan events.IngestionResult, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ingested, err := eventService.Ingest(ctx, tenantA.ID, "key-concurrent", "invoice.paid", json.RawMessage(`{"amount":7}`))
			if err != nil {
				errs <- err
				return
			}
			outcomes <- ingested
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ingest: %v", err)
	}
	concurrentEvents := map[string]bool{}
	count := 0
	for outcome := range outcomes {
		concurrentEvents[outcome.EventID] = true
		if outcome.DeliveriesCreated != 2 {
			t.Errorf("concurrent deliveries = %d, want 2", outcome.DeliveriesCreated)
		}
		count++
	}
	if count != workers || len(concurrentEvents) != 1 {
		t.Errorf("concurrent outcomes = %d results, %d events; want %d results and 1 event", count, len(concurrentEvents), workers)
	}

	if _, err := eventService.GetEvent(ctx, tenantB.ID, result.EventID); !errors.Is(err, events.ErrNotFound) {
		t.Errorf("cross-tenant event get error = %v, want ErrNotFound", err)
	}
	if _, err := eventService.GetDelivery(ctx, tenantB.ID, deliveryA1ID); !errors.Is(err, events.ErrNotFound) {
		t.Errorf("cross-tenant delivery get error = %v, want ErrNotFound", err)
	}
	tenantBEvents, _, err := eventService.ListEvents(ctx, tenantB.ID, events.Cursor{}, 20)
	if err != nil || len(tenantBEvents) != 0 {
		t.Errorf("tenant B events = %d, %v; want empty", len(tenantBEvents), err)
	}
}
