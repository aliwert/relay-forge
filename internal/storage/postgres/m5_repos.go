package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/jackc/pgx/v5"
)

func (s *Store) RotateEndpointSecret(ctx context.Context, tenantID, id string, ciphertext []byte, now time.Time) (int, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return 0, endpoints.ErrNotFound
	}
	endpointUUID, err := parseUUID(id)
	if err != nil {
		return 0, endpoints.ErrNotFound
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin secret rotation: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	var version int
	err = tx.QueryRow(ctx, `
		SELECT signing_secret_version FROM endpoints
		WHERE id = $1 AND tenant_id = $2 AND deleted_at IS NULL
		FOR UPDATE`, endpointUUID, tenantUUID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, endpoints.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("query current secret version: %w", err)
	}
	next := version + 1

	if _, err := tx.Exec(ctx, `
		UPDATE endpoint_secrets SET status = 'retired'
		WHERE tenant_id = $1 AND endpoint_id = $2 AND status = 'active'`, tenantUUID, endpointUUID); err != nil {
		return 0, fmt.Errorf("retire old secrets: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO endpoint_secrets (id, tenant_id, endpoint_id, version, ciphertext, status, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, 'active', $5)`,
		tenantUUID, endpointUUID, next, ciphertext, now); err != nil {
		return 0, fmt.Errorf("insert rotated secret: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE endpoints
		SET signing_secret_ciphertext = $3, signing_secret_version = $4, updated_at = $5
		WHERE id = $1 AND tenant_id = $2`, endpointUUID, tenantUUID, ciphertext, next, now); err != nil {
		return 0, fmt.Errorf("update current secret: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit secret rotation: %w", err)
	}
	return next, nil
}

func (s *Store) IncrementRateLimit(ctx context.Context, tenantID, bucket string, window time.Time) (int, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return 0, fmt.Errorf("invalid tenant id: %w", err)
	}
	var count int
	err = s.pool.QueryRow(ctx, `
		INSERT INTO rate_limit_counters (tenant_id, bucket, window_start, count)
		VALUES ($1, $2, $3, 1)
		ON CONFLICT (tenant_id, bucket, window_start)
		DO UPDATE SET count = rate_limit_counters.count + 1
		RETURNING count`, tenantUUID, bucket, window).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("increment rate limit: %w", err)
	}
	return count, nil
}
