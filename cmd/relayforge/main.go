package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/build"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/delivery"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/httpapi"
	"github.com/aliwert/relay-forge/internal/observability"
	"github.com/aliwert/relay-forge/internal/outbound"
	"github.com/aliwert/relay-forge/internal/ratelimit"
	"github.com/aliwert/relay-forge/internal/signing"
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
	"github.com/aliwert/relay-forge/internal/worker"
)

const modeWorker = "worker"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "relayforge:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	mode, err := parseMode(args)
	if err != nil {
		return err
	}

	if mode == "version" {
		fmt.Println(build.Info())
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger, err := observability.NewLogger(cfg.Log.Level, cfg.Log.Format, "relayforge", mode)
	if err != nil {
		return fmt.Errorf("create logger: %w", err)
	}

	shutdownTracing, err := observability.ConfigureTracing(cfg.TracingEnabled, "relayforge", mode, os.Stdout)
	if err != nil {
		return fmt.Errorf("configure tracing: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(shutdownCtx)
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := postgres.New(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer db.Close()

	logger.Info("starting relayforge",
		"environment", cfg.Environment,
		"database_max_conns", cfg.Database.MaxConns,
	)
	if mode == "migrate" {
		if err := postgres.Migrate(ctx, db.Pool()); err != nil {
			return fmt.Errorf("apply migrations: %w", err)
		}
		logger.Info("migrations applied")
		return nil
	}

	if len(cfg.Secrets.EncryptionKey) == 0 {
		return errors.New("RELAYFORGE_SECRET_ENCRYPTION_KEY is required for api and worker modes")
	}
	box, err := endpoints.NewSecretBox(cfg.Secrets.EncryptionKey)
	if err != nil {
		return fmt.Errorf("create secret box: %w", err)
	}

	store := postgres.NewStore(db.Pool())
	var metrics *observability.Metrics
	if cfg.MetricsEnabled {
		metrics = observability.NewMetrics()
		metrics.RegisterQueueCollector(store, cfg.HTTP.ReadinessTimeout)
	}
	keys := auth.NewService(store)
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, cfg.Limits.MaxEndpointsPerTenant,
		endpoints.ValidationConfig{AllowHTTP: cfg.AllowHTTPEndpoints})
	eventService := events.NewService(store, cfg.Limits.MaxEventBodyBytes)
	retryPolicy := delivery.NewRetryPolicy(cfg.Limits.RetryBaseDelay, cfg.Limits.RetryMaxDelay, cfg.Limits.MaxAttempts)
	deliveryService := delivery.NewService(store, cfg.Limits.MaxResponseExcerptBytes, retryPolicy, metrics)

	if mode == modeWorker {
		owner, err := newOwner()
		if err != nil {
			return fmt.Errorf("generate worker id: %w", err)
		}
		sender := outbound.NewSender(cfg.Limits.OutboundTimeout, cfg.Limits.MaxResponseExcerptBytes, cfg.AllowHTTPEndpoints)
		executor := delivery.NewExecutor(box, signing.Func(signing.Sign), sender, deliveryService)
		w, err := worker.New(deliveryService, deliveryService, executor, logger, owner, cfg.Limits.WorkerConcurrency,
			cfg.Worker.LeaseDuration, cfg.Worker.PollInterval, cfg.HTTP.ShutdownTimeout, metrics)
		if err != nil {
			return fmt.Errorf("create worker: %w", err)
		}
		workerHTTP := cfg.HTTP
		workerHTTP.Addr = cfg.Worker.HTTPAddr
		healthServer := httpapi.NewServerWithOptions(workerHTTP, logger,
			httpapi.ReadinessFunc(db.WorkerReady), httpapi.ServerOptions{
				Metrics: metrics, MetricsToken: cfg.MetricsToken, Mode: mode,
			})

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		errs := make(chan error, 2)
		go func() { errs <- w.Run(runCtx) }()
		go func() { errs <- healthServer.Run(runCtx) }()

		logger.Info("starting delivery worker", "worker_id", owner, "concurrency", cfg.Limits.WorkerConcurrency)
		var firstErr error
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil && firstErr == nil {
				firstErr = err
				cancel()
			}
		}
		return firstErr
	}

	rateLimiter := ratelimit.NewService(store)
	api := httpapi.NewAPI(logger, tenantService, keys, endpointService, eventService, deliveryService,
		cfg.BootstrapToken, cfg.Limits.MaxEventBodyBytes, httpapi.APIOptions{
			Limiter:          rateLimiter,
			Metrics:          metrics,
			EventsPerMinute:  cfg.Limits.EventsPerMinute,
			ReplaysPerMinute: cfg.Limits.ReplaysPerMinute,
		})

	server := httpapi.NewServerWithOptions(cfg.HTTP, logger, db, httpapi.ServerOptions{
		Metrics: metrics, MetricsToken: cfg.MetricsToken, Mode: mode,
	}, api.Handler())
	return server.Run(ctx)
}

func newOwner() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "worker-" + hex.EncodeToString(buf), nil
}

func parseMode(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("usage: relayforge <api|migrate|worker|version>")
	}
	switch args[0] {
	case "api", "migrate", modeWorker, "version":
		if len(args) > 1 {
			return "", fmt.Errorf("unexpected argument %q for mode %q", args[1], args[0])
		}
		return args[0], nil
	default:
		return "", fmt.Errorf("unknown mode %q", args[0])
	}
}
