package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/tenants"
)

type TenantService interface {
	Create(ctx context.Context, name string) (tenants.Tenant, auth.CreatedKey, error)
}

type EndpointService interface {
	Create(ctx context.Context, tenantID string, input endpoints.CreateInput) (endpoints.CreatedEndpoint, error)
	List(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]endpoints.Endpoint, bool, error)
	Get(ctx context.Context, tenantID, id string) (endpoints.Endpoint, error)
	Update(ctx context.Context, tenantID, id string, patch endpoints.PatchInput) (endpoints.Endpoint, error)
	Delete(ctx context.Context, tenantID, id string) error
	RotateSecret(ctx context.Context, tenantID, id string) (endpoints.RotatedSecret, error)
}

type EventService interface {
	Ingest(ctx context.Context, tenantID, idempotencyKey, eventType string, data json.RawMessage) (events.IngestionResult, error)
	Lookup(ctx context.Context, tenantID, idempotencyKey, eventType string, data json.RawMessage) (events.IngestionResult, bool, error)
	GetEvent(ctx context.Context, tenantID, id string) (events.Event, error)
	ListEvents(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]events.Event, bool, error)
	GetDelivery(ctx context.Context, tenantID, id string) (events.Delivery, error)
	ListDeliveries(ctx context.Context, tenantID string, cursor events.Cursor, limit int) ([]events.Delivery, bool, error)
}

type AttemptService interface {
	ListAttempts(ctx context.Context, tenantID, deliveryID string, cursor events.Cursor, limit int) ([]delivery.Attempt, bool, error)
	Replay(ctx context.Context, tenantID, deliveryID, replayedByKeyID string) (delivery.ReplayResult, error)
}

type RateLimiter interface {
	Allow(ctx context.Context, tenantID, bucket string, limit int) (bool, error)
}

type EventMetrics interface {
	ObserveEvent(result string)
}

type APIOptions struct {
	Limiter          RateLimiter
	Metrics          EventMetrics
	EventsPerMinute  int
	ReplaysPerMinute int
}

type API struct {
	logger           *slog.Logger
	tenants          TenantService
	keys             *auth.Service
	endpoints        EndpointService
	events           EventService
	attempts         AttemptService
	bootstrapToken   string
	maxBodyBytes     int64
	limiter          RateLimiter
	metrics          EventMetrics
	eventsPerMinute  int
	replaysPerMinute int
}

func NewAPI(logger *slog.Logger, tenantService TenantService, keys *auth.Service, endpointService EndpointService, eventService EventService, attemptService AttemptService, bootstrapToken string, maxBodyBytes int64, options ...APIOptions) *API {
	api := &API{
		logger:         logger,
		tenants:        tenantService,
		keys:           keys,
		endpoints:      endpointService,
		events:         eventService,
		attempts:       attemptService,
		bootstrapToken: bootstrapToken,
		maxBodyBytes:   maxBodyBytes,
	}
	if len(options) > 0 {
		api.limiter = options[0].Limiter
		api.metrics = options[0].Metrics
		api.eventsPerMinute = options[0].EventsPerMinute
		api.replaysPerMinute = options[0].ReplaysPerMinute
	}
	return api
}

func (a *API) Handler() http.Handler {
	public := http.NewServeMux()
	public.HandleFunc("POST /v1/tenants", a.createTenant)

	protected := http.NewServeMux()
	protected.HandleFunc("POST /v1/api-keys", a.createKey)
	protected.HandleFunc("POST /v1/api-keys/{id}/revoke", a.revokeKey)
	protected.HandleFunc("POST /v1/endpoints", a.createEndpoint)
	protected.HandleFunc("GET /v1/endpoints", a.listEndpoints)
	protected.HandleFunc("GET /v1/endpoints/{id}", a.getEndpoint)
	protected.HandleFunc("PATCH /v1/endpoints/{id}", a.patchEndpoint)
	protected.HandleFunc("POST /v1/endpoints/{id}/rotate-secret", a.rotateEndpointSecret)
	protected.HandleFunc("DELETE /v1/endpoints/{id}", a.deleteEndpoint)
	protected.HandleFunc("POST /v1/events", a.ingestEvent)
	protected.HandleFunc("GET /v1/events", a.listEvents)
	protected.HandleFunc("GET /v1/events/{id}", a.getEvent)
	protected.HandleFunc("GET /v1/deliveries", a.listDeliveries)
	protected.HandleFunc("GET /v1/deliveries/{id}", a.getDelivery)
	protected.HandleFunc("GET /v1/deliveries/{id}/attempts", a.listAttempts)
	protected.HandleFunc("POST /v1/deliveries/{id}/replay", a.replayDelivery)

	handler := http.NewServeMux()
	handler.Handle("/v1/tenants", public)
	handler.Handle("/v1/", a.authenticate(protected))
	return handler
}

func (a *API) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := auth.BearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid credentials.")
			return
		}
		principal, err := a.keys.Authenticate(r.Context(), token)
		if err != nil {
			if errors.Is(err, auth.ErrInvalidCredentials) {
				writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid credentials.")
				return
			}
			internalError(a.logger, w, "authenticate request", err)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
	})
}

func (a *API) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid credentials.")
		return auth.Principal{}, false
	}
	return principal, true
}

func (a *API) tenantID(w http.ResponseWriter, r *http.Request) (string, bool) {
	principal, ok := a.principal(w, r)
	if !ok {
		return "", false
	}
	return principal.TenantID, true
}

func (a *API) allowRateLimit(ctx context.Context, tenantID, bucket string, limit int) (bool, error) {
	if a.limiter == nil || limit < 1 {
		return true, nil
	}
	return a.limiter.Allow(ctx, tenantID, bucket, limit)
}

func (a *API) authorizeBootstrap(w http.ResponseWriter, r *http.Request) bool {
	if a.bootstrapToken == "" {
		return true
	}
	token, ok := auth.BearerValue(r.Header.Get("Authorization"))
	if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(a.bootstrapToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid credentials.")
		return false
	}
	return true
}
