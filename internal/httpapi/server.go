package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/observability"
)

type Readiness interface {
	Ready(ctx context.Context) error
}

type ReadinessFunc func(ctx context.Context) error

func (f ReadinessFunc) Ready(ctx context.Context) error {
	return f(ctx)
}

type ServerOptions struct {
	Metrics      *observability.Metrics
	MetricsToken string
	Mode         string
}

type Server struct {
	httpServer       *http.Server
	logger           *slog.Logger
	shutdownTimeout  time.Duration
	readinessTimeout time.Duration
	api              http.Handler
	options          ServerOptions
}

func NewServer(cfg config.HTTPConfig, logger *slog.Logger, readiness Readiness, api ...http.Handler) *Server {
	return NewServerWithOptions(cfg, logger, readiness, ServerOptions{}, api...)
}

func NewServerWithOptions(cfg config.HTTPConfig, logger *slog.Logger, readiness Readiness, options ServerOptions, api ...http.Handler) *Server {
	server := &Server{
		logger:           logger,
		shutdownTimeout:  cfg.ShutdownTimeout,
		readinessTimeout: cfg.ReadinessTimeout,
		options:          options,
	}
	if len(api) > 0 {
		server.api = api[0]
	}
	var middleware []*observability.Metrics
	if options.Metrics != nil {
		middleware = append(middleware, options.Metrics)
	}
	server.httpServer = &http.Server{
		Addr:              cfg.Addr,
		Handler:           observability.RequestLogging(logger, middleware...)(server.routes(readiness)),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
	return server
}

func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

func (s *Server) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.httpServer.Addr, err)
	}
	s.logger.Info("http server listening", "addr", listener.Addr().String())
	return s.Serve(ctx, listener)
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.httpServer.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()
	shutdownErr := s.httpServer.Shutdown(shutdownCtx)
	_ = listener.Close()
	if shutdownErr != nil {
		_ = s.httpServer.Close()
	}
	err := <-serveErr
	if shutdownErr != nil {
		return fmt.Errorf("shutdown http: %w", shutdownErr)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("serve http: %w", err)
	}
	return nil
}

func (s *Server) routes(readiness Readiness) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		writeHealth(w, http.StatusOK, "ok", s.options.Mode)
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.readinessTimeout)
		defer cancel()
		if err := readiness.Ready(ctx); err != nil {
			s.logger.Warn("readiness check failed", "error", err)
			writeHealth(w, http.StatusServiceUnavailable, "not_ready", s.options.Mode)
			return
		}
		writeHealth(w, http.StatusOK, "ok", s.options.Mode)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if s.options.Metrics == nil {
			http.NotFound(w, r)
			return
		}
		if !s.authorizeMetrics(w, r) {
			return
		}
		s.options.Metrics.Handler().ServeHTTP(w, r)
	})
	if s.api != nil {
		mux.Handle("/v1/", s.api)
	}
	return mux
}

func (s *Server) authorizeMetrics(w http.ResponseWriter, r *http.Request) bool {
	if s.options.MetricsToken == "" {
		return true
	}
	token, ok := auth.BearerValue(r.Header.Get("Authorization"))
	if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(s.options.MetricsToken)) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid credentials.")
		return false
	}
	return true
}

func writeHealth(w http.ResponseWriter, status int, state, mode string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	payload := map[string]string{"status": state}
	if mode != "" {
		payload["mode"] = mode
	}
	_ = json.NewEncoder(w).Encode(payload)
}
