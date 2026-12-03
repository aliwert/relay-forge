package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Store) ClaimDue(ctx context.Context, owner string, leaseDuration time.Duration, now time.Time, limit int) (claims []delivery.Claim, err error) {
	ctx, span := startDBSpan(ctx, "db.claim_due")
	defer func() { endDBSpan(span, err) }()

	if limit < 1 {
		return nil, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	rows, err := tx.Query(ctx, `
		SELECT id FROM deliveries
		WHERE (state IN ('pending', 'retry_wait')
		       AND next_attempt_at <= $1
		       AND (lease_token IS NULL OR lease_expires_at <= $1))
		   OR (state = 'leased' AND lease_expires_at <= $1)
		ORDER BY next_attempt_at, id
		LIMIT $2
		FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("select due deliveries: %w", err)
	}
	var ids []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan due delivery: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read due deliveries: %w", err)
	}

	expiresAt := now.Add(leaseDuration)
	claims = make([]delivery.Claim, 0, len(ids))
	for _, id := range ids {
		claim, ok, err := s.claimOne(ctx, tx, id, owner, now, expiresAt)
		if err != nil {
			return nil, err
		}
		if ok {
			claims = append(claims, claim)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit claim: %w", err)
	}
	return claims, nil
}

func (s *Store) claimOne(ctx context.Context, tx pgx.Tx, id pgtype.UUID, owner string, now, expiresAt time.Time) (delivery.Claim, bool, error) {
	var claim delivery.Claim
	var tenantID, eventID, endpointID, leaseToken pgtype.UUID
	err := tx.QueryRow(ctx, `
		UPDATE deliveries
		SET state = 'leased',
		    lease_owner = $2,
		    lease_token = gen_random_uuid(),
		    lease_expires_at = $3,
		    attempt_count = attempt_count + 1,
		    updated_at = $3
		WHERE id = $1
		  AND ((state IN ('pending', 'retry_wait')
		        AND (lease_token IS NULL OR lease_expires_at <= $3))
		       OR (state = 'leased' AND lease_expires_at <= $3))
		RETURNING id, tenant_id, event_id, endpoint_id, attempt_count, lease_token, lease_expires_at`,
		id, owner, expiresAt).
		Scan(&id, &tenantID, &eventID, &endpointID, &claim.AttemptNumber, &leaseToken, &claim.LeaseExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return delivery.Claim{}, false, nil
	}
	if err != nil {
		return delivery.Claim{}, false, fmt.Errorf("lease delivery: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO delivery_attempts (id, delivery_id, attempt_number, lease_token, started_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4)`, id, claim.AttemptNumber, leaseToken, now); err != nil {
		return delivery.Claim{}, false, fmt.Errorf("insert attempt: %w", err)
	}

	var payload string
	err = tx.QueryRow(ctx, `
		SELECT e.event_type, e.payload::text, ep.url, ep.signing_secret_ciphertext, ep.signing_secret_version
		FROM events e
		JOIN endpoints ep ON ep.tenant_id = e.tenant_id AND ep.id = $2
		WHERE e.id = $1 AND e.tenant_id = $3`, eventID, endpointID, tenantID).
		Scan(&claim.EventType, &payload, &claim.EndpointURL, &claim.SigningSecretCiphertext, &claim.SigningSecretVersion)
	if err != nil {
		return delivery.Claim{}, false, fmt.Errorf("load delivery payload: %w", err)
	}

	claim.DeliveryID = id.String()
	claim.TenantID = tenantID.String()
	claim.EventID = eventID.String()
	claim.EndpointID = endpointID.String()
	claim.LeaseOwner = owner
	claim.LeaseToken = leaseToken.String()
	claim.Payload = []byte(payload)
	return claim, true, nil
}

func (s *Store) Finalize(ctx context.Context, tenantID, deliveryID, leaseToken, state string, nextAttemptAt time.Time, outcome delivery.Outcome, now time.Time) (err error) {
	ctx, span := startDBSpan(ctx, "db.finalize_delivery")
	defer func() { endDBSpan(span, err) }()

	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return delivery.ErrStaleLease
	}
	deliveryUUID, err := parseUUID(deliveryID)
	if err != nil {
		return delivery.ErrStaleLease
	}
	tokenUUID, err := parseUUID(leaseToken)
	if err != nil {
		return delivery.ErrStaleLease
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin finalize: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	tag, err := tx.Exec(ctx, `
		UPDATE deliveries
		SET state = $4,
		    next_attempt_at = CASE WHEN $4 = 'retry_wait' THEN $8::timestamptz ELSE next_attempt_at END,
		    last_status_code = $5,
		    last_error_code = $6,
		    delivered_at = CASE WHEN $4 = 'delivered' THEN $7::timestamptz ELSE NULL END,
		    lease_owner = NULL,
		    lease_token = NULL,
		    lease_expires_at = NULL,
		    updated_at = $7
		WHERE id = $1 AND tenant_id = $2 AND lease_token = $3 AND state = 'leased'`,
		deliveryUUID, tenantUUID, tokenUUID, state,
		nullableInt(outcome.StatusCode), nullableString(outcome.ErrorCode), now, nextAttemptAt)
	if err != nil {
		return fmt.Errorf("finalize delivery row: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return delivery.ErrStaleLease
	}

	tag, err = tx.Exec(ctx, `
		UPDATE delivery_attempts
		SET finished_at = $3::timestamptz,
		    outcome = $4,
		    status_code = $5,
		    duration_ms = $6,
		    error_code = $7,
		    response_excerpt = $8,
		    secret_version = $9
		WHERE delivery_id = $1::uuid AND lease_token = $2::uuid AND finished_at IS NULL`,
		deliveryUUID, tokenUUID, now, outcome.Outcome,
		nullableInt(outcome.StatusCode), maxDurationMS(outcome.Duration),
		nullableString(outcome.ErrorCode), nullableString(string(outcome.ResponseExcerpt)),
		nullableInt(outcome.SecretVersion))
	if err != nil {
		return fmt.Errorf("finalize attempt row: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("attempt row not found for lease %s", leaseToken)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit finalize: %w", err)
	}
	return nil
}

func (s *Store) ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]delivery.Attempt, bool, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return nil, false, delivery.ErrNotFound
	}
	deliveryUUID, err := parseUUID(deliveryID)
	if err != nil {
		return nil, false, delivery.ErrNotFound
	}

	var owned int
	err = s.pool.QueryRow(ctx, `
		SELECT 1 FROM deliveries WHERE id = $1 AND tenant_id = $2`, deliveryUUID, tenantUUID).Scan(&owned)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, delivery.ErrNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("check delivery ownership: %w", err)
	}

	query := `
		SELECT id, delivery_id, attempt_number, COALESCE(outcome, ''),
		       COALESCE(status_code, 0), COALESCE(error_code, ''), COALESCE(response_excerpt, ''),
		       started_at, COALESCE(finished_at, started_at), COALESCE(duration_ms, 0)
		FROM delivery_attempts da
		WHERE da.delivery_id = $1
		  AND EXISTS (
		      SELECT 1 FROM deliveries d
		      WHERE d.id = da.delivery_id AND d.tenant_id = $2
		  )`
	args := []any{deliveryUUID, tenantUUID}
	if cursor.ID != "" {
		cursorUUID, err := parseUUID(cursor.ID)
		if err != nil {
			return nil, false, events.ErrInvalidCursor
		}
		args = append(args, cursor.CreatedAt, cursorUUID)
		query += ` AND (da.started_at, da.id) < ($3::timestamptz, $4::uuid)`
	}
	args = append(args, limit+1)
	query += ` ORDER BY da.started_at DESC, da.id DESC LIMIT $` + strconv.Itoa(len(args))

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query attempts: %w", err)
	}
	defer rows.Close()

	var result []delivery.Attempt
	for rows.Next() {
		var attempt delivery.Attempt
		var id, attemptDeliveryID pgtype.UUID
		if err := rows.Scan(&id, &attemptDeliveryID, &attempt.AttemptNumber, &attempt.Outcome,
			&attempt.StatusCode, &attempt.ErrorCode, &attempt.Excerpt,
			&attempt.StartedAt, &attempt.FinishedAt, &attempt.DurationMS); err != nil {
			return nil, false, fmt.Errorf("scan attempt: %w", err)
		}
		attempt.ID = id.String()
		attempt.DeliveryID = attemptDeliveryID.String()
		result = append(result, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read attempts: %w", err)
	}
	if len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

func (s *Store) RecoverExpired(ctx context.Context, now time.Time, limit int) error {
	if limit < 1 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin recovery: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	_, err = tx.Exec(ctx, `
		WITH expired AS (
			SELECT id, lease_token FROM deliveries
			WHERE state = 'leased' AND lease_expires_at <= $1
			ORDER BY lease_expires_at, id
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		), marked AS (
			UPDATE delivery_attempts a
			SET finished_at = $1, outcome = 'failure', error_code = 'lease_expired'
			FROM expired e
			WHERE a.lease_token = e.lease_token AND a.finished_at IS NULL
		)
		UPDATE deliveries d
		SET state = 'pending',
		    lease_owner = NULL,
		    lease_token = NULL,
		    lease_expires_at = NULL,
		    updated_at = $1
		FROM expired e
		WHERE d.id = e.id`, now, limit)
	if err != nil {
		return fmt.Errorf("recover expired leases: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit recovery: %w", err)
	}
	return nil
}

func (s *Store) GetDeliveryView(ctx context.Context, tenantID, id string) (delivery.DeliveryView, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return delivery.DeliveryView{}, delivery.ErrNotFound
	}
	deliveryUUID, err := parseUUID(id)
	if err != nil {
		return delivery.DeliveryView{}, delivery.ErrNotFound
	}
	var view delivery.DeliveryView
	var deliveryID, foundTenantID, eventID, endpointID pgtype.UUID
	var replayOf pgtype.UUID
	err = s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, event_id, endpoint_id, state, replay_generation, replay_of
		FROM deliveries
		WHERE id = $1 AND tenant_id = $2`, deliveryUUID, tenantUUID).
		Scan(&deliveryID, &foundTenantID, &eventID, &endpointID, &view.State, &view.ReplayGeneration, &replayOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return delivery.DeliveryView{}, delivery.ErrNotFound
	}
	if err != nil {
		return delivery.DeliveryView{}, fmt.Errorf("query delivery: %w", err)
	}
	view.ID = deliveryID.String()
	view.TenantID = foundTenantID.String()
	view.EventID = eventID.String()
	view.EndpointID = endpointID.String()
	if replayOf.Valid {
		view.ReplayOf = replayOf.String()
	}
	return view, nil
}

func (s *Store) Replay(ctx context.Context, tenantID, id, replayedByKeyID string, now time.Time) (delivery.ReplayResult, error) {
	tenantUUID, err := parseUUID(tenantID)
	if err != nil {
		return delivery.ReplayResult{}, delivery.ErrNotFound
	}
	deliveryUUID, err := parseUUID(id)
	if err != nil {
		return delivery.ReplayResult{}, delivery.ErrNotFound
	}
	keyUUID, err := parseUUID(replayedByKeyID)
	if err != nil {
		return delivery.ReplayResult{}, delivery.ErrNotFound
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return delivery.ReplayResult{}, fmt.Errorf("begin replay: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	var newID pgtype.UUID
	var generation int
	err = tx.QueryRow(ctx, `
		WITH source AS (
			SELECT id, tenant_id, event_id, endpoint_id
			FROM deliveries
			WHERE id = $1 AND tenant_id = $2 AND state IN ('delivered', 'dead_lettered')
			FOR UPDATE
		), next_gen AS (
			SELECT COALESCE(max(d.replay_generation), 0) + 1 AS generation
			FROM deliveries d, source s
			WHERE d.tenant_id = s.tenant_id
			  AND d.event_id = s.event_id
			  AND d.endpoint_id = s.endpoint_id
		)
		INSERT INTO deliveries (
			id, tenant_id, event_id, endpoint_id, state, attempt_count,
			next_attempt_at, created_at, updated_at,
			replay_generation, replay_of, replayed_by_key_id)
		SELECT gen_random_uuid(), s.tenant_id, s.event_id, s.endpoint_id, 'pending', 0,
		       $3, $3, $3, n.generation, s.id, $4
		FROM source s CROSS JOIN next_gen n
		RETURNING id, replay_generation`, deliveryUUID, tenantUUID, now, keyUUID).
		Scan(&newID, &generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return delivery.ReplayResult{}, delivery.ErrInvalidState
	}
	if err != nil {
		return delivery.ReplayResult{}, fmt.Errorf("insert replay delivery: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return delivery.ReplayResult{}, fmt.Errorf("commit replay: %w", err)
	}
	return delivery.ReplayResult{DeliveryID: newID.String(), Generation: generation}, nil
}

func nullableInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func maxDurationMS(value time.Duration) int64 {
	millis := value.Milliseconds()
	if millis < 0 {
		return 0
	}
	return millis
}
