package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aliwert/relay-forge/internal/events"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Store) Ingest(ctx context.Context, tenantID, eventType, idempotencyKey string, requestHash, payload []byte, now time.Time) (result events.IngestionResult, err error) {
	ctx, span := startDBSpan(ctx, "db.ingest_event")
	defer func() { endDBSpan(span, err) }()

	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return events.IngestionResult{}, fmt.Errorf("invalid tenant id: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return events.IngestionResult{}, fmt.Errorf("begin ingest: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	var eventID pgtype.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO events (id, tenant_id, event_type, idempotency_key, request_hash, payload, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5::jsonb, $6)
		ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
		RETURNING id`, tenantUUID, eventType, idempotencyKey, requestHash, payload, now).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		var existingID pgtype.UUID
		var storedHash []byte
		err = tx.QueryRow(ctx, `
			SELECT id, request_hash FROM events
			WHERE tenant_id = $1 AND idempotency_key = $2`, tenantUUID, idempotencyKey).
			Scan(&existingID, &storedHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return events.IngestionResult{}, errors.New("existing idempotent event disappeared")
		}
		if err != nil {
			return events.IngestionResult{}, fmt.Errorf("query idempotent event: %w", err)
		}
		if !bytes.Equal(storedHash, requestHash) {
			return events.IngestionResult{}, events.ErrIdempotencyConflict
		}
		var count int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)::int FROM deliveries
			WHERE tenant_id = $1 AND event_id = $2`, tenantUUID, existingID).Scan(&count); err != nil {
			return events.IngestionResult{}, fmt.Errorf("count deliveries: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return events.IngestionResult{}, fmt.Errorf("commit idempotent ingest: %w", err)
		}
		return events.IngestionResult{EventID: existingID.String(), DeliveriesCreated: count, Replayed: true}, nil
	}
	if err != nil {
		return events.IngestionResult{}, fmt.Errorf("insert event: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO deliveries (
			id, tenant_id, event_id, endpoint_id, state, attempt_count,
			next_attempt_at, created_at, updated_at)
		SELECT gen_random_uuid(), $1, $2, id, 'pending', 0, $3, $3, $3
		FROM endpoints
		WHERE tenant_id = $1
		  AND status = 'active'
		  AND deleted_at IS NULL
		  AND event_types @> ARRAY[$4::text]`, tenantUUID, eventID, now, eventType)
	if err != nil {
		return events.IngestionResult{}, fmt.Errorf("insert deliveries: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return events.IngestionResult{}, fmt.Errorf("commit ingest: %w", err)
	}
	return events.IngestionResult{EventID: eventID.String(), DeliveriesCreated: int(tag.RowsAffected())}, nil
}

func (s *Store) FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string, requestHash []byte) (events.IngestionResult, bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return events.IngestionResult{}, false, fmt.Errorf("invalid tenant id: %w", err)
	}

	var eventID pgtype.UUID
	var storedHash []byte
	var count int
	err = s.pool.QueryRow(ctx, `
		SELECT id, request_hash,
		       (SELECT count(*)::int FROM deliveries d
		        WHERE d.tenant_id = e.tenant_id AND d.event_id = e.id)
		FROM events e
		WHERE e.tenant_id = $1 AND e.idempotency_key = $2`, tenantUUID, idempotencyKey).
		Scan(&eventID, &storedHash, &count)
	if errors.Is(err, pgx.ErrNoRows) {
		return events.IngestionResult{}, false, nil
	}
	if err != nil {
		return events.IngestionResult{}, false, fmt.Errorf("find idempotent event: %w", err)
	}
	if !bytes.Equal(storedHash, requestHash) {
		return events.IngestionResult{}, false, events.ErrIdempotencyConflict
	}
	return events.IngestionResult{EventID: eventID.String(), DeliveriesCreated: count, Replayed: true}, true, nil
}

func (s *Store) GetEvent(ctx context.Context, tenantID, id string) (events.Event, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return events.Event{}, events.ErrNotFound
	}
	eventUUID, err := parseUUID(id)
	if err != nil {
		return events.Event{}, events.ErrNotFound
	}
	event, err := scanEvent(s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, event_type, payload::text, created_at
		FROM events
		WHERE id = $1 AND tenant_id = $2`, eventUUID, tenantUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return events.Event{}, events.ErrNotFound
	}
	if err != nil {
		return events.Event{}, fmt.Errorf("query event: %w", err)
	}
	return event, nil
}

func (s *Store) ListEvents(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]events.Event, bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return nil, false, fmt.Errorf("invalid tenant id: %w", err)
	}
	query := `SELECT id, tenant_id, event_type, payload::text, created_at FROM events WHERE tenant_id = $1`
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
		return nil, false, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	var result []events.Event
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, event)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read events: %w", err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func (s *Store) GetDelivery(ctx context.Context, tenantID, id string) (events.Delivery, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return events.Delivery{}, events.ErrNotFound
	}
	deliveryUUID, err := parseUUID(id)
	if err != nil {
		return events.Delivery{}, events.ErrNotFound
	}
	delivery, err := scanDelivery(s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, event_id, endpoint_id, state, attempt_count, next_attempt_at, created_at
		FROM deliveries
		WHERE id = $1 AND tenant_id = $2`, deliveryUUID, tenantUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return events.Delivery{}, events.ErrNotFound
	}
	if err != nil {
		return events.Delivery{}, fmt.Errorf("query delivery: %w", err)
	}
	return delivery, nil
}

func (s *Store) ListDeliveries(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]events.Delivery, bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return nil, false, fmt.Errorf("invalid tenant id: %w", err)
	}
	query := `SELECT id, tenant_id, event_id, endpoint_id, state, attempt_count, next_attempt_at, created_at FROM deliveries WHERE tenant_id = $1`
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
		return nil, false, fmt.Errorf("query deliveries: %w", err)
	}
	defer rows.Close()

	var result []events.Delivery
	for rows.Next() {
		delivery, err := scanDelivery(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read deliveries: %w", err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func scanEvent(row scanner) (events.Event, error) {
	var event events.Event
	var id, tenantID pgtype.UUID
	var payload string
	err := row.Scan(&id, &tenantID, &event.EventType, &payload, &event.CreatedAt)
	if err != nil {
		return events.Event{}, err
	}
	event.ID = id.String()
	event.TenantID = tenantID.String()
	event.Payload = []byte(payload)
	return event, nil
}

func scanDelivery(row scanner) (events.Delivery, error) {
	var delivery events.Delivery
	var id, tenantID, eventID, endpointID pgtype.UUID
	err := row.Scan(&id, &tenantID, &eventID, &endpointID, &delivery.State,
		&delivery.AttemptCount, &delivery.NextAttemptAt, &delivery.CreatedAt)
	if err != nil {
		return events.Delivery{}, err
	}
	delivery.ID = id.String()
	delivery.TenantID = tenantID.String()
	delivery.EventID = eventID.String()
	delivery.EndpointID = endpointID.String()
	return delivery, nil
}
