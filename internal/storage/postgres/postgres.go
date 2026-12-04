package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DB struct {
	pool        *pgxpool.Pool
	pingTimeout time.Duration
}

func New(ctx context.Context, cfg config.DatabaseConfig) (*DB, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, errors.New("parse database url: invalid configuration")
	}
	poolConfig.MaxConns = cfg.MaxConns
	poolConfig.MinConns = cfg.MinConns

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	db := &DB{pool: pool, pingTimeout: cfg.PingTimeout}
	pingCtx, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return db, nil
}

func (db *DB) Pool() *pgxpool.Pool {
	return db.pool
}

func (db *DB) Ready(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, db.pingTimeout)
	defer cancel()
	if err := db.pool.Ping(pingCtx); err != nil {
		return fmt.Errorf("database unavailable: %w", err)
	}
	return db.probeSchema(pingCtx, "SELECT 1 FROM deliveries LIMIT 1")
}

func (db *DB) WorkerReady(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, db.pingTimeout)
	defer cancel()
	if err := db.pool.Ping(pingCtx); err != nil {
		return fmt.Errorf("database unavailable: %w", err)
	}
	return db.probeSchema(pingCtx, `
		SELECT 1 FROM deliveries
		WHERE state IN ('pending', 'retry_wait', 'leased')
		LIMIT 1`)
}

func (db *DB) probeSchema(ctx context.Context, query string) error {
	var one int
	err := db.pool.QueryRow(ctx, query).Scan(&one)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("database schema unavailable: %w", err)
	}
	return nil
}

func (db *DB) Close() {
	db.pool.Close()
}
