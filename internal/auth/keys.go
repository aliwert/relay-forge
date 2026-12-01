package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrKeyNotFound        = errors.New("api key not found")
)

const (
	keySecretBytes = 32
	keyPrefixChars = 12
	keyPrefixText  = "rfk_"
)

type KeyRecord struct {
	ID         string
	TenantID   string
	Prefix     string
	SecretHash []byte
}

type Store interface {
	InsertKey(ctx context.Context, tenantID, prefix, name string, hash []byte, createdAt time.Time) (string, error)
	FindActiveByPrefix(ctx context.Context, prefix string) ([]KeyRecord, error)
	MarkUsed(ctx context.Context, id, tenantID string, usedAt time.Time) error
	RevokeKey(ctx context.Context, id, tenantID string, revokedAt time.Time) (bool, error)
}

type Principal struct {
	TenantID string
	KeyID    string
}

type CreatedKey struct {
	ID        string
	Prefix    string
	Secret    string
	CreatedAt time.Time
}

type Service struct {
	store Store
	now   func() time.Time
}

func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

func (s *Service) Create(ctx context.Context, tenantID, name string) (CreatedKey, error) {
	prefix, secret, hash, err := Generate()
	if err != nil {
		return CreatedKey{}, fmt.Errorf("generate api key: %w", err)
	}
	createdAt := s.now().UTC()
	id, err := s.store.InsertKey(ctx, tenantID, prefix, name, hash, createdAt)
	if err != nil {
		return CreatedKey{}, fmt.Errorf("insert api key: %w", err)
	}
	return CreatedKey{ID: id, Prefix: prefix, Secret: secret, CreatedAt: createdAt}, nil
}

func (s *Service) Authenticate(ctx context.Context, token string) (Principal, error) {
	if !validSecret(token) {
		return Principal{}, ErrInvalidCredentials
	}

	hash := Hash(token)
	records, err := s.store.FindActiveByPrefix(ctx, token[:keyPrefixChars])
	if err != nil {
		return Principal{}, fmt.Errorf("find api key: %w", err)
	}

	var matched *KeyRecord
	for i := range records {
		if subtle.ConstantTimeCompare(records[i].SecretHash, hash) == 1 {
			matched = &records[i]
			break
		}
	}
	if matched == nil {
		return Principal{}, ErrInvalidCredentials
	}

	if err := s.store.MarkUsed(ctx, matched.ID, matched.TenantID, s.now().UTC()); err != nil {
		return Principal{}, fmt.Errorf("mark api key used: %w", err)
	}
	return Principal{TenantID: matched.TenantID, KeyID: matched.ID}, nil
}

func (s *Service) Revoke(ctx context.Context, tenantID, keyID string) error {
	revoked, err := s.store.RevokeKey(ctx, keyID, tenantID, s.now().UTC())
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	if !revoked {
		return ErrKeyNotFound
	}
	return nil
}

func Generate() (prefix, secret string, hash []byte, err error) {
	buf := make([]byte, keySecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", nil, err
	}
	secret = keyPrefixText + base64.RawURLEncoding.EncodeToString(buf)
	prefix = secret[:keyPrefixChars]
	return prefix, secret, Hash(secret), nil
}

func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func Prefix(secret string) string {
	if !validSecret(secret) {
		return ""
	}
	return secret[:keyPrefixChars]
}

func BearerToken(header string) (string, bool) {
	token, ok := BearerValue(header)
	if !ok {
		return "", false
	}
	return token, validSecret(token)
}

func BearerValue(header string) (string, bool) {
	const scheme = "bearer "
	if len(header) < len(scheme) || !strings.EqualFold(header[:len(scheme)], scheme) {
		return "", false
	}
	token := strings.TrimSpace(header[len(scheme):])
	return token, token != ""
}

func validSecret(secret string) bool {
	if !strings.HasPrefix(secret, keyPrefixText) {
		return false
	}
	encoded := strings.TrimPrefix(secret, keyPrefixText)
	if len(encoded) != base64.RawURLEncoding.EncodedLen(keySecretBytes) {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(encoded)
	return err == nil
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	return principal, ok
}
