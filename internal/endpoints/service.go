package endpoints

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/netpolicy"
)

var (
	ErrNotFound     = errors.New("endpoint not found")
	ErrLimitReached = errors.New("endpoint limit reached")
)

const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
	secretBytes    = 32
)

type ValidationConfig struct {
	AllowHTTP bool
	Resolver  netpolicy.Resolver
}

type Endpoint struct {
	ID                   string
	TenantID             string
	URL                  string
	Description          string
	EventTypes           []string
	Status               string
	SigningSecretVersion int
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type CreatedEndpoint struct {
	Endpoint
	SigningSecret string
}

type RotatedSecret struct {
	Version int
	Secret  string
}

type CreateInput struct {
	URL         string
	Description string
	EventTypes  []string
}

type PatchInput struct {
	URL         *string
	Description *string
	EventTypes  *[]string
	Status      *string
}

type Store interface {
	CreateEndpoint(ctx context.Context, endpoint Endpoint, ciphertext []byte) (Endpoint, error)
	ListEndpoints(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]Endpoint, bool, error)
	GetEndpoint(ctx context.Context, tenantID, id string) (Endpoint, error)
	UpdateEndpoint(ctx context.Context, tenantID, id string, patch PatchInput, now time.Time) (Endpoint, error)
	DeleteEndpoint(ctx context.Context, tenantID, id string, now time.Time) (bool, error)
	CountActiveEndpoints(ctx context.Context, tenantID string) (int, error)
	RotateEndpointSecret(ctx context.Context, tenantID, id string, ciphertext []byte, now time.Time) (int, error)
}

type Service struct {
	store        Store
	box          *SecretBox
	maxEndpoints int
	allowHTTP    bool
	resolver     netpolicy.Resolver
	now          func() time.Time
}

func NewService(store Store, box *SecretBox, maxEndpoints int, validation ...ValidationConfig) *Service {
	service := &Service{store: store, box: box, maxEndpoints: maxEndpoints, now: time.Now}
	if len(validation) > 0 {
		service.allowHTTP = validation[0].AllowHTTP
		service.resolver = validation[0].Resolver
	}
	return service
}

func (s *Service) Create(ctx context.Context, tenantID string, input CreateInput) (CreatedEndpoint, error) {
	url, err := s.validateURL(ctx, input.URL)
	if err != nil {
		return CreatedEndpoint{}, err
	}
	description, err := ValidateDescription(input.Description)
	if err != nil {
		return CreatedEndpoint{}, err
	}
	eventTypes, err := ValidateEventTypes(input.EventTypes)
	if err != nil {
		return CreatedEndpoint{}, err
	}

	count, err := s.store.CountActiveEndpoints(ctx, tenantID)
	if err != nil {
		return CreatedEndpoint{}, fmt.Errorf("count endpoints: %w", err)
	}
	if count >= s.maxEndpoints {
		return CreatedEndpoint{}, ErrLimitReached
	}

	secret, err := generateSecret()
	if err != nil {
		return CreatedEndpoint{}, fmt.Errorf("generate signing secret: %w", err)
	}
	ciphertext, err := s.box.Encrypt(secret)
	if err != nil {
		return CreatedEndpoint{}, fmt.Errorf("encrypt signing secret: %w", err)
	}

	now := s.now().UTC()
	created, err := s.store.CreateEndpoint(ctx, Endpoint{
		TenantID:             tenantID,
		URL:                  url,
		Description:          description,
		EventTypes:           eventTypes,
		Status:               StatusActive,
		SigningSecretVersion: 1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, ciphertext)
	if err != nil {
		return CreatedEndpoint{}, fmt.Errorf("create endpoint: %w", err)
	}
	return CreatedEndpoint{Endpoint: created, SigningSecret: secret}, nil
}

func (s *Service) List(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]Endpoint, bool, error) {
	endpoints, hasMore, err := s.store.ListEndpoints(ctx, tenantID, cursor, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list endpoints: %w", err)
	}
	return endpoints, hasMore, nil
}

func (s *Service) Get(ctx context.Context, tenantID, id string) (Endpoint, error) {
	endpoint, err := s.store.GetEndpoint(ctx, tenantID, id)
	if err != nil {
		return Endpoint{}, fmt.Errorf("get endpoint: %w", err)
	}
	return endpoint, nil
}

func (s *Service) Update(ctx context.Context, tenantID, id string, patch PatchInput) (Endpoint, error) {
	if patch.URL != nil {
		url, err := s.validateURL(ctx, *patch.URL)
		if err != nil {
			return Endpoint{}, err
		}
		*patch.URL = url
	}
	if patch.Description != nil {
		description, err := ValidateDescription(*patch.Description)
		if err != nil {
			return Endpoint{}, err
		}
		*patch.Description = description
	}
	if patch.EventTypes != nil {
		eventTypes, err := ValidateEventTypes(*patch.EventTypes)
		if err != nil {
			return Endpoint{}, err
		}
		*patch.EventTypes = eventTypes
	}
	if patch.Status != nil && !ValidStatus(*patch.Status) {
		return Endpoint{}, ErrInvalidStatus
	}

	updated, err := s.store.UpdateEndpoint(ctx, tenantID, id, patch, s.now().UTC())
	if err != nil {
		return Endpoint{}, fmt.Errorf("update endpoint: %w", err)
	}
	return updated, nil
}

func (s *Service) Delete(ctx context.Context, tenantID, id string) error {
	deleted, err := s.store.DeleteEndpoint(ctx, tenantID, id, s.now().UTC())
	if err != nil {
		return fmt.Errorf("delete endpoint: %w", err)
	}
	if !deleted {
		return ErrNotFound
	}
	return nil
}

func (s *Service) RotateSecret(ctx context.Context, tenantID, id string) (RotatedSecret, error) {
	secret, err := generateSecret()
	if err != nil {
		return RotatedSecret{}, fmt.Errorf("generate signing secret: %w", err)
	}
	ciphertext, err := s.box.Encrypt(secret)
	if err != nil {
		return RotatedSecret{}, fmt.Errorf("encrypt signing secret: %w", err)
	}
	version, err := s.store.RotateEndpointSecret(ctx, tenantID, id, ciphertext, s.now().UTC())
	if err != nil {
		return RotatedSecret{}, fmt.Errorf("rotate signing secret: %w", err)
	}
	return RotatedSecret{Version: version, Secret: secret}, nil
}

func (s *Service) validateURL(ctx context.Context, raw string) (string, error) {
	url, err := ValidateURLWithScheme(raw, s.allowHTTP)
	if err != nil {
		return "", err
	}
	if _, err := netpolicy.Validate(ctx, url, s.allowHTTP, s.resolver); err != nil {
		return "", ErrInvalidURL
	}
	return url, nil
}

func generateSecret() (string, error) {
	buf := make([]byte, secretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
