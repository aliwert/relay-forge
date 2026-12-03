package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
)

func m2Items(t *testing.T, response m1Response, key string) []any {
	t.Helper()
	items, ok := response.body[key].([]any)
	if !ok {
		t.Fatalf("response missing %q list: %s", key, response.raw)
	}
	return items
}

func TestIntegrationM2EventRoutes(t *testing.T) {
	url := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, err := postgres.New(ctx, config.DatabaseConfig{URL: url, MaxConns: 8, PingTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 21)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := postgres.NewStore(db.Pool())
	keys := auth.NewService(store)
	bootstrap := "bootstrap-test-token"
	maxBody := int64(1024)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := NewAPI(logger, tenants.NewService(store), keys, endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}}),
		events.NewService(store, maxBody),
		delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12)), bootstrap, maxBody)
	server := httptest.NewServer(observability.RequestLogging(logger)(api.Handler()))
	defer server.Close()

	client := server.Client()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", bootstrap,
		`{"name":"m2-http-a-`+suffix+`"}`)
	if tenantA.status != http.StatusCreated {
		t.Fatalf("create tenant A: %d %s", tenantA.status, tenantA.raw)
	}
	keyA := m1MapString(t, tenantA.body["api_key"].(map[string]any), "secret", tenantA.raw)
	tenantB := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", bootstrap,
		`{"name":"m2-http-b-`+suffix+`"}`)
	if tenantB.status != http.StatusCreated {
		t.Fatalf("create tenant B: %d %s", tenantB.status, tenantB.raw)
	}
	keyB := m1MapString(t, tenantB.body["api_key"].(map[string]any), "secret", tenantB.raw)

	for _, endpointURL := range []string{"https://m2a.example/hooks", "https://m2b.example/hooks"} {
		created := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints", keyA,
			`{"url":"`+endpointURL+`","event_types":["invoice.paid"]}`)
		if created.status != http.StatusCreated {
			t.Fatalf("create endpoint: %d %s", created.status, created.raw)
		}
	}

	postEvent := func(token, keyHeader, body string) m1Response {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/events", strings.NewReader(body))
		if err != nil {
			t.Fatalf("new event request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if keyHeader != "" {
			req.Header.Set("Idempotency-Key", keyHeader)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatalf("post event: %v", err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read event response: %v", err)
		}
		result := m1Response{status: response.StatusCode, raw: string(data)}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &result.body); err != nil {
				t.Fatalf("decode event response: %v", err)
			}
		}
		return result
	}

	first := postEvent(keyA, "event-1", `{"type":"invoice.paid","data":{"amount":4200,"currency":"USD"}}`)
	if first.status != http.StatusAccepted {
		t.Fatalf("first ingest: %d %s", first.status, first.raw)
	}
	eventID := m1String(t, first, "event_id")
	if first.body["deliveries_created"] != float64(2) {
		t.Errorf("deliveries_created = %v, want 2", first.body["deliveries_created"])
	}

	replayed := postEvent(keyA, "event-1", `{"type":"invoice.paid","data":{"currency":"USD","amount":4200}}`)
	if replayed.status != http.StatusAccepted || m1String(t, replayed, "event_id") != eventID {
		t.Errorf("replay = %d %s, want same event id", replayed.status, replayed.raw)
	}

	conflict := postEvent(keyA, "event-1", `{"type":"invoice.paid","data":{"amount":9999}}`)
	if conflict.status != http.StatusConflict {
		t.Errorf("conflict status = %d, want 409", conflict.status)
	}
	envelope, ok := conflict.body["error"].(map[string]any)
	if !ok || envelope["code"] != "idempotency_conflict" {
		t.Errorf("conflict envelope = %v", conflict.body)
	}

	if missing := postEvent(keyA, "", `{"type":"invoice.paid","data":{}}`); missing.status != http.StatusBadRequest {
		t.Errorf("missing key status = %d, want 400", missing.status)
	}
	if invalid := postEvent(keyA, "event-2", `{"type":"bad type","data":{}}`); invalid.status != http.StatusUnprocessableEntity {
		t.Errorf("invalid type status = %d, want 422", invalid.status)
	}
	if oversized := postEvent(keyA, "event-3", `{"type":"invoice.paid","data":{"blob":"`+strings.Repeat("x", int(maxBody))+`"}}`); oversized.status != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body status = %d, want 413", oversized.status)
	}

	got := m1Request(t, client, server.URL, http.MethodGet, "/v1/events/"+eventID, keyA, "")
	if got.status != http.StatusOK {
		t.Fatalf("get event: %d %s", got.status, got.raw)
	}
	if got.body["data"] == nil {
		t.Error("event detail missing data")
	}
	if cross := m1Request(t, client, server.URL, http.MethodGet, "/v1/events/"+eventID, keyB, ""); cross.status != http.StatusNotFound {
		t.Errorf("cross-tenant event status = %d, want 404", cross.status)
	}

	for _, keyHeader := range []string{"event-4", "event-5", "event-6"} {
		result := postEvent(keyA, keyHeader, `{"type":"invoice.paid","data":{"n":1}}`)
		if result.status != http.StatusAccepted {
			t.Fatalf("pagination setup ingest: %d %s", result.status, result.raw)
		}
	}
	page := m1Request(t, client, server.URL, http.MethodGet, "/v1/events?limit=2", keyA, "")
	if page.status != http.StatusOK || len(m2Items(t, page, "events")) != 2 {
		t.Fatalf("first page: %d %s", page.status, page.raw)
	}
	if page.body["has_more"] != true {
		t.Errorf("first page has_more = %v, want true", page.body["has_more"])
	}
	cursor := m1String(t, page, "next_cursor")
	secondPage := m1Request(t, client, server.URL, http.MethodGet, "/v1/events?limit=2&cursor="+cursor, keyA, "")
	if secondPage.status != http.StatusOK {
		t.Fatalf("second page: %d %s", secondPage.status, secondPage.raw)
	}
	if invalidPage := m1Request(t, client, server.URL, http.MethodGet, "/v1/events?cursor=!!!", keyA, ""); invalidPage.status != http.StatusBadRequest {
		t.Errorf("invalid cursor status = %d, want 400", invalidPage.status)
	}

	deliveries := m1Request(t, client, server.URL, http.MethodGet, "/v1/deliveries", keyA, "")
	if deliveries.status != http.StatusOK || len(m2Items(t, deliveries, "deliveries")) == 0 {
		t.Fatalf("list deliveries: %d %s", deliveries.status, deliveries.raw)
	}
	firstDelivery := m2Items(t, deliveries, "deliveries")[0].(map[string]any)
	deliveryID := firstDelivery["id"].(string)
	if crossDelivery := m1Request(t, client, server.URL, http.MethodGet, "/v1/deliveries/"+deliveryID, keyB, ""); crossDelivery.status != http.StatusNotFound {
		t.Errorf("cross-tenant delivery status = %d, want 404", crossDelivery.status)
	}
}
