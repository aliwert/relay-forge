package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/aliwert/relay-forge/migrations"
)

func TestIntegrationM7MigrationUpgradeAndChecksum(t *testing.T) {
	adminURL := os.Getenv("RELAYFORGE_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set RELAYFORGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	testURL, dropDatabase := createM5TestDatabase(t, ctx, adminURL)
	db, err := New(ctx, config.DatabaseConfig{URL: testURL, MaxConns: 4, PingTimeout: 3 * time.Second})
	if err != nil {
		dropDatabase()
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		dropDatabase()
	})

	files, err := migrationFiles()
	if err != nil {
		t.Fatalf("migrationFiles: %v", err)
	}
	for _, file := range files {
		version, err := migrationVersion(file)
		if err != nil {
			t.Fatalf("version: %v", err)
		}
		if version == 7 {
			continue
		}
		sqlBytes, err := migrations.Files.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if _, err := db.Pool().Exec(ctx, string(sqlBytes)); err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
		if _, err := db.Pool().Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
			t.Fatalf("record %s: %v", file, err)
		}
	}

	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("upgrade Migrate: %v", err)
	}
	if err := Migrate(ctx, db.Pool()); err != nil {
		t.Fatalf("idempotent Migrate: %v", err)
	}

	var checksum []byte
	if err := db.Pool().QueryRow(ctx, "SELECT checksum FROM schema_migrations WHERE version = 1").Scan(&checksum); err != nil {
		t.Fatalf("query checksum: %v", err)
	}
	if len(checksum) == 0 {
		t.Error("migration checksum was not recorded")
	}

	if _, err := db.Pool().Exec(ctx, "UPDATE schema_migrations SET checksum = $1 WHERE version = 1", []byte("tampered")); err != nil {
		t.Fatalf("tamper checksum: %v", err)
	}
	if err := Migrate(ctx, db.Pool()); !errors.Is(err, ErrMigrationModified) {
		t.Errorf("tampered migration error = %v, want ErrMigrationModified", err)
	}
}
