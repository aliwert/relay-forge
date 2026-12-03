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
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/observability"
	"github.com/aliwert/relay-forge/internal/outbound"
	"github.com/aliwert/relay-forge/internal/signing"
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationM3AttemptHistory(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM3HTTPTestDatabase(t, ctx, adminURL)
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

	const signingSecret = "test-signing-secret"
	verified := make(chan bool, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			verified <- false
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		err = signing.Verify(signingSecret, r.Header.Get(signing.TimestampHeader),
			r.Header.Get(signing.SignatureHeader), body, time.Minute, time.Now())
		verified <- err == nil
		if r.URL.Path == "/fail" || err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("failed"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer receiver.Close()

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 41)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := postgres.NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	eventService := events.NewService(store, 256*1024)
	deliveryService := delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12))
	keys := auth.NewService(store)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA, keyA, err := tenantService.Create(ctx, "m3-http-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	_, keyB, err := tenantService.Create(ctx, "m3-http-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	ciphertext, err := box.Encrypt(signingSecret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	now := time.Now().UTC()
	for _, endpointURL := range []string{"http://public.example/ok", "http://public.example/fail"} {
		if _, err := store.CreateEndpoint(ctx, endpoints.Endpoint{
			TenantID:             tenantA.ID,
			URL:                  endpointURL,
			EventTypes:           []string{"invoice.paid"},
			Status:               endpoints.StatusActive,
			SigningSecretVersion: 1,
			CreatedAt:            now,
			UpdatedAt:            now,
		}, ciphertext); err != nil {
			t.Fatalf("create endpoint: %v", err)
		}
	}

	if _, err := eventService.Ingest(ctx, tenantA.ID, "m3-http-key", "invoice.paid", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatalf("ingest event: %v", err)
	}

	receiverTarget, _ := url.Parse(receiver.URL)
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, receiverTarget.Host)
	}
	sender := outbound.NewSenderWithDeps(5*time.Second, 4096, true, publicResolver{}, dial)
	executor := delivery.NewExecutor(box, signing.Func(signing.Sign), sender, deliveryService)
	claims, err := deliveryService.Claim(ctx, "test-worker", 30*time.Second, 10)
	if err != nil || len(claims) != 2 {
		t.Fatalf("Claim = %d claims, %v; want 2", len(claims), err)
	}
	for _, claim := range claims {
		if err := executor.Process(ctx, claim); err != nil {
			t.Fatalf("Process %s: %v", claim.DeliveryID, err)
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case ok := <-verified:
			if !ok {
				t.Error("receiver could not verify signature")
			}
		default:
			t.Error("receiver did not see a request")
		}
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := NewAPI(logger, tenantService, keys, endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}}), eventService,
		deliveryService, "bootstrap-test-token", 64*1024)
	server := httptest.NewServer(observability.RequestLogging(logger)(api.Handler()))
	defer server.Close()
	client := server.Client()

	request := func(token, deliveryID string) m1Response {
		return m1Request(t, client, server.URL, http.MethodGet, "/v1/deliveries/"+deliveryID+"/attempts", token, "")
	}
	for _, claim := range claims {
		response := request(keyA.Secret, claim.DeliveryID)
		if response.status != http.StatusOK {
			t.Fatalf("attempts for %s: %d %s", claim.DeliveryID, response.status, response.raw)
		}
		items := m2Items(t, response, "attempts")
		if len(items) != 1 {
			t.Fatalf("attempts = %d, want 1", len(items))
		}
		attempt := items[0].(map[string]any)
		if attempt["outcome"] != delivery.OutcomeSuccess && attempt["outcome"] != delivery.OutcomeFailure {
			t.Errorf("attempt outcome = %v", attempt["outcome"])
		}
		if crossTenant := request(keyB.Secret, claim.DeliveryID); crossTenant.status != http.StatusNotFound {
			t.Errorf("cross-tenant attempts status = %d, want 404", crossTenant.status)
		}
	}
}

func createM3HTTPTestDatabase(t *testing.T, ctx context.Context, adminURL string) (string, func()) {
	t.Helper()
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	name := "relayforge_m3_http_" + strconv.FormatInt(time.Now().UnixNano(), 10)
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
