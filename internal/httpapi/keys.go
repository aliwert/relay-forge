package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/aliwert/relay-forge/internal/auth"
)

func (a *API) createKey(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}

	var input struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, a.maxBodyBytes, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = "api-key"
	}
	if len(name) > 100 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Key name must be at most 100 characters.")
		return
	}

	key, err := a.keys.Create(r.Context(), tenantID, name)
	if err != nil {
		internalError(a.logger, w, "create api key", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         key.ID,
		"prefix":     key.Prefix,
		"secret":     key.Secret,
		"created_at": key.CreatedAt,
	})
}

func (a *API) revokeKey(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.tenantID(w, r)
	if !ok {
		return
	}
	keyID, ok := validPathID(w, r.PathValue("id"))
	if !ok {
		return
	}

	if err := a.keys.Revoke(r.Context(), tenantID, keyID); err != nil {
		if errors.Is(err, auth.ErrKeyNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "API key not found.")
			return
		}
		internalError(a.logger, w, "revoke api key", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
