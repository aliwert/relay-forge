package postgres

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/ratelimit"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationM5SecretRotationAndRateLimits(t *testing.T) {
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

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 71)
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
	tenantA, _, err := tenantService.Create(ctx, "m5-tenant-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	tenantB, _, err := tenantService.Create(ctx, "m5-tenant-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	created, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
		URL: "https://m5.example/hook", EventTypes: []string{"invoice.paid"},
	})
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}
	if created.SigningSecretVersion != 1 {
		t.Errorf("initial version = %d, want 1", created.SigningSecretVersion)
	}
	originalSecret := created.SigningSecret

	rotated, err := endpointService.RotateSecret(ctx, tenantA.ID, created.ID)
	if err != nil {
		t.Fatalf("RotateSecret: %v", err)
	}
	if rotated.Version != 2 || rotated.Secret == originalSecret {
		t.Errorf("rotation = %+v, want version 2 and new secret", rotated)
	}

	var versions []int
	var statuses []string
	var ciphertexts [][]byte
	rows, err := db.Pool().Query(ctx, `
		SELECT version, status, ciphertext FROM endpoint_secrets
		WHERE tenant_id = $1 AND endpoint_id = $2 ORDER BY version`, tenantA.ID, created.ID)
	if err != nil {
		t.Fatalf("query secret rows: %v", err)
	}
	for rows.Next() {
		var version int
		var status string
		var ciphertext []byte
		if err := rows.Scan(&version, &status, &ciphertext); err != nil {
			rows.Close()
			t.Fatalf("scan secret row: %v", err)
		}
		versions = append(versions, version)
		statuses = append(statuses, status)
		ciphertexts = append(ciphertexts, ciphertext)
	}
	rows.Close()
	if len(versions) != 2 || versions[0] != 1 || versions[1] != 2 || statuses[0] != "retired" || statuses[1] != "active" {
		t.Fatalf("secret history = %v %v; want v1 retired, v2 active", versions, statuses)
	}
	oldPlain, err := box.Decrypt(ciphertexts[0])
	if err != nil || oldPlain != originalSecret {
		t.Errorf("old secret decrypt = %q, %v", oldPlain, err)
	}
	newPlain, err := box.Decrypt(ciphertexts[1])
	if err != nil || newPlain != rotated.Secret {
		t.Errorf("new secret decrypt = %q, %v", newPlain, err)
	}

	if _, err := endpointService.RotateSecret(ctx, tenantB.ID, created.ID); !errors.Is(err, endpoints.ErrNotFound) {
		t.Errorf("cross-tenant rotation = %v, want ErrNotFound", err)
	}

	ingested, err := eventService.Ingest(ctx, tenantA.ID, "m5-secret-key", "invoice.paid", []byte(`{"n":1}`))
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	_ = ingested
	var claimVersion int
	var claimCiphertext []byte
	if err := db.Pool().QueryRow(ctx, `
		SELECT ep.signing_secret_version, ep.signing_secret_ciphertext
		FROM deliveries d JOIN endpoints ep ON ep.id = d.endpoint_id AND ep.tenant_id = d.tenant_id
		WHERE d.event_id = $1`, ingested.EventID).Scan(&claimVersion, &claimCiphertext); err != nil {
		t.Fatalf("query claim secret: %v", err)
	}
	if claimVersion != 2 {
		t.Errorf("post-rotation claim version = %d, want 2", claimVersion)
	}
	claimPlain, err := box.Decrypt(claimCiphertext)
	if err != nil || claimPlain != rotated.Secret {
		t.Errorf("post-rotation claim secret = %q, %v", claimPlain, err)
	}

	limiter := ratelimit.NewService(store)
	allowed, err := limiter.Allow(ctx, tenantA.ID, ratelimit.BucketEvents, 2)
	if err != nil || !allowed {
		t.Fatalf("tenant A first request: %v, %v", allowed, err)
	}
	allowed, err = limiter.Allow(ctx, tenantA.ID, ratelimit.BucketEvents, 2)
	if err != nil || !allowed {
		t.Fatalf("tenant A second request: %v, %v", allowed, err)
	}
	allowed, err = limiter.Allow(ctx, tenantA.ID, ratelimit.BucketEvents, 2)
	if err != nil || allowed {
		t.Errorf("tenant A third request allowed = %v, err = %v", allowed, err)
	}
	allowed, err = limiter.Allow(ctx, tenantB.ID, ratelimit.BucketEvents, 2)
	if err != nil || !allowed {
		t.Errorf("tenant B request = %v, %v; rate limits must be tenant-scoped", allowed, err)
	}

	var tenantACount, tenantBCount int
	if err := db.Pool().QueryRow(ctx, `
		SELECT count(*)::int FROM rate_limit_counters WHERE tenant_id = $1`, tenantA.ID).Scan(&tenantACount); err != nil {
		t.Fatalf("count A windows: %v", err)
	}
	if err := db.Pool().QueryRow(ctx, `
		SELECT count(*)::int FROM rate_limit_counters WHERE tenant_id = $1`, tenantB.ID).Scan(&tenantBCount); err != nil {
		t.Fatalf("count B windows: %v", err)
	}
	if tenantACount != 1 || tenantBCount != 1 {
		t.Errorf("rate windows A/B = %d/%d, want 1/1", tenantACount, tenantBCount)
	}
}

func createM5TestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m5_" + strconv.FormatInt(time.Now().UnixNano(), 10)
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
