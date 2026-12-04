package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
)

func TestNewRejectsInvalidURL(t *testing.T) {
	_, err := New(context.Background(), config.DatabaseConfig{
		URL:         "://not-a-url",
		MaxConns:    2,
		PingTimeout: time.Second,
	})
	if err == nil {
		t.Fatal("New succeeded with invalid URL, want error")
	}
}

func TestNewDoesNotEchoDatabasePassword(t *testing.T) {
	_, err := New(context.Background(), config.DatabaseConfig{
		URL:         "postgres://user:super-secret-value@localhost:not-a-port/db?sslmode=disable",
		MaxConns:    2,
		PingTimeout: time.Second,
	})
	if err == nil {
		t.Fatal("New succeeded with invalid URL, want error")
	}
	if strings.Contains(err.Error(), "super-secret-value") {
		t.Errorf("error leaked password: %v", err)
	}
}

func TestIntegrationPingAndMigrate(t *testing.T) {
	url := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := New(ctx, config.DatabaseConfig{
		URL:         url,
		MaxConns:    4,
		MinConns:    0,
		PingTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()

	if err := db.Ready(ctx); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	var count int
	if err := db.Pool().QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE version = 1").Scan(&count); err != nil {
		t.Fatalf("query migration version: %v", err)
	}
	if count != 1 {
		t.Errorf("version 1 rows = %d, want 1", count)
	}
}
