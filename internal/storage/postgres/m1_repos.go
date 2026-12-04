package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

type scanner interface {
	Scan(dest ...any) error
}

func parseUUID(value string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		return pgtype.UUID{}, err
	}
	return id, nil
}

func (s *Store) CreateWithKey(ctx context.Context, name, status, keyName, keyPrefix string, keyHash []byte, now time.Time) (tenants.Tenant, string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return tenants.Tenant{}, "", fmt.Errorf("begin tenant creation: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	var tenant tenants.Tenant
	var tenantID pgtype.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO tenants (id, name, status, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $3)
		RETURNING id, name, status, created_at, updated_at`, name, status, now).
		Scan(&tenantID, &tenant.Name, &tenant.Status, &tenant.CreatedAt, &tenant.UpdatedAt)
	if err != nil {
		return tenants.Tenant{}, "", fmt.Errorf("insert tenant: %w", err)
	}

	var keyID pgtype.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO api_keys (id, tenant_id, key_prefix, secret_hash, name, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)
		RETURNING id`, tenantID, keyPrefix, keyHash, keyName, now).Scan(&keyID)
	if err != nil {
		return tenants.Tenant{}, "", fmt.Errorf("insert api key: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return tenants.Tenant{}, "", fmt.Errorf("commit tenant creation: %w", err)
	}
	tenant.ID = tenantID.String()
	return tenant, keyID.String(), nil
}

func (s *Store) GetTenant(ctx context.Context, id string) (tenants.Tenant, error) {
	uuid, err := parseUUID(id)
	if err != nil {
		return tenants.Tenant{}, tenants.ErrNotFound
	}
	var tenant tenants.Tenant
	var foundID pgtype.UUID
	err = s.pool.QueryRow(ctx, `
		SELECT id, name, status, created_at, updated_at
		FROM tenants WHERE id = $1`, uuid).
		Scan(&foundID, &tenant.Name, &tenant.Status, &tenant.CreatedAt, &tenant.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return tenants.Tenant{}, tenants.ErrNotFound
	}
	if err != nil {
		return tenants.Tenant{}, fmt.Errorf("query tenant: %w", err)
	}
	tenant.ID = foundID.String()
	return tenant, nil
}

func (s *Store) InsertKey(ctx context.Context, tenantID, prefix, name string, hash []byte, createdAt time.Time) (string, error) {
	uuid, err := parseUUID(tenantID)
	if err != nil {
		return "", fmt.Errorf("invalid tenant id: %w", err)
	}
	var id pgtype.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO api_keys (id, tenant_id, key_prefix, secret_hash, name, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)
		RETURNING id`, uuid, prefix, hash, name, createdAt).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("insert api key: %w", err)
	}
	return id.String(), nil
}

func (s *Store) FindActiveByPrefix(ctx context.Context, prefix string) ([]auth.KeyRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, tenant_id, key_prefix, secret_hash
		FROM api_keys
		WHERE key_prefix = $1 AND revoked_at IS NULL`, prefix)
	if err != nil {
		return nil, fmt.Errorf("query api keys: %w", err)
	}
	defer rows.Close()

	var records []auth.KeyRecord
	for rows.Next() {
		var record auth.KeyRecord
		var id, tenantID pgtype.UUID
		if err := rows.Scan(&id, &tenantID, &record.Prefix, &record.SecretHash); err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		record.ID = id.String()
		record.TenantID = tenantID.String()
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read api keys: %w", err)
	}
	return records, nil
}

func (s *Store) MarkUsed(ctx context.Context, id, tenantID string, usedAt time.Time) error {
	keyID, err := parseUUID(id)
	if err != nil {
		return fmt.Errorf("invalid api key id: %w", err)
	}
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return fmt.Errorf("invalid tenant id: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE api_keys SET last_used_at = $3
		WHERE id = $1 AND tenant_id = $2 AND revoked_at IS NULL`, keyID, tenantUUID, usedAt); err != nil {
		return fmt.Errorf("mark api key used: %w", err)
	}
	return nil
}

func (s *Store) RevokeKey(ctx context.Context, id, tenantID string, revokedAt time.Time) (bool, error) {
	keyID, err := parseUUID(id)
	if err != nil {
		return false, nil
	}
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE api_keys SET revoked_at = $3
		WHERE id = $1 AND tenant_id = $2 AND revoked_at IS NULL`, keyID, tenantUUID, revokedAt)
	if err != nil {
		return false, fmt.Errorf("revoke api key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) CreateEndpoint(ctx context.Context, endpoint endpoints.Endpoint, ciphertext []byte) (endpoints.Endpoint, error) {
	tenantUUID, err := parseUUID(endpoint.TenantID)
	if err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("invalid tenant id: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("begin create endpoint: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	var id pgtype.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO endpoints (
			id, tenant_id, url, description, event_types,
			signing_secret_ciphertext, signing_secret_version, status, created_at, updated_at)
		VALUES (
			gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $8)
		RETURNING id`, tenantUUID, endpoint.URL, endpoint.Description, endpoint.EventTypes,
		ciphertext, endpoint.SigningSecretVersion, endpoint.Status, endpoint.CreatedAt).Scan(&id)
	if err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("insert endpoint: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO endpoint_secrets (id, tenant_id, endpoint_id, version, ciphertext, status, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, 'active', $5)`,
		tenantUUID, id, endpoint.SigningSecretVersion, ciphertext, endpoint.CreatedAt); err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("insert endpoint secret: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("commit create endpoint: %w", err)
	}

	endpoint.ID = id.String()
	return endpoint, nil
}

func (s *Store) ListEndpoints(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]endpoints.Endpoint, bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return nil, false, fmt.Errorf("invalid tenant id: %w", err)
	}
	query := `
		SELECT id, tenant_id, url, COALESCE(description, ''), event_types, status, signing_secret_version, created_at, updated_at
		FROM endpoints
		WHERE tenant_id = $1 AND deleted_at IS NULL`
	args := []any{tenantUUID}
	if cursor.ID != "" {
		cursorUUID, err := parseUUID(cursor.ID)
		if err != nil {
			return nil, false, events.ErrInvalidCursor
		}
		args = append(args, cursor.CreatedAt, cursorUUID)
		query += ` AND (created_at, id) < ($2::timestamptz, $3::uuid)`
	}
	args = append(args, limit+1)
	query += ` ORDER BY created_at DESC, id DESC LIMIT $` + strconv.Itoa(len(args))

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query endpoints: %w", err)
	}
	defer rows.Close()

	var result []endpoints.Endpoint
	for rows.Next() {
		endpoint, err := scanEndpoint(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, endpoint)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read endpoints: %w", err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func (s *Store) GetEndpoint(ctx context.Context, tenantID, id string) (endpoints.Endpoint, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}
	endpointUUID, err := parseUUID(id)
	if err != nil {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}
	endpoint, err := scanEndpoint(s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, url, COALESCE(description, ''), event_types, status, signing_secret_version, created_at, updated_at
		FROM endpoints
		WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL`, endpointUUID, tenantUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}
	if err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("query endpoint: %w", err)
	}
	return endpoint, nil
}

func (s *Store) UpdateEndpoint(ctx context.Context, tenantID, id string, patch endpoints.PatchInput, now time.Time) (endpoints.Endpoint, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}
	endpointUUID, err := parseUUID(id)
	if err != nil {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}

	var url *string
	if patch.URL != nil {
		url = patch.URL
	}
	var description *string
	clearDescription := false
	if patch.Description != nil {
		description = patch.Description
		clearDescription = *description == ""
	}
	var eventTypes []string
	if patch.EventTypes != nil {
		eventTypes = *patch.EventTypes
	}
	var status *string
	if patch.Status != nil {
		status = patch.Status
	}

	endpoint, err := scanEndpoint(s.pool.QueryRow(ctx, `
		UPDATE endpoints SET
			url = COALESCE($3::text, url),
			description = CASE WHEN $4::boolean THEN '' ELSE COALESCE($5::text, description) END,
			event_types = COALESCE($6::text[], event_types),
			status = COALESCE($7::text, status),
			updated_at = $8
		WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL
		RETURNING id, tenant_id, url, COALESCE(description, ''), event_types, status, signing_secret_version, created_at, updated_at`,
		endpointUUID, tenantUUID, url, clearDescription, description, eventTypes, status, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return endpoints.Endpoint{}, endpoints.ErrNotFound
	}
	if err != nil {
		return endpoints.Endpoint{}, fmt.Errorf("update endpoint: %w", err)
	}
	return endpoint, nil
}

func (s *Store) DeleteEndpoint(ctx context.Context, tenantID, id string, now time.Time) (bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return false, nil
	}
	endpointUUID, err := parseUUID(id)
	if err != nil {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE endpoints SET status = 'disabled', deleted_at = $3, updated_at = $3
		WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL`, endpointUUID, tenantUUID, now)
	if err != nil {
		return false, fmt.Errorf("delete endpoint: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) CountActiveEndpoints(ctx context.Context, tenantID string) (int, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return 0, fmt.Errorf("invalid tenant id: %w", err)
	}
	var count int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)::int FROM endpoints
		WHERE tenant_id = $1 AND status = 'active' AND deleted_at IS NULL`, tenantUUID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count endpoints: %w", err)
	}
	return count, nil
}

func scanEndpoint(row scanner) (endpoints.Endpoint, error) {
	var endpoint endpoints.Endpoint
	var id, tenantID pgtype.UUID
	err := row.Scan(&id, &tenantID, &endpoint.URL, &endpoint.Description,
		&endpoint.EventTypes, &endpoint.Status, &endpoint.SigningSecretVersion,
		&endpoint.CreatedAt, &endpoint.UpdatedAt)
	if err != nil {
		return endpoints.Endpoint{}, err
	}
	endpoint.ID = id.String()
	endpoint.TenantID = tenantID.String()
	return endpoint, nil
}
