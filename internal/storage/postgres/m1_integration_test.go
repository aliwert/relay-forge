package postgres

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
)

func TestIntegrationM1TenantsKeysAndEndpoints(t *testing.T) {
	url := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := New(ctx, config.DatabaseConfig{URL: url, MaxConns: 4, PingTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	box, err := endpoints.NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := NewStore(db.Pool())
	tenantService := tenants.NewService(store)
	keyService := auth.NewService(store)
	endpointService := endpoints.NewService(store, box, 10, endpoints.ValidationConfig{Resolver: publicResolver{}})

	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	tenantA, keyA, err := tenantService.Create(ctx, "m1-tenant-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	tenantB, keyB, err := tenantService.Create(ctx, "m1-tenant-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	var storedHash []byte
	if err := db.Pool().QueryRow(ctx, "SELECT secret_hash FROM api_keys WHERE key_prefix = $1", keyA.Prefix).Scan(&storedHash); err != nil {
		t.Fatalf("query stored key hash: %v", err)
	}
	if bytes.Contains(storedHash, []byte(keyA.Secret)) {
		t.Error("raw API key stored in database")
	}

	principalA, err := keyService.Authenticate(ctx, keyA.Secret)
	if err != nil || principalA.TenantID != tenantA.ID {
		t.Fatalf("authenticate A: %+v, %v", principalA, err)
	}
	principalB, err := keyService.Authenticate(ctx, keyB.Secret)
	if err != nil || principalB.TenantID != tenantB.ID {
		t.Fatalf("authenticate B: %+v, %v", principalB, err)
	}

	created, err := endpointService.Create(ctx, tenantA.ID, endpoints.CreateInput{
		URL:        "https://tenant-a.example/webhooks",
		EventTypes: []string{"invoice.created"},
	})
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}
	if created.SigningSecret == "" {
		t.Fatal("signing secret was not returned once")
	}

	var ciphertext []byte
	if err := db.Pool().QueryRow(ctx, "SELECT signing_secret_ciphertext FROM endpoints WHERE id = $1", created.ID).Scan(&ciphertext); err != nil {
		t.Fatalf("query endpoint ciphertext: %v", err)
	}
	if bytes.Contains(ciphertext, []byte(created.SigningSecret)) {
		t.Error("plaintext signing secret stored in database")
	}
	decrypted, err := box.Decrypt(ciphertext)
	if err != nil || decrypted != created.SigningSecret {
		t.Errorf("decrypted secret = %q, %v", decrypted, err)
	}

	if _, err := endpointService.Get(ctx, tenantA.ID, created.ID); err != nil {
		t.Fatalf("tenant A get endpoint: %v", err)
	}
	if _, err := endpointService.Get(ctx, tenantB.ID, created.ID); !errors.Is(err, endpoints.ErrNotFound) {
		t.Errorf("cross-tenant get error = %v, want ErrNotFound", err)
	}
	fromB, _, err := endpointService.List(ctx, tenantB.ID, events.Cursor{}, 20)
	if err != nil || len(fromB) != 0 {
		t.Errorf("tenant B list = %d endpoints, %v; want empty", len(fromB), err)
	}

	status := endpoints.StatusDisabled
	if _, err := endpointService.Update(ctx, tenantB.ID, created.ID, endpoints.PatchInput{Status: &status}); !errors.Is(err, endpoints.ErrNotFound) {
		t.Errorf("cross-tenant update error = %v, want ErrNotFound", err)
	}
	if err := endpointService.Delete(ctx, tenantB.ID, created.ID); !errors.Is(err, endpoints.ErrNotFound) {
		t.Errorf("cross-tenant delete error = %v, want ErrNotFound", err)
	}

	updated, err := endpointService.Update(ctx, tenantA.ID, created.ID, endpoints.PatchInput{Status: &status})
	if err != nil || updated.Status != endpoints.StatusDisabled {
		t.Fatalf("tenant A update: %+v, %v", updated, err)
	}
	if err := endpointService.Delete(ctx, tenantA.ID, created.ID); err != nil {
		t.Fatalf("tenant A delete: %v", err)
	}
	if _, err := endpointService.Get(ctx, tenantA.ID, created.ID); !errors.Is(err, endpoints.ErrNotFound) {
		t.Errorf("deleted endpoint visible: %v", err)
	}

	if err := keyService.Revoke(ctx, tenantB.ID, keyB.ID); err != nil {
		t.Fatalf("revoke key B: %v", err)
	}
	if _, err := keyService.Authenticate(ctx, keyB.Secret); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("revoked key authenticated: %v", err)
	}
}
