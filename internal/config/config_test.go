package config

import (
	"strings"
	"testing"
	"time"
)

func databaseURL() string {
	return "RELAYFORGE_DATABASE_URL=postgres://user:secret@127.0.0.1:5432/relayforge?sslmode=disable"
}

func TestLoadFromDefaults(t *testing.T) {
	cfg, err := LoadFrom([]string{databaseURL()})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Environment != EnvDevelopment {
		t.Errorf("environment = %q, want %q", cfg.Environment, EnvDevelopment)
	}
	if cfg.HTTP.Addr != ":8080" {
		t.Errorf("addr = %q, want :8080", cfg.HTTP.Addr)
	}
	if cfg.Limits.MaxEventBodyBytes != 256*1024 {
		t.Errorf("max event body = %d, want %d", cfg.Limits.MaxEventBodyBytes, int64(256*1024))
	}
	if cfg.Limits.MaxResponseExcerptBytes != 4096 {
		t.Errorf("max response excerpt = %d, want 4096", cfg.Limits.MaxResponseExcerptBytes)
	}
	if cfg.Limits.OutboundTimeout != 10*time.Second {
		t.Errorf("outbound timeout = %s, want 10s", cfg.Limits.OutboundTimeout)
	}
	if cfg.Limits.MaxAttempts != 12 {
		t.Errorf("max attempts = %d, want 12", cfg.Limits.MaxAttempts)
	}
	if cfg.Limits.WorkerConcurrency != 16 {
		t.Errorf("worker concurrency = %d, want 16", cfg.Limits.WorkerConcurrency)
	}
	if cfg.Database.MaxConns != 8 {
		t.Errorf("max conns = %d, want 8", cfg.Database.MaxConns)
	}
}

func TestLoadFromOverrides(t *testing.T) {
	cfg, err := LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_ENV=production",
		"RELAYFORGE_BOOTSTRAP_TOKEN=test-bootstrap-token",
		"RELAYFORGE_METRICS_TOKEN=test-metrics-token",
		"RELAYFORGE_LOG_LEVEL=warn",
		"RELAYFORGE_LOG_FORMAT=text",
		"RELAYFORGE_HTTP_ADDR=127.0.0.1:9090",
		"RELAYFORGE_SHUTDOWN_TIMEOUT=30s",
		"RELAYFORGE_DATABASE_MAX_CONNS=20",
		"RELAYFORGE_DATABASE_MIN_CONNS=2",
		"RELAYFORGE_MAX_ATTEMPTS=3",
	})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Environment != EnvProduction || cfg.Log.Level != "warn" || cfg.Log.Format != LogFormatText {
		t.Errorf("unexpected environment/log config: %+v", cfg)
	}
	if cfg.HTTP.Addr != "127.0.0.1:9090" || cfg.HTTP.ShutdownTimeout != 30*time.Second {
		t.Errorf("unexpected http config: %+v", cfg.HTTP)
	}
	if cfg.Database.MaxConns != 20 || cfg.Database.MinConns != 2 {
		t.Errorf("unexpected database config: %+v", cfg.Database)
	}
	if cfg.Limits.MaxAttempts != 3 {
		t.Errorf("max attempts = %d, want 3", cfg.Limits.MaxAttempts)
	}
}

func TestLoadFromRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{"missing database url", nil, "RELAYFORGE_DATABASE_URL"},
		{"bad environment", []string{"RELAYFORGE_ENV=staging"}, "RELAYFORGE_ENV"},
		{"bad log level", []string{"RELAYFORGE_LOG_LEVEL=trace"}, "RELAYFORGE_LOG_LEVEL"},
		{"bad log format", []string{"RELAYFORGE_LOG_FORMAT=xml"}, "RELAYFORGE_LOG_FORMAT"},
		{"bad address", []string{"RELAYFORGE_HTTP_ADDR=localhost"}, "RELAYFORGE_HTTP_ADDR"},
		{"bad port", []string{"RELAYFORGE_HTTP_ADDR=:70000"}, "RELAYFORGE_HTTP_ADDR"},
		{"bad duration", []string{"RELAYFORGE_HTTP_READ_TIMEOUT=soon"}, "RELAYFORGE_HTTP_READ_TIMEOUT"},
		{"zero duration", []string{"RELAYFORGE_SHUTDOWN_TIMEOUT=0s"}, "RELAYFORGE_SHUTDOWN_TIMEOUT"},
		{"bad integer", []string{"RELAYFORGE_MAX_ATTEMPTS=many"}, "RELAYFORGE_MAX_ATTEMPTS"},
		{"zero attempts", []string{"RELAYFORGE_MAX_ATTEMPTS=0"}, "RELAYFORGE_MAX_ATTEMPTS"},
		{"zero body limit", []string{"RELAYFORGE_MAX_EVENT_BODY_BYTES=0"}, "RELAYFORGE_MAX_EVENT_BODY_BYTES"},
		{"zero pool", []string{"RELAYFORGE_DATABASE_MAX_CONNS=0"}, "RELAYFORGE_DATABASE_MAX_CONNS"},
		{"min above max", []string{"RELAYFORGE_DATABASE_MIN_CONNS=9"}, "RELAYFORGE_DATABASE_MIN_CONNS"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := append([]string{databaseURL()}, test.env...)
			if test.name == "missing database url" {
				env = nil
			}
			_, err := LoadFrom(env)
			if err == nil {
				t.Fatal("LoadFrom succeeded, want error")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("error %q does not mention %q", err, test.want)
			}
		})
	}
}
