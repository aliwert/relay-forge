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

type m1Response struct {
	status int
	body   map[string]any
	raw    string
}

func m1Request(t *testing.T, client *http.Client, baseURL, method, path, token, body string) m1Response {
	t.Helper()
	req, err := http.NewRequest(method, baseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	result := m1Response{status: response.StatusCode, raw: string(data)}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &result.body); err != nil {
			t.Fatalf("decode response %q: %v", data, err)
		}
	}
	return result
}

func m1String(t *testing.T, response m1Response, key string) string {
	t.Helper()
	return m1MapString(t, response.body, key, response.raw)
}

func m1MapString(t *testing.T, values map[string]any, key, raw string) string {
	t.Helper()
	value, ok := values[key].(string)
	if !ok {
		t.Fatalf("response missing string %q: %s", key, raw)
	}
	return value
}

func TestIntegrationM1HTTPRoutes(t *testing.T) {
	url := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := postgres.New(ctx, config.DatabaseConfig{URL: url, MaxConns: 4, PingTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 3)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := postgres.NewStore(db.Pool())
	keys := auth.NewService(store)
	bootstrap := "bootstrap-test-token"
	api := NewAPI(slog.New(slog.NewTextHandler(io.Discard, nil)), tenants.NewService(store), keys,
		endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}}), events.NewService(store, 64*1024),
		delivery.NewService(store, 4096, delivery.NewRetryPolicy(time.Second, time.Minute, 12)), bootstrap, 64*1024)
	server := httptest.NewServer(observability.RequestLogging(slog.New(slog.NewTextHandler(io.Discard, nil)))(api.Handler()))
	defer server.Close()

	client := server.Client()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", bootstrap,
		`{"name":"http-tenant-a-`+suffix+`"}`)
	if tenantA.status != http.StatusCreated {
		t.Fatalf("create tenant A: %d %s", tenantA.status, tenantA.raw)
	}
	keyA := m1MapString(t, tenantA.body["api_key"].(map[string]any), "secret", tenantA.raw)
	tenantB := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", bootstrap,
		`{"name":"http-tenant-b-`+suffix+`"}`)
	if tenantB.status != http.StatusCreated {
		t.Fatalf("create tenant B: %d %s", tenantB.status, tenantB.raw)
	}
	keyB := m1MapString(t, tenantB.body["api_key"].(map[string]any), "secret", tenantB.raw)

	if response := m1Request(t, client, server.URL, http.MethodPost, "/v1/tenants", "",
		`{"name":"unauthorized"}`); response.status != http.StatusUnauthorized {
		t.Errorf("tenant creation without bootstrap token: %d", response.status)
	}

	list := m1Request(t, client, server.URL, http.MethodGet, "/v1/endpoints", keyA, "")
	if list.status != http.StatusOK {
		t.Fatalf("list endpoints: %d %s", list.status, list.raw)
	}

	create := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints", keyA,
		`{"url":"https://a.example/hooks","description":"primary","event_types":["a.created"]}`)
	if create.status != http.StatusCreated {
		t.Fatalf("create endpoint: %d %s", create.status, create.raw)
	}
	endpointID := m1String(t, create, "id")
	secret := m1String(t, create, "signing_secret")
	if secret == "" {
		t.Fatal("signing secret missing from create response")
	}

	get := m1Request(t, client, server.URL, http.MethodGet, "/v1/endpoints/"+endpointID, keyA, "")
	if get.status != http.StatusOK {
		t.Fatalf("get endpoint: %d %s", get.status, get.raw)
	}
	if _, leaked := get.body["signing_secret"]; leaked {
		t.Error("signing secret exposed after creation")
	}

	crossTenant := m1Request(t, client, server.URL, http.MethodGet, "/v1/endpoints/"+endpointID, keyB, "")
	if crossTenant.status != http.StatusNotFound {
		t.Errorf("cross-tenant get status = %d, want 404", crossTenant.status)
	}
	crossPatch := m1Request(t, client, server.URL, http.MethodPatch, "/v1/endpoints/"+endpointID, keyB, `{"status":"disabled"}`)
	if crossPatch.status != http.StatusNotFound {
		t.Errorf("cross-tenant patch status = %d, want 404", crossPatch.status)
	}
	crossDelete := m1Request(t, client, server.URL, http.MethodDelete, "/v1/endpoints/"+endpointID, keyB, "")
	if crossDelete.status != http.StatusNotFound {
		t.Errorf("cross-tenant delete status = %d, want 404", crossDelete.status)
	}

	invalidURL := m1Request(t, client, server.URL, http.MethodPost, "/v1/endpoints", keyA,
		`{"url":"http://a.example/hooks","event_types":["a.created"]}`)
	if invalidURL.status != http.StatusUnprocessableEntity {
		t.Errorf("invalid URL status = %d, want 422", invalidURL.status)
	}
	if invalidURL.body["request_id"] == nil {
		t.Error("error envelope missing request_id")
	}

	keyID := m1MapString(t, tenantA.body["api_key"].(map[string]any), "id", tenantA.raw)
	revoked := m1Request(t, client, server.URL, http.MethodPost, "/v1/api-keys/"+keyID+"/revoke", keyA, "")
	if revoked.status != http.StatusNoContent {
		t.Fatalf("revoke key: %d %s", revoked.status, revoked.raw)
	}
	if after := m1Request(t, client, server.URL, http.MethodGet, "/v1/endpoints", keyA, ""); after.status != http.StatusUnauthorized {
		t.Errorf("revoked key status = %d, want 401", after.status)
	}
}
