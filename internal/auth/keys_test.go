package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type memoryStore struct {
	records map[string]KeyRecord
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: make(map[string]KeyRecord)}
}

func (m *memoryStore) InsertKey(_ context.Context, tenantID, prefix, name string, hash []byte, createdAt time.Time) (string, error) {
	id := "key-" + prefix
	m.records[id] = KeyRecord{ID: id, TenantID: tenantID, Prefix: prefix, SecretHash: hash}
	return id, nil
}

func (m *memoryStore) FindActiveByPrefix(_ context.Context, prefix string) ([]KeyRecord, error) {
	var result []KeyRecord
	for _, record := range m.records {
		if record.Prefix == prefix {
			result = append(result, record)
		}
	}
	return result, nil
}

func (m *memoryStore) MarkUsed(context.Context, string, string, time.Time) error {
	return nil
}

func (m *memoryStore) RevokeKey(_ context.Context, id, tenantID string, _ time.Time) (bool, error) {
	record, ok := m.records[id]
	if !ok || record.TenantID != tenantID {
		return false, nil
	}
	delete(m.records, id)
	return true, nil
}

func TestGenerateProducesHashOnlyMaterial(t *testing.T) {
	prefix, secret, hash, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !strings.HasPrefix(secret, "rfk_") || Prefix(secret) != prefix {
		t.Errorf("secret/prefix mismatch: %q %q", secret, prefix)
	}
	if bytes.Contains(hash, []byte(secret)) {
		t.Error("hash contains plaintext secret")
	}
	if !bytes.Equal(hash, Hash(secret)) {
		t.Error("Hash is not deterministic")
	}
}

func TestAuthenticateValidAndInvalid(t *testing.T) {
	store := newMemoryStore()
	service := NewService(store)

	created, err := service.Create(context.Background(), "tenant-a", "ci")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	principal, err := service.Authenticate(context.Background(), created.Secret)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if principal.TenantID != "tenant-a" || principal.KeyID != created.ID {
		t.Errorf("principal = %+v, want tenant-a/%s", principal, created.ID)
	}

	if _, err := service.Authenticate(context.Background(), created.Secret+"x"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("tampered key error = %v, want ErrInvalidCredentials", err)
	}
	if _, err := service.Authenticate(context.Background(), "not-a-key"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("malformed key error = %v, want ErrInvalidCredentials", err)
	}
}

func TestRevokedKeyCannotAuthenticate(t *testing.T) {
	store := newMemoryStore()
	service := NewService(store)
	created, err := service.Create(context.Background(), "tenant-a", "ci")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := service.Revoke(context.Background(), "tenant-a", created.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := service.Authenticate(context.Background(), created.Secret); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("error = %v, want ErrInvalidCredentials after revocation", err)
	}
	if err := service.Revoke(context.Background(), "tenant-b", created.ID); !errors.Is(err, ErrKeyNotFound) {
		t.Errorf("cross-tenant revoke error = %v, want ErrKeyNotFound", err)
	}
}

func TestBearerParsing(t *testing.T) {
	_, secret, _, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if token, ok := BearerToken("Bearer " + secret); !ok || token != secret {
		t.Errorf("BearerToken = %q, %v", token, ok)
	}
	if _, ok := BearerToken("Basic abc"); ok {
		t.Error("Basic header was accepted")
	}
	if token, ok := BearerValue("bearer bootstrap-token"); !ok || token != "bootstrap-token" {
		t.Errorf("BearerValue = %q, %v", token, ok)
	}
}
