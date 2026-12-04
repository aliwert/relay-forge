package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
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
	"github.com/aliwert/relay-forge/internal/outbound"
	"github.com/aliwert/relay-forge/internal/ratelimit"
	"github.com/aliwert/relay-forge/internal/signing"
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationM5RotationAndRateLimit(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM5HTTPTestDatabase(t, ctx, adminURL)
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
		key[i] = byte(i + 81)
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
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{
		AllowHTTP: true,
		Resolver:  publicResolver{},
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := NewAPI(logger, tenantService, keys, endpointService, eventService, deliveryService,
		"bootstrap-test-token", 64*1024, APIOptions{
			Limiter:          ratelimit.NewService(store),
			EventsPerMinute:  1,
			ReplaysPerMinute: 1,
		})
	server := httptest.NewServer(observability.RequestLogging(logger)(api.Handler()))
	defer server.Close()
	client := server.Client()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", "bootstrap-test-token",
		`{"name":"m5-http-a-`+suffix+`"}`)
	tenantB := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", "bootstrap-test-token",
		`{"name":"m5-http-b-`+suffix+`"}`)
	if tenantA.status != http.StatusCreated || tenantB.status != http.StatusCreated {
		t.Fatalf("create tenants: %d/%d", tenantA.status, tenantB.status)
	}
	keyA := m1MapString(t, tenantA.body["api_key"].(map[string]any), "secret", tenantA.raw)
	keyB := m1MapString(t, tenantB.body["api_key"].(map[string]any), "secret", tenantB.raw)

	created := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints", keyA,
		`{"url":"http://public.example/hook","event_types":["invoice.paid"]}`)
	if created.status != http.StatusCreated {
		t.Fatalf("create endpoint: %d %s", created.status, created.raw)
	}
	endpointID := m1String(t, created, "id")
	oldSecret := m1String(t, created, "signing_secret")

	rotated := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints/"+endpointID+"/rotate-secret", keyA, "")
	if rotated.status != http.StatusCreated {
		t.Fatalf("rotate secret: %d %s", rotated.status, rotated.raw)
	}
	if m1String(t, rotated, "signing_secret") == oldSecret {
		t.Error("rotation reused the old secret")
	}
	if cross := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints/"+endpointID+"/rotate-secret", keyB, ""); cross.status != http.StatusNotFound {
		t.Errorf("cross-tenant rotation = %d, want 404", cross.status)
	}

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		err := signing.Verify(oldSecret, r.Header.Get(signing.TimestampHeader),
			r.Header.Get(signing.SignatureHeader), body, time.Minute, time.Now())
		if err != nil || r.Header.Get(signing.SecretVersionHeader) != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer receiver.Close()

	tenantAID := m1String(t, tenantA, "id")
	if _, err := eventService.Ingest(ctx, tenantAID, "m5-signing-key", "invoice.paid", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatalf("ingest for signing test: %v", err)
	}
	claims, err := deliveryService.Claim(ctx, "test-worker", 30*time.Second, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("Claim = %d, %v; want 1", len(claims), err)
	}
	claim := claims[0]
	if claim.SigningSecretVersion != 2 {
		t.Fatalf("post-rotation claim version = %d, want 2", claim.SigningSecretVersion)
	}

	inFlight := claim
	inFlight.SigningSecretVersion = 1
	inFlight.SigningSecretCiphertext, err = box.Encrypt(oldSecret)
	if err != nil {
		t.Fatalf("encrypt old secret: %v", err)
	}
	resolver := publicResolver{}
	target, _ := url.Parse(receiver.URL)
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, target.Host)
	}
	sender := outbound.NewSenderWithDeps(time.Second, 4096, true, resolver, dial)
	executor := delivery.NewExecutor(box, signing.Func(signing.Sign), sender, deliveryService)
	if err := executor.Process(ctx, inFlight); err != nil {
		t.Fatalf("in-flight Process: %v", err)
	}

	var outcome string
	var version int
	if err := db.Pool().QueryRow(ctx, `
		SELECT outcome, secret_version FROM delivery_attempts WHERE delivery_id = $1`, claim.DeliveryID).Scan(&outcome, &version); err != nil {
		t.Fatalf("query attempt: %v", err)
	}
	if outcome != "success" || version != 1 {
		t.Errorf("attempt = %q/%d, want success/1", outcome, version)
	}

	eventReq := func(token, idempotencyKey string) m1Response {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/events",
			strings.NewReader(`{"type":"invoice.paid","data":{"n":1}}`))
		if err != nil {
			t.Fatalf("new event request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", idempotencyKey)
		response, err := client.Do(req)
		if err != nil {
			t.Fatalf("post event: %v", err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		result := m1Response{status: response.StatusCode, raw: string(data)}
		if len(data) > 0 {
			_ = json.Unmarshal(data, &result.body)
		}
		return result
	}
	first := eventReq(keyA, "m5-rate-key")
	replay := eventReq(keyA, "m5-rate-key")
	overLimit := eventReq(keyA, "m5-rate-key-2")
	if first.status != http.StatusAccepted || replay.status != http.StatusAccepted {
		t.Errorf("idempotent replay statuses = %d/%d, want 202/202", first.status, replay.status)
	}
	if overLimit.status != http.StatusTooManyRequests {
		t.Errorf("over-limit status = %d, want 429", overLimit.status)
	}
	otherTenant := eventReq(keyB, "m5-other-tenant-key")
	if otherTenant.status != http.StatusAccepted {
		t.Errorf("tenant B should have its own bucket, got %d", otherTenant.status)
	}
}

func createM5HTTPTestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m5_http_" + strconv.FormatInt(time.Now().UnixNano(), 10)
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
