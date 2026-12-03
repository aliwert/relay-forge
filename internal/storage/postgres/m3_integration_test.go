package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationM3ClaimsLeasesAndAttempts(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM3TestDatabase(t, ctx, adminURL)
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

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 31)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)
	deliveryService := delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12))

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA, _, err := tenantService.Create(ctx, "m3-tenant-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	tenantB, _, err := tenantService.Create(ctx, "m3-tenant-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
			URL: "https://m3.example/hook-" + strconv.Itoa(i), EventTypes: []string{"invoice.paid"},
		}); err != nil {
			t.Fatalf("create endpoint: %v", err)
		}
	}

	first, err := eventService.Ingest(ctx, tenantA.ID, "m3-key-1", "invoice.paid", json.RawMessage(`{"n":1}`))
	if err != nil {
		t.Fatalf("ingest first event: %v", err)
	}
	if first.DeliveriesCreated != 2 {
		t.Fatalf("first deliveries = %d, want 2", first.DeliveriesCreated)
	}

	claims, err := deliveryService.Claim(ctx, "worker-a", 30*time.Second, 10)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if len(claims) != 2 {
		t.Fatalf("claims = %d, want 2", len(claims))
	}
	if claims[0].LeaseToken == claims[1].LeaseToken || claims[0].DeliveryID == claims[1].DeliveryID {
		t.Fatal("claims share delivery or lease token")
	}
	for _, claim := range claims {
		if claim.AttemptNumber != 1 || claim.LeaseOwner != "worker-a" || claim.LeaseExpiresAt.IsZero() {
			t.Errorf("unexpected claim: %+v", claim)
		}
		var attemptCount int
		if err := db.Pool().QueryRow(ctx, `
			SELECT count(*)::int FROM delivery_attempts
			WHERE delivery_id = $1 AND attempt_number = 1 AND lease_token = $2`, claim.DeliveryID, claim.LeaseToken).Scan(&attemptCount); err != nil || attemptCount != 1 {
			t.Errorf("attempt row count = %d, %v; want 1", attemptCount, err)
		}
	}

	success := delivery.Outcome{Outcome: delivery.OutcomeSuccess, StatusCode: 200, Duration: time.Millisecond}
	if err := deliveryService.Finalize(ctx, tenantA.ID, claims[0].DeliveryID, claims[0].LeaseToken, claims[0].AttemptNumber, success); err != nil {
		t.Fatalf("Finalize success: %v", err)
	}
	if err := deliveryService.Finalize(ctx, tenantA.ID, claims[0].DeliveryID, claims[0].LeaseToken, claims[0].AttemptNumber, success); !errors.Is(err, delivery.ErrStaleLease) {
		t.Errorf("stale finalize error = %v, want ErrStaleLease", err)
	}

	failure := delivery.Outcome{Outcome: delivery.OutcomeFailure, StatusCode: 404, ErrorCode: delivery.ErrorPermanentStatus, Duration: time.Millisecond}
	if err := deliveryService.Finalize(ctx, tenantA.ID, claims[1].DeliveryID, claims[1].LeaseToken, claims[1].AttemptNumber, failure); err != nil {
		t.Fatalf("Finalize failure: %v", err)
	}

	assertState := func(id, want string) {
		t.Helper()
		var state string
		if err := db.Pool().QueryRow(ctx, "SELECT state FROM deliveries WHERE id = $1", id).Scan(&state); err != nil {
			t.Fatalf("query delivery state: %v", err)
		}
		if state != want {
			t.Errorf("delivery %s state = %q, want %q", id, state, want)
		}
	}
	assertState(claims[0].DeliveryID, delivery.StateDelivered)
	assertState(claims[1].DeliveryID, delivery.StateDeadLettered)

	second, err := eventService.Ingest(ctx, tenantA.ID, "m3-key-2", "invoice.paid", json.RawMessage(`{"n":2}`))
	if err != nil {
		t.Fatalf("ingest second event: %v", err)
	}
	type claimResult struct {
		claims []delivery.Claim
		err    error
	}
	results := make(chan claimResult, 2)
	var wg sync.WaitGroup
	for _, owner := range []string{"worker-x", "worker-y"} {
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			got, err := deliveryService.Claim(ctx, owner, 30*time.Second, 1)
			results <- claimResult{claims: got, err: err}
		}(owner)
	}
	wg.Wait()
	close(results)

	seen := map[string]bool{}
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent Claim: %v", result.err)
		}
		if len(result.claims) != 1 {
			t.Fatalf("concurrent claims = %d, want 1", len(result.claims))
		}
		id := result.claims[0].DeliveryID
		if seen[id] {
			t.Errorf("delivery %s claimed twice", id)
		}
		seen[id] = true
	}
	if len(seen) != 2 || second.DeliveriesCreated != 2 {
		t.Errorf("distinct concurrent claims = %d, deliveries = %d; want 2/2", len(seen), second.DeliveriesCreated)
	}

	third, err := eventService.Ingest(ctx, tenantA.ID, "m3-key-3", "invoice.paid", json.RawMessage(`{"n":3}`))
	if err != nil {
		t.Fatalf("ingest third event: %v", err)
	}
	_ = third
	expired, err := deliveryService.Claim(ctx, "worker-old", 30*time.Second, 1)
	if err != nil || len(expired) != 1 {
		t.Fatalf("claim for expiry test: %+v, %v", expired, err)
	}
	if _, err := db.Pool().Exec(ctx, `
		UPDATE deliveries SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, expired[0].DeliveryID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	reclaimed, err := deliveryService.Claim(ctx, "worker-new", 30*time.Second, 1)
	if err != nil || len(reclaimed) != 1 {
		t.Fatalf("reclaim expired lease: %+v, %v", reclaimed, err)
	}
	if reclaimed[0].DeliveryID != expired[0].DeliveryID || reclaimed[0].LeaseToken == expired[0].LeaseToken {
		t.Errorf("reclaim = %+v, want same delivery with fresh token", reclaimed[0])
	}
	if reclaimed[0].AttemptNumber != 2 {
		t.Errorf("reclaim attempt = %d, want 2", reclaimed[0].AttemptNumber)
	}
	if err := deliveryService.Finalize(ctx, tenantA.ID, expired[0].DeliveryID, expired[0].LeaseToken, expired[0].AttemptNumber, success); !errors.Is(err, delivery.ErrStaleLease) {
		t.Errorf("old worker finalize error = %v, want ErrStaleLease", err)
	}
	if err := deliveryService.Finalize(ctx, tenantA.ID, reclaimed[0].DeliveryID, reclaimed[0].LeaseToken, reclaimed[0].AttemptNumber, success); err != nil {
		t.Fatalf("new worker finalize: %v", err)
	}

	attempts, hasMore, err := deliveryService.ListAttempts(ctx, tenantA.ID, reclaimed[0].DeliveryID, events.Cursor{}, 20)
	if err != nil || hasMore || len(attempts) != 2 {
		t.Fatalf("ListAttempts = %+v, %v, hasMore=%v; want 2 attempts", attempts, err, hasMore)
	}
	if attempts[0].AttemptNumber != 2 || attempts[1].AttemptNumber != 1 {
		t.Errorf("attempt order = %d,%d; want 2,1", attempts[0].AttemptNumber, attempts[1].AttemptNumber)
	}
	if _, _, err := deliveryService.ListAttempts(ctx, tenantB.ID, reclaimed[0].DeliveryID, events.Cursor{}, 20); !errors.Is(err, delivery.ErrNotFound) {
		t.Errorf("cross-tenant attempts error = %v, want ErrNotFound", err)
	}
}

func createM3TestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m3_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	identifier := pgx.Identifier{name}.Sanitize()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect to admin database: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		_ = admin.Close(ctx)
		t.Fatalf("create test database: %v", err)
	}
	_ = admin.Close(ctx)

	parsed.Path = "/" + name
	return parsed.String(), func() {
		cleanupCtx := context.Background()
		admin, err := pgx.Connect(cleanupCtx, adminURL)
		if err != nil {
			return
		}
		_, _ = admin.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+identifier+" WITH (FORCE)")
		_ = admin.Close(cleanupCtx)
	}
}
