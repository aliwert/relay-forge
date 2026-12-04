package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/aliwert/relay-forge/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const migrationLockID int64 = 1_000_001

var ErrMigrationModified = errors.New("migration content changed after being applied")

func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	contents := make(map[int64][]byte, len(files))
	for _, file := range files {
		version, err := migrationVersion(file)
		if err != nil {
			return err
		}
		sqlBytes, err := migrations.Files.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", file, err)
		}
		contents[version] = sqlBytes
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockID); err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}

	var tableExists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('schema_migrations') IS NOT NULL").Scan(&tableExists); err != nil {
		return fmt.Errorf("check migration table: %w", err)
	}

	applied := make(map[int64][]byte)
	if tableExists {
		hasChecksum, err := migrationChecksumColumn(ctx, tx)
		if err != nil {
			return err
		}
		query := "SELECT version FROM schema_migrations"
		if hasChecksum {
			query = "SELECT version, checksum FROM schema_migrations"
		}
		rows, err := tx.Query(ctx, query)
		if err != nil {
			return fmt.Errorf("read migration versions: %w", err)
		}
		for rows.Next() {
			var version int64
			var checksum []byte
			if hasChecksum {
				if err := rows.Scan(&version, &checksum); err != nil {
					rows.Close()
					return fmt.Errorf("scan migration version: %w", err)
				}
			} else if err := rows.Scan(&version); err != nil {
				rows.Close()
				return fmt.Errorf("scan migration version: %w", err)
			}
			applied[version] = checksum
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("read migration versions: %w", err)
		}
		rows.Close()

		for version, checksum := range applied {
			expected, ok := contents[version]
			if !ok || len(checksum) == 0 {
				continue
			}
			if !bytes.Equal(checksum, migrationChecksum(expected)) {
				return fmt.Errorf("%w: version %d", ErrMigrationModified, version)
			}
		}
	}

	for _, file := range files {
		version, err := migrationVersion(file)
		if err != nil {
			return err
		}
		if _, ok := applied[version]; ok {
			continue
		}
		if _, err := tx.Exec(ctx, string(contents[version])); err != nil {
			return fmt.Errorf("apply migration %s: %w", file, err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
			return fmt.Errorf("record migration %s: %w", file, err)
		}
	}

	hasChecksum, err := migrationChecksumColumn(ctx, tx)
	if err != nil {
		return err
	}
	if hasChecksum {
		rows, err := tx.Query(ctx, "SELECT version FROM schema_migrations WHERE checksum IS NULL")
		if err != nil {
			return fmt.Errorf("read migrations needing checksums: %w", err)
		}
		var missing []int64
		for rows.Next() {
			var version int64
			if err := rows.Scan(&version); err != nil {
				rows.Close()
				return fmt.Errorf("scan migration version: %w", err)
			}
			missing = append(missing, version)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read migrations needing checksums: %w", err)
		}
		for _, version := range missing {
			sqlBytes, ok := contents[version]
			if !ok {
				return fmt.Errorf("unknown applied migration version %d", version)
			}
			if _, err := tx.Exec(ctx, "UPDATE schema_migrations SET checksum = $2 WHERE version = $1",
				version, migrationChecksum(sqlBytes)); err != nil {
				return fmt.Errorf("record migration checksum: %w", err)
			}
		}

		rows, err = tx.Query(ctx, "SELECT version, checksum FROM schema_migrations")
		if err != nil {
			return fmt.Errorf("verify migration checksums: %w", err)
		}
		for rows.Next() {
			var version int64
			var checksum []byte
			if err := rows.Scan(&version, &checksum); err != nil {
				rows.Close()
				return fmt.Errorf("scan migration checksum: %w", err)
			}
			sqlBytes, ok := contents[version]
			if !ok || len(checksum) == 0 || !bytes.Equal(checksum, migrationChecksum(sqlBytes)) {
				rows.Close()
				return fmt.Errorf("%w: version %d", ErrMigrationModified, version)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("verify migration checksums: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migrations: %w", err)
	}
	return nil
}

func migrationChecksum(sqlBytes []byte) []byte {
	sum := sha256.Sum256(sqlBytes)
	return sum[:]
}

func migrationChecksumColumn(ctx context.Context, tx pgx.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'schema_migrations'
			  AND column_name = 'checksum'
		)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check migration checksum column: %w", err)
	}
	return exists, nil
}

func migrationFiles() ([]string, error) {
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		return nil, fmt.Errorf("list migrations: %w", err)
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		if _, err := migrationVersion(entry.Name()); err != nil {
			return nil, err
		}
		files = append(files, entry.Name())
	}
	sort.Strings(files)
	return files, nil
}

func migrationVersion(file string) (int64, error) {
	prefix, _, ok := strings.Cut(file, "_")
	if !ok {
		return 0, fmt.Errorf("migration %s: expected numbered filename", file)
	}
	version, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || version < 1 {
		return 0, fmt.Errorf("migration %s: invalid version %q", file, prefix)
	}
	return version, nil
}
