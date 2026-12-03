package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/observability"
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationM4ReplayRoute(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM4HTTPTestDatabase(t, ctx, adminURL)
	db, err := postgres.New(ctx, config.DatabaseConfig{URL: testURL, MaxConns: 8, PingTimeout: 3 * time.Second})
	if err != nil {
		dropDatabase()
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		dropDatabase()
	})
	if err := postgres.Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 61)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := postgres.NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	eventService := events.NewService(store, 256*1024)
	deliveryService := delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 3))
	keys := auth.NewService(store)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := NewAPI(logger, tenantService, keys, endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}}), eventService,
		deliveryService, "bootstrap-test-token", 64*1024)
	server := httptest.NewServer(observability.RequestLogging(logger)(api.Handler()))
	defer server.Close()
	client := server.Client()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", "bootstrap-test-token",
		`{"name":"m4-http-a-`+suffix+`"}`)
	tenantB := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", "bootstrap-test-token",
		`{"name":"m4-http-b-`+suffix+`"}`)
	if tenantA.status != http.StatusCreated || tenantB.status != http.StatusCreated {
		t.Fatalf("create tenants: %d / %d", tenantA.status, tenantB.status)
	}
	keyA := m1MapString(t, tenantA.body["api_key"].(map[string]any), "secret", tenantA.raw)
	keyB := m1MapString(t, tenantB.body["api_key"].(map[string]any), "secret", tenantB.raw)

	endpoint := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints", keyA,
		`{"url":"https://m4-http.example/hooks","event_types":["invoice.paid"]}`)
	if endpoint.status != http.StatusCreated {
		t.Fatalf("create endpoint: %d %s", endpoint.status, endpoint.raw)
	}
	req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/events", strings.NewReader(`{"type":"invoice.paid","data":{"n":1}}`))
	if err != nil {
		t.Fatalf("new event request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+keyA)
	req.Header.Set("Idempotency-Key", "m4-replay-key")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("post event: %v", err)
	}
	_ = resp.Body.Close()

	claims, err := deliveryService.Claim(ctx, "test-worker", 30*time.Second, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim = %d, %v; want 1", len(claims), err)
	}
	failure := delivery.Outcome{Outcome: delivery.OutcomeFailure, StatusCode: 404, ErrorCode: delivery.ErrorPermanentStatus}
	if err := deliveryService.Finalize(ctx, claims[0].TenantID, claims[0].DeliveryID, claims[0].LeaseToken, claims[0].AttemptNumber, failure); err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	replayPath := "/v1/deliveries/" + claims[0].DeliveryID + "/replay"
	replayed := m1Request(t, client, server.URL, http.MethodPost, replayPath, keyA, "")
	if replayed.status != http.StatusCreated {
		t.Fatalf("replay: %d %s", replayed.status, replayed.raw)
	}
	newID := m1String(t, replayed, "delivery_id")
	if newID == claims[0].DeliveryID {
		t.Error("replay reused the original delivery id")
	}
	if crossTenant := m1Request(t, client, server.URL, http.MethodPost, replayPath, keyB, ""); crossTenant.status != http.StatusNotFound {
		t.Errorf("cross-tenant replay = %d, want 404", crossTenant.status)
	}
	if again := m1Request(t, client, server.URL, http.MethodPost, "/v1/deliveries/"+newID+"/replay", keyA, ""); again.status != http.StatusConflict {
		t.Errorf("replay of pending delivery = %d, want 409", again.status)
	}
}

func createM4HTTPTestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m4_http_" + strconv.FormatInt(time.Now().UnixNano(), 10)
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
