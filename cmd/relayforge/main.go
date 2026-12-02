package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/aliwert/relay-forge/internal/auth"
	"github.com/aliwert/relay-forge/internal/build"
	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/internal/endpoints"
	"github.com/aliwert/relay-forge/internal/events"
	"github.com/aliwert/relay-forge/internal/httpapi"
	"github.com/aliwert/relay-forge/internal/observability"
	"github.com/aliwert/relay-forge/internal/storage/postgres"
	"github.com/aliwert/relay-forge/internal/tenants"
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
	if mode == modeWorker {
		return errors.New("worker mode is reserved for M3")
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger, err := observability.NewLogger(cfg.Log.Level, cfg.Log.Format, "relayforge", mode)
	if err != nil {
		return fmt.Errorf("create logger: %w", err)
	}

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
		return errors.New("RELAYFORGE_SECRET_ENCRYPTION_KEY is required for api mode")
	}
	box, err := endpoints.NewSecretBox(cfg.Secrets.EncryptionKey)
	if err != nil {
		return fmt.Errorf("create secret box: %w", err)
	}

	store := postgres.NewStore(db.Pool())
	keys := auth.NewService(store)
	tenantService := tenants.NewService(store)
	endpointService := endpoints.NewService(store, box, cfg.Limits.MaxEndpointsPerTenant)
	eventService := events.NewService(store, cfg.Limits.MaxEventBodyBytes)
	api := httpapi.NewAPI(logger, tenantService, keys, endpointService, eventService, cfg.BootstrapToken, cfg.Limits.MaxEventBodyBytes)

	server := httpapi.NewServer(cfg.HTTP, logger, db, api.Handler())
	return server.Run(ctx)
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
