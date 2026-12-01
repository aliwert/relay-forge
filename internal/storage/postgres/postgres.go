package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/aliwert/relay-forge/internal/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DB struct {
	pool        *pgxpool.Pool
	pingTimeout time.Duration
}

func New(ctx context.Context, cfg config.DatabaseConfig) (*DB, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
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
	return nil
}

func (db *DB) Close() {
	db.pool.Close()
}
