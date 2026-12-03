package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	return path
}

func TestLoadEnvFilePrecedence(t *testing.T) {
	path := writeEnvFile(t, strings.Join([]string{
		"RELAYFORGE_DATABASE_URL=postgres://file:secret@127.0.0.1:5432/file?sslmode=disable",
		"RELAYFORGE_LOG_LEVEL=warn",
		"RELAYFORGE_HTTP_ADDR=:9000",
		"RELAYFORGE_MAX_ATTEMPTS=5",
		"",
	}, "\n"))

	cfg, err := load([]string{
		"RELAYFORGE_LOG_LEVEL=error",
		"RELAYFORGE_HTTP_ADDR=:7070",
		databaseURL(),
	}, path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Log.Level != "error" {
		t.Errorf("log level = %q, want injected error", cfg.Log.Level)
	}
	if cfg.HTTP.Addr != ":7070" {
		t.Errorf("addr = %q, want injected :7070", cfg.HTTP.Addr)
	}
	if cfg.Limits.MaxAttempts != 5 {
		t.Errorf("max attempts = %d, want file value 5", cfg.Limits.MaxAttempts)
	}
	if strings.Contains(cfg.Database.URL, "file:secret") {
		t.Errorf("database URL came from file instead of injected environment")
	}
}

func TestLoadEnvFileEmptyEnvironmentVariableWins(t *testing.T) {
	path := writeEnvFile(t, "RELAYFORGE_LOG_LEVEL=warn\n")
	_, err := load([]string{"RELAYFORGE_LOG_LEVEL=", databaseURL()}, path)
	if err == nil || !strings.Contains(err.Error(), "RELAYFORGE_LOG_LEVEL") {
		t.Errorf("error = %v, want empty injected log level to override file", err)
	}
}

func TestLoadEnvFileMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.env")
	cfg, err := load([]string{databaseURL()}, path)
	if err != nil {
		t.Fatalf("load with missing .env: %v", err)
	}
	if cfg.Log.Level != DefaultLogLevel {
		t.Errorf("log level = %q, want default %q", cfg.Log.Level, DefaultLogLevel)
	}
	if cfg.HTTP.Addr != DefaultHTTPAddr {
		t.Errorf("addr = %q, want default %q", cfg.HTTP.Addr, DefaultHTTPAddr)
	}
}

func TestLoadEnvFileQuotedValue(t *testing.T) {
	path := writeEnvFile(t, `RELAYFORGE_DATABASE_URL="postgres://file:secret@127.0.0.1:5432/file?sslmode=disable"`+"\n")
	cfg, err := load(nil, path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !strings.HasPrefix(cfg.Database.URL, "postgres://file:") {
		t.Errorf("database URL = %q, want unquoted file value", cfg.Database.URL)
	}
}

func TestLoadEnvFileInvalidSyntaxDoesNotEchoSecrets(t *testing.T) {
	path := writeEnvFile(t, "RELAYFORGE-BAD=do-not-log-me\n")
	_, err := load([]string{databaseURL()}, path)
	if err == nil {
		t.Fatal("load succeeded with invalid .env syntax, want error")
	}
	if err.Error() != "load .env: invalid syntax" {
		t.Errorf("error = %q, want generic syntax error", err)
	}
	if strings.Contains(err.Error(), "do-not-log-me") {
		t.Errorf("error leaked file contents: %q", err)
	}
}

func TestLoadEnvFileSkippedInProduction(t *testing.T) {
	path := writeEnvFile(t, strings.Join([]string{
		"RELAYFORGE-BAD=do-not-log-me",
		"RELAYFORGE_HTTP_ADDR=:9000",
		"",
	}, "\n"))

	cfg, err := load([]string{
		"RELAYFORGE_ENV=production",
		"RELAYFORGE_BOOTSTRAP_TOKEN=test-bootstrap-token",
		"RELAYFORGE_METRICS_TOKEN=test-metrics-token",
		"RELAYFORGE_LOG_LEVEL=warn",
		databaseURL(),
	}, path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Environment != EnvProduction {
		t.Errorf("environment = %q, want production", cfg.Environment)
	}
	if cfg.Log.Level != "warn" {
		t.Errorf("log level = %q, want injected warn", cfg.Log.Level)
	}
	if cfg.HTTP.Addr != DefaultHTTPAddr {
		t.Errorf("addr = %q, want default because .env was skipped", cfg.HTTP.Addr)
	}
}
