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
	"github.com/jackc/pgx/v5/pgtype"
)

func TestIntegrationM4RetryRecoveryAndReplay(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	testURL, dropDatabase := createM4TestDatabase(t, ctx, adminURL)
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
		key[i] = byte(i + 51)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)
	policy := delivery.NewRetryPolicy(time.Second, 60*time.Second, 3)
	policy.Random = func() float64 { return 0.5 }
	deliveryService := delivery.NewService(store, 4096, policy)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA, keyA, err := tenantService.Create(ctx, "m4-tenant-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	tenantB, _, err := tenantService.Create(ctx, "m4-tenant-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	makeEvent := func(eventType string) string {
		t.Helper()
		if _, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
			URL: "https://m4.example/" + eventType, EventTypes: []string{eventType},
		}); err != nil {
			t.Fatalf("create endpoint: %v", err)
		}
		result, err := eventService.Ingest(ctx, tenantA.ID, "m4-"+eventType, eventType, json.RawMessage(`{"n":1}`))
		if err != nil {
			t.Fatalf("ingest %s: %v", eventType, err)
		}
		var id string
		if err := db.Pool().QueryRow(ctx, `
			SELECT id FROM deliveries WHERE tenant_id = $1 AND event_id = $2`,
			tenantA.ID, result.EventID).Scan(&id); err != nil {
			t.Fatalf("find delivery: %v", err)
		}
		return id
	}

	claimByID := func(id string) delivery.Claim {
		t.Helper()
		claims, err := deliveryService.Claim(ctx, "worker-a", 30*time.Second, 20)
		if err != nil {
			t.Fatalf("Claim: %v", err)
		}
		for _, claim := range claims {
			if claim.DeliveryID == id {
				return claim
			}
		}
		t.Fatalf("delivery %s was not claimed", id)
		return delivery.Claim{}
	}

	stateOf := func(id string) (string, time.Time) {
		t.Helper()
		var state string
		var next time.Time
		if err := db.Pool().QueryRow(ctx, `
			SELECT state, next_attempt_at FROM deliveries WHERE id = $1`, id).Scan(&state, &next); err != nil {
			t.Fatalf("query state: %v", err)
		}
		return state, next
	}

	retryable := delivery.Outcome{Outcome: delivery.OutcomeFailure, ErrorCode: delivery.ErrorRetryableStatus, StatusCode: 503, Duration: time.Millisecond}
	start := time.Now()
	retryID := makeEvent("retry.event")
	retryClaim := claimByID(retryID)
	if err := deliveryService.Finalize(ctx, tenantA.ID, retryID, retryClaim.LeaseToken, retryClaim.AttemptNumber, retryable); err != nil {
		t.Fatalf("Finalize retryable: %v", err)
	}
	state, next := stateOf(retryID)
	if state != delivery.StateRetryWait || next.Before(start) || next.After(start.Add(60*time.Second)) {
		t.Errorf("retryable state = %q, next = %v; want retry_wait in the future", state, next)
	}

	retryAfterID := makeEvent("retry.after.event")
	retryAfterClaim := claimByID(retryAfterID)
	withHeader := retryable
	withHeader.RetryAfter = 5 * time.Second
	start = time.Now()
	if err := deliveryService.Finalize(ctx, tenantA.ID, retryAfterID, retryAfterClaim.LeaseToken, retryAfterClaim.AttemptNumber, withHeader); err != nil {
		t.Fatalf("Finalize Retry-After: %v", err)
	}
	state, next = stateOf(retryAfterID)
	if state != delivery.StateRetryWait || next.Before(start.Add(4*time.Second)) || next.After(start.Add(6*time.Second)) {
		t.Errorf("Retry-After state = %q, next = %v; want about +5s", state, next)
	}

	maxID := makeEvent("max.attempts.event")
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		claim := claimByID(maxID)
		if claim.AttemptNumber != attempt {
			t.Errorf("attempt number = %d, want %d", claim.AttemptNumber, attempt)
		}
		if err := deliveryService.Finalize(ctx, tenantA.ID, maxID, claim.LeaseToken, claim.AttemptNumber, retryable); err != nil {
			t.Fatalf("Finalize attempt %d: %v", attempt, err)
		}
		if attempt < policy.MaxAttempts {
			if _, err := db.Pool().Exec(ctx, `
				UPDATE deliveries SET next_attempt_at = now() - interval '1 second' WHERE id = $1`, maxID); err != nil {
				t.Fatalf("make retry due: %v", err)
			}
		}
	}
	state, _ = stateOf(maxID)
	if state != delivery.StateDeadLettered {
		t.Errorf("max attempts state = %q, want dead_lettered", state)
	}

	crashID := makeEvent("crash.event")
	oldClaim := claimByID(crashID)
	if _, err := db.Pool().Exec(ctx, `
		UPDATE deliveries SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, crashID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	if err := deliveryService.RecoverExpired(ctx, 20); err != nil {
		t.Fatalf("RecoverExpired: %v", err)
	}
	var leaseToken pgtype.UUID
	state, _ = stateOf(crashID)
	if err := db.Pool().QueryRow(ctx, `
		SELECT COALESCE(lease_token, '00000000-0000-0000-0000-000000000000'::uuid) FROM deliveries WHERE id = $1`, crashID).Scan(&leaseToken); err != nil {
		t.Fatalf("query cleared lease: %v", err)
	}
	if state != delivery.StatePending || leaseToken.Valid && leaseToken.Bytes != [16]byte{} {
		t.Errorf("recovered state = %q token = %q; want pending with cleared lease", state, leaseToken.String())
	}
	var expiredCode string
	if err := db.Pool().QueryRow(ctx, `
		SELECT COALESCE(error_code, '') FROM delivery_attempts
		WHERE delivery_id = $1 AND attempt_number = 1`, crashID).Scan(&expiredCode); err != nil || expiredCode != delivery.ErrorLeaseExpired {
		t.Errorf("expired attempt code = %q, %v; want lease_expired", expiredCode, err)
	}
	newClaim := claimByID(crashID)
	if newClaim.AttemptNumber != 2 || newClaim.LeaseToken == oldClaim.LeaseToken {
		t.Errorf("reclaim = %+v, want attempt 2 with fresh token", newClaim)
	}
	if err := deliveryService.Finalize(ctx, tenantA.ID, crashID, oldClaim.LeaseToken, oldClaim.AttemptNumber, retryable); !errors.Is(err, delivery.ErrStaleLease) {
		t.Errorf("old worker finalize = %v, want ErrStaleLease", err)
	}
	if err := deliveryService.Finalize(ctx, tenantA.ID, crashID, newClaim.LeaseToken, newClaim.AttemptNumber,
		delivery.Outcome{Outcome: delivery.OutcomeSuccess, StatusCode: 200}); err != nil {
		t.Fatalf("new worker finalize: %v", err)
	}

	var originalAttempts int
	if err := db.Pool().QueryRow(ctx, `
		SELECT count(*)::int FROM delivery_attempts WHERE delivery_id = $1`, maxID).Scan(&originalAttempts); err != nil || originalAttempts != policy.MaxAttempts {
		t.Fatalf("original attempts = %d, %v; want %d", originalAttempts, err, policy.MaxAttempts)
	}
	replay, err := deliveryService.Replay(ctx, tenantA.ID, maxID, keyA.ID)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if replay.DeliveryID == maxID || replay.Generation != 1 {
		t.Errorf("replay = %+v, want new delivery at generation 1", replay)
	}
	replayState, _ := stateOf(replay.DeliveryID)
	if replayState != delivery.StatePending {
		t.Errorf("replay state = %q, want pending", replayState)
	}
	var replayOf string
	var replayGeneration int
	if err := db.Pool().QueryRow(ctx, `
		SELECT COALESCE(replay_of::text, ''), replay_generation FROM deliveries WHERE id = $1`, replay.DeliveryID).Scan(&replayOf, &replayGeneration); err != nil {
		t.Fatalf("query replay metadata: %v", err)
	}
	if replayOf != maxID || replayGeneration != 1 {
		t.Errorf("replay metadata = %q/%d, want %q/1", replayOf, replayGeneration, maxID)
	}
	var attemptsAfterReplay int
	if err := db.Pool().QueryRow(ctx, `
		SELECT count(*)::int FROM delivery_attempts WHERE delivery_id = $1`, maxID).Scan(&attemptsAfterReplay); err != nil || attemptsAfterReplay != originalAttempts {
		t.Errorf("history changed: attempts = %d, %v; want %d", attemptsAfterReplay, err, originalAttempts)
	}
	pendingID := makeEvent("pending.replay.event")
	if _, err := deliveryService.Replay(ctx, tenantA.ID, pendingID, keyA.ID); !errors.Is(err, delivery.ErrInvalidState) {
		t.Errorf("replay of pending delivery = %v, want ErrInvalidState", err)
	}
	if _, err := deliveryService.Replay(ctx, tenantB.ID, maxID, keyA.ID); !errors.Is(err, delivery.ErrNotFound) {
		t.Errorf("cross-tenant replay = %v, want ErrNotFound", err)
	}

	_ = makeEvent("concurrent.workers.event")
	type result struct {
		claim delivery.Claim
		err   error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, owner := range []string{"worker-x", "worker-y"} {
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			claims, err := deliveryService.Claim(ctx, owner, 30*time.Second, 1)
			if err == nil && len(claims) != 1 {
				err = errors.New("expected one claim")
			}
			if err == nil {
				results <- result{claim: claims[0]}
			} else {
				results <- result{err: err}
			}
		}(owner)
	}
	wg.Wait()
	close(results)
	claimed := map[string]bool{}
	for item := range results {
		if item.err != nil {
			t.Fatalf("concurrent claim: %v", item.err)
		}
		if claimed[item.claim.DeliveryID] {
			t.Errorf("delivery claimed twice: %s", item.claim.DeliveryID)
		}
		claimed[item.claim.DeliveryID] = true
	}
	if len(claimed) != 2 {
		t.Errorf("concurrent claims = %v, want two distinct deliveries", claimed)
	}
}

func createM4TestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m4_" + strconv.FormatInt(time.Now().UnixNano(), 10)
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
