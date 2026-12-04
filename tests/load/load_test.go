package load

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

type publicResolver struct{}

func (publicResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

func loadDatabase(t *testing.T, ctx context.Context) (*postgres.DB, *postgres.Store, string, func()) {
	t.Helper()
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run load tests")
	}
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	name := "relayforge_load_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	identifier := pgx.Identifier{name}.Sanitize()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("admin connect: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		_ = admin.Close(ctx)
		t.Fatalf("create database: %v", err)
	}
	_ = admin.Close(ctx)

	parsed.Path = "/" + name
	db, err := postgres.New(ctx, config.DatabaseConfig{URL: parsed.String(), MaxConns: 16, PingTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := postgres.Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return db, postgres.NewStore(db.Pool()), identifier, func() {
		db.Close()
		cleanupCtx := context.Background()
		admin, err := pgx.Connect(cleanupCtx, adminURL)
		if err != nil {
			return
		}
		_, _ = admin.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+identifier+" WITH (FORCE)")
		_ = admin.Close(cleanupCtx)
	}
}

func TestLoadConcurrentIngestionAndFinalization(t *testing.T) {
	if os.Getenv("RELAYFORGE_LOAD_TEST") == "" {
		t.Skip("set RELAYFORGE_LOAD_TEST=1 to run load tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	_, store, _, cleanup := loadDatabase(t, ctx)
	defer cleanup()

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 100, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)
	deliveryService := delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12))

	tenant, _, err := tenantService.Create(ctx, "load-tenant")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	if _, err := endpointService.Create(ctx, tenant.ID, endpoints.CreateInput{
		URL: "https://load.example/hook", EventTypes: []string{"load.event"},
	}); err != nil {
		t.Fatalf("create endpoint: %v", err)
	}

	const workers = 40
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := eventService.Ingest(ctx, tenant.ID, "load-key-"+strconv.Itoa(i), "load.event",
				json.RawMessage(`{"index":`+strconv.Itoa(i)+`}`))
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ingest: %v", err)
	}

	seen := map[string]bool{}
	for {
		claims, err := deliveryService.Claim(ctx, "load-worker", 30*time.Second, 16)
		if err != nil {
			t.Fatalf("Claim: %v", err)
		}
		if len(claims) == 0 {
			break
		}
		for _, claim := range claims {
			if seen[claim.DeliveryID] {
				t.Errorf("duplicate claim for %s", claim.DeliveryID)
			}
			seen[claim.DeliveryID] = true
			if err := deliveryService.Finalize(ctx, claim.TenantID, claim.DeliveryID, claim.LeaseToken, claim.AttemptNumber,
				delivery.Outcome{Outcome: delivery.OutcomeSuccess, StatusCode: 200}); err != nil {
				t.Errorf("Finalize: %v", err)
			}
		}
	}
	if len(seen) != workers {
		t.Errorf("claimed %d deliveries, want %d", len(seen), workers)
	}

	stats, err := store.QueueStats(ctx)
	if err != nil {
		t.Fatalf("QueueStats: %v", err)
	}
	if stats.DueCount != 0 || stats.LeasedCount != 0 {
		t.Errorf("queue after load = %+v, want empty", stats)
	}
}

func TestFailureRecoveryUnderLoad(t *testing.T) {
	if os.Getenv("RELAYFORGE_LOAD_TEST") == "" {
		t.Skip("set RELAYFORGE_LOAD_TEST=1 to run failure recovery tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	db, store, _, cleanup := loadDatabase(t, ctx)
	defer cleanup()

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, 100, endpoints.ValidationConfig{Resolver: publicResolver{}})
	eventService := events.NewService(store, 256*1024)
	deliveryService := delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12))

	tenant, _, err := tenantService.Create(ctx, "recovery-tenant")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	if _, err := endpointService.Create(ctx, tenant.ID, endpoints.CreateInput{
		URL: "https://recovery.example/hook", EventTypes: []string{"recovery.event"},
	}); err != nil {
		t.Fatalf("create endpoint: %v", err)
	}
	const workers = 10
	for i := 0; i < workers; i++ {
		if _, err := eventService.Ingest(ctx, tenant.ID, "recovery-key-"+strconv.Itoa(i), "recovery.event",
			json.RawMessage(`{}`)); err != nil {
			t.Fatalf("ingest: %v", err)
		}
	}

	claims, err := deliveryService.Claim(ctx, "crashed-worker", 30*time.Second, 32)
	if err != nil || len(claims) != workers {
		t.Fatalf("initial claim = %d, %v", len(claims), err)
	}
	for _, claim := range claims {
		if _, err := db.Pool().Exec(ctx, `
			UPDATE deliveries SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, claim.DeliveryID); err != nil {
			t.Fatalf("expire lease: %v", err)
		}
	}
	if err := deliveryService.RecoverExpired(ctx, 32); err != nil {
		t.Fatalf("RecoverExpired: %v", err)
	}

	reclaimed, err := deliveryService.Claim(ctx, "replacement-worker", 30*time.Second, 32)
	if err != nil || len(reclaimed) != workers {
		t.Fatalf("reclaim = %d, %v", len(reclaimed), err)
	}
	for _, claim := range reclaimed {
		if claim.AttemptNumber != 2 {
			t.Errorf("attempt = %d, want 2", claim.AttemptNumber)
		}
	}
	old := claims[0]
	if err := deliveryService.Finalize(ctx, old.TenantID, old.DeliveryID, old.LeaseToken, old.AttemptNumber,
		delivery.Outcome{Outcome: delivery.OutcomeSuccess, StatusCode: 200}); !errors.Is(err, delivery.ErrStaleLease) {
		t.Errorf("stale finalize = %v, want ErrStaleLease", err)
	}
	for _, claim := range reclaimed {
		if err := deliveryService.Finalize(ctx, claim.TenantID, claim.DeliveryID, claim.LeaseToken, claim.AttemptNumber,
			delivery.Outcome{Outcome: delivery.OutcomeSuccess, StatusCode: 200}); err != nil {
			t.Errorf("new worker finalize: %v", err)
		}
	}
}
