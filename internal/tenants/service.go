package tenants

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
)

var (
	ErrInvalidName = errors.New("invalid tenant name")
	ErrNotFound    = errors.New("tenant not found")
)

const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
	maxNameLength   = 200
)

type Tenant struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Store interface {
	CreateWithKey(ctx context.Context, name, status, keyName, keyPrefix string, keyHash []byte, now time.Time) (Tenant, string, error)
	GetTenant(ctx context.Context, id string) (Tenant, error)
}

type Service struct {
	store Store
	now   func() time.Time
}

func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

func (s *Service) Create(ctx context.Context, name string) (Tenant, auth.CreatedKey, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxNameLength {
		return Tenant{}, auth.CreatedKey{}, ErrInvalidName
	}

	prefix, secret, hash, err := auth.Generate()
	if err != nil {
		return Tenant{}, auth.CreatedKey{}, fmt.Errorf("generate api key: %w", err)
	}

	now := s.now().UTC()
	tenant, keyID, err := s.store.CreateWithKey(ctx, name, StatusActive, "initial", prefix, hash, now)
	if err != nil {
		return Tenant{}, auth.CreatedKey{}, fmt.Errorf("create tenant: %w", err)
	}
	return tenant, auth.CreatedKey{ID: keyID, Prefix: prefix, Secret: secret, CreatedAt: now}, nil
}

func (s *Service) Get(ctx context.Context, id string) (Tenant, error) {
	tenant, err := s.store.GetTenant(ctx, id)
	if err != nil {
		return Tenant{}, fmt.Errorf("get tenant: %w", err)
	}
	return tenant, nil
}
