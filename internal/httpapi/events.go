package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/observability"
	"github.com/aliwert/relay-forge/internal/ratelimit"
)

func eventJSON(event events.Event, includePayload bool) map[string]any {
	response := map[string]any{
		"id":         event.ID,
		"type":       event.EventType,
		"created_at": event.CreatedAt,
	}
	if includePayload {
		response["data"] = json.RawMessage(event.Payload)
	}
	return response
}

func deliveryJSON(delivery events.Delivery) map[string]any {
	return map[string]any{
		"id":              delivery.ID,
		"event_id":        delivery.EventID,
		"endpoint_id":     delivery.EndpointID,
		"state":           delivery.State,
		"attempt_count":   delivery.AttemptCount,
		"next_attempt_at": delivery.NextAttemptAt,
		"created_at":      delivery.CreatedAt,
	}
}

func (a *API) eventError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, events.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "idempotency_conflict", "The idempotency key was already used with a different request.")
	case errors.Is(err, events.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	case errors.Is(err, events.ErrInvalidEventType), errors.Is(err, events.ErrInvalidPayload),
		errors.Is(err, events.ErrInvalidIdempotencyKey):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Event request is invalid.")
	case errors.Is(err, events.ErrInvalidCursor), errors.Is(err, errInvalidLimit):
		writeError(w, http.StatusBadRequest, "invalid_pagination", "Cursor or limit is invalid.")
	default:
		internalError(a.logger, w, operation, err)
	}
}

func (a *API) ingestEvent(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Idempotency-Key header is required.")
		return
	}

	var input struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if !decodeJSON(w, r, a.maxBodyBytes, &input) {
		return
	}

	replayed, found, err := a.events.Lookup(r.Context(), tenantID, idempotencyKey, input.Type, input.Data)
	if err != nil {
		a.observeEvent(eventResultForError(err))
		a.eventError(w, "lookup event", err)
		return
	}
	if found {
		a.writeEventAccepted(w, r, replayed)
		return
	}

	allowed, err := a.allowRateLimit(r.Context(), tenantID, ratelimit.BucketEvents, a.eventsPerMinute)
	if err != nil {
		internalError(a.logger, w, "check event rate limit", err)
		return
	}
	if !allowed {
		a.observeEvent("rate_limited")
		rateLimited(w)
		return
	}

	result, err := a.events.Ingest(r.Context(), tenantID, idempotencyKey, input.Type, input.Data)
	if err != nil {
		a.observeEvent(eventResultForError(err))
		a.eventError(w, "ingest event", err)
		return
	}
	a.writeEventAccepted(w, r, result)
}

func (a *API) writeEventAccepted(w http.ResponseWriter, r *http.Request, result events.IngestionResult) {
	resultName := "accepted"
	if result.Replayed {
		resultName = "replayed"
	}
	a.observeEvent(resultName)
	a.logger.InfoContext(r.Context(), "event accepted",
		"request_id", w.Header().Get(observability.RequestIDHeader),
		"event_id", result.EventID,
		"deliveries_created", result.DeliveriesCreated,
		"replayed", result.Replayed,
	)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"event_id":           result.EventID,
		"accepted":           true,
		"deliveries_created": result.DeliveriesCreated,
	})
}

func (a *API) listEvents(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		a.eventError(w, "parse pagination", err)
		return
	}

	items, hasMore, err := a.events.ListEvents(r.Context(), tenantID, cursor, limit)
	if err != nil {
		a.eventError(w, "list events", err)
		return
	}
	responses := make([]map[string]any, 0, len(items))
	for _, item := range items {
		responses = append(responses, eventJSON(item, false))
	}
	var next events.Cursor
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		next = events.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	writeJSON(w, http.StatusOK, pageResponse("events", responses, next, hasMore))
}

func (a *API) getEvent(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	event, err := a.events.GetEvent(r.Context(), tenantID, id)
	if err != nil {
		a.eventError(w, "get event", err)
		return
	}
	writeJSON(w, http.StatusOK, eventJSON(event, true))
}

func (a *API) listDeliveries(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		a.eventError(w, "parse pagination", err)
		return
	}

	items, hasMore, err := a.events.ListDeliveries(r.Context(), tenantID, cursor, limit)
	if err != nil {
		a.eventError(w, "list deliveries", err)
		return
	}
	responses := make([]map[string]any, 0, len(items))
	for _, item := range items {
		responses = append(responses, deliveryJSON(item))
	}
	var next events.Cursor
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		next = events.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	writeJSON(w, http.StatusOK, pageResponse("deliveries", responses, next, hasMore))
}

func (a *API) getDelivery(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	delivery, err := a.events.GetDelivery(r.Context(), tenantID, id)
	if err != nil {
		a.eventError(w, "get delivery", err)
		return
	}
	writeJSON(w, http.StatusOK, deliveryJSON(delivery))
}

func (a *API) observeEvent(result string) {
	if a.metrics != nil {
		a.metrics.ObserveEvent(result)
	}
}

func eventResultForError(err error) string {
	switch {
	case errors.Is(err, events.ErrIdempotencyConflict):
		return "conflict"
	case errors.Is(err, events.ErrInvalidEventType), errors.Is(err, events.ErrInvalidPayload),
		errors.Is(err, events.ErrInvalidIdempotencyKey):
		return "invalid"
	default:
		return "error"
	}
}

func pageResponse(key string, responses []map[string]any, cursor events.Cursor, hasMore bool) map[string]any {
	nextCursor := ""
	if hasMore && cursor.ID != "" {
		nextCursor = events.EncodeCursor(cursor)
	}
	return map[string]any{
		key:           responses,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	}
}
