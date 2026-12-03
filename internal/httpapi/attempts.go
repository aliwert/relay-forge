package httpapi

import (
	"errors"
	"net/http"

	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/ratelimit"
)

func attemptJSON(attempt delivery.Attempt) map[string]any {
	return map[string]any{
		"id":               attempt.ID,
		"delivery_id":      attempt.DeliveryID,
		"attempt_number":   attempt.AttemptNumber,
		"outcome":          attempt.Outcome,
		"status_code":      attempt.StatusCode,
		"error_code":       attempt.ErrorCode,
		"response_excerpt": attempt.Excerpt,
		"started_at":       attempt.StartedAt,
		"finished_at":      attempt.FinishedAt,
		"duration_ms":      attempt.DurationMS,
	}
}

func (a *API) replayDelivery(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.principal(w, r)
	if !ok {
		return
	}
	deliveryID, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	allowed, err := a.allowRateLimit(r.Context(), principal.TenantID, ratelimit.BucketReplays, a.replaysPerMinute)
	if err != nil {
		internalError(a.logger, w, "check replay rate limit", err)
		return
	}
	if !allowed {
		rateLimited(w)
		return
	}

	result, err := a.attempts.Replay(r.Context(), principal.TenantID, deliveryID, principal.KeyID)
	if err != nil {
		switch {
		case errors.Is(err, delivery.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "Delivery not found.")
		case errors.Is(err, delivery.ErrInvalidState):
			writeError(w, http.StatusConflict, "conflict", "Delivery state does not allow replay.")
		default:
			internalError(a.logger, w, "replay delivery", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"delivery_id":       result.DeliveryID,
		"replay_generation": result.Generation,
	})
}

func (a *API) listAttempts(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	deliveryID, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		a.eventError(w, "parse pagination", err)
		return
	}

	items, hasMore, err := a.attempts.ListAttempts(r.Context(), tenantID, deliveryID, cursor, limit)
	if err != nil {
		switch {
		case errors.Is(err, delivery.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "Delivery not found.")
		case errors.Is(err, events.ErrInvalidCursor), errors.Is(err, errInvalidLimit):
			writeError(w, http.StatusBadRequest, "invalid_pagination", "Cursor or limit is invalid.")
		default:
			internalError(a.logger, w, "list attempts", err)
		}
		return
	}

	responses := make([]map[string]any, 0, len(items))
	for _, item := range items {
		responses = append(responses, attemptJSON(item))
	}
	var next events.Cursor
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		next = events.Cursor{CreatedAt: last.StartedAt, ID: last.ID}
	}
	writeJSON(w, http.StatusOK, pageResponse("attempts", responses, next, hasMore))
}
