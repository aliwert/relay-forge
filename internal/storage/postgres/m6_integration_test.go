package postgres

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
)

func TestIntegrationM6QueueStatsAndWorkerReadiness(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM5TestDatabase(t, ctx, adminURL)
	db, err := New(ctx, config.DatabaseConfig{URL: testURL, MaxConns: 8, PingTimeout: 3 * time.Second})
	if err != nil {
		dropDatabase()
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		dropDatabase()
	})
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	if err := db.Ready(ctx); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if err := db.WorkerReady(ctx); err != nil {
		t.Fatalf("WorkerReady: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 91)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)

	tenant, _, err := tenantService.Create(ctx, "m6-tenant-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	if _, err := endpointService.Create(ctx, tenant.ID, endpoints.CreateInput{
		URL: "https://m6.example/hook", EventTypes: []string{"invoice.paid"},
	}); err != nil {
		t.Fatalf("create endpoint: %v", err)
	}
	if _, err := eventService.Ingest(ctx, tenant.ID, "m6-key", "invoice.paid", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	stats, err := store.QueueStats(ctx)
	if err != nil {
		t.Fatalf("QueueStats: %v", err)
	}
	if stats.DueCount != 1 || stats.LeasedCount != 0 || stats.AgeSeconds < 0 {
		t.Errorf("queue stats = %+v, want one due delivery", stats)
	}

	claims, err := store.ClaimDue(ctx, "worker-test", 30*time.Second, time.Now().UTC(), 1)
	if err != nil || len(claims) != 1 {
		t.Fatalf("ClaimDue = %d, %v", len(claims), err)
	}
	stats, err = store.QueueStats(ctx)
	if err != nil {
		t.Fatalf("QueueStats after claim: %v", err)
	}
	if stats.DueCount != 0 || stats.LeasedCount != 1 {
		t.Errorf("queue stats after claim = %+v, want one leased delivery", stats)
	}
	if err := db.WorkerReady(ctx); err != nil {
		t.Errorf("WorkerReady after claim: %v", err)
	}
}
