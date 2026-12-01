package httpapi

import (
	"errors"
	"net/http"

	"github.com/aliwert/relay-forge/internal/tenants"
)

func (a *API) createTenant(w http.ResponseWriter, r *http.Request) {
	if !a.authorizeBootstrap(w, r) {
		return
	}

	var input struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, a.maxBodyBytes, &input) {
		return
	}

	tenant, key, err := a.tenants.Create(r.Context(), input.Name)
	if err != nil {
		if errors.Is(err, tenants.ErrInvalidName) {
			writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Tenant name must be between 1 and 200 characters.")
			return
		}
		internalError(a.logger, w, "create tenant", err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         tenant.ID,
		"name":       tenant.Name,
		"status":     tenant.Status,
		"created_at": tenant.CreatedAt,
		"api_key": map[string]any{
			"id":         key.ID,
			"prefix":     key.Prefix,
			"secret":     key.Secret,
			"created_at": key.CreatedAt,
		},
	})
}
