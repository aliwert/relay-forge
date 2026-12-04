package httpapi

import (
	"errors"
	"net/http"

	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
)

func endpointJSON(endpoint endpoints.Endpoint) map[string]any {
	return map[string]any{
		"id":          endpoint.ID,
		"url":         endpoint.URL,
		"description": endpoint.Description,
		"event_types": endpoint.EventTypes,
		"status":      endpoint.Status,
		"created_at":  endpoint.CreatedAt,
		"updated_at":  endpoint.UpdatedAt,
	}
}

func (a *API) endpointError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, endpoints.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
	case errors.Is(err, endpoints.ErrLimitReached):
		writeError(w, http.StatusConflict, "conflict", "Endpoint limit reached.")
	case errors.Is(err, endpoints.ErrInvalidURL):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Endpoint URL must be a valid HTTPS URL without credentials or a fragment.")
	case errors.Is(err, endpoints.ErrInvalidEventTypes):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Event types are invalid.")
	case errors.Is(err, endpoints.ErrInvalidDescription):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Description is too long.")
	case errors.Is(err, endpoints.ErrInvalidStatus):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Status must be active or disabled.")
	default:
		internalError(a.logger, w, operation, err)
	}
}

func (a *API) createEndpoint(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}

	var input struct {
		URL         string   `json:"url"`
		Description string   `json:"description"`
		EventTypes  []string `json:"event_types"`
	}
	if !decodeJSON(w, r, a.maxBodyBytes, &input) {
		return
	}

	created, err := a.endpoints.Create(r.Context(), tenantID, endpoints.CreateInput{
		URL:         input.URL,
		Description: input.Description,
		EventTypes:  input.EventTypes,
	})
	if err != nil {
		a.endpointError(w, "create endpoint", err)
		return
	}

	response := endpointJSON(created.Endpoint)
	response["signing_secret"] = created.SigningSecret
	writeJSON(w, http.StatusCreated, response)
}

func (a *API) listEndpoints(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		a.eventError(w, "parse pagination", err)
		return
	}

	items, hasMore, err := a.endpoints.List(r.Context(), tenantID, cursor, limit)
	if err != nil {
		a.endpointError(w, "list endpoints", err)
		return
	}
	responses := make([]map[string]any, 0, len(items))
	for _, item := range items {
		responses = append(responses, endpointJSON(item))
	}
	var next events.Cursor
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		next = events.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	writeJSON(w, http.StatusOK, pageResponse("endpoints", responses, next, hasMore))
}

func (a *API) getEndpoint(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	endpoint, err := a.endpoints.Get(r.Context(), tenantID, id)
	if err != nil {
		a.endpointError(w, "get endpoint", err)
		return
	}
	writeJSON(w, http.StatusOK, endpointJSON(endpoint))
}

func (a *API) patchEndpoint(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	var input struct {
		URL         *string   `json:"url"`
		Description *string   `json:"description"`
		EventTypes  *[]string `json:"event_types"`
		Status      *string   `json:"status"`
	}
	if !decodeJSON(w, r, a.maxBodyBytes, &input) {
		return
	}
	if input.URL == nil && input.Description == nil && input.EventTypes == nil && input.Status == nil {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "At least one field must be provided.")
		return
	}

	updated, err := a.endpoints.Update(r.Context(), tenantID, id, endpoints.PatchInput{
		URL:         input.URL,
		Description: input.Description,
		EventTypes:  input.EventTypes,
		Status:      input.Status,
	})
	if err != nil {
		a.endpointError(w, "update endpoint", err)
		return
	}
	writeJSON(w, http.StatusOK, endpointJSON(updated))
}

func (a *API) rotateEndpointSecret(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	rotated, err := a.endpoints.RotateSecret(r.Context(), tenantID, id)
	if err != nil {
		a.endpointError(w, "rotate endpoint secret", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"endpoint_id":    id,
		"version":        rotated.Version,
		"signing_secret": rotated.Secret,
	})
}

func (a *API) deleteEndpoint(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	id, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	if err := a.endpoints.Delete(r.Context(), tenantID, id); err != nil {
		a.endpointError(w, "delete endpoint", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
