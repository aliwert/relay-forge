package config

import (
	"strings"
	"testing"
)

func TestObservabilityConfigDefaultsAndOverrides(t *testing.T) {
	cfg, err := LoadFrom([]string{databaseURL()})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if !cfg.MetricsEnabled || cfg.TracingEnabled || cfg.MetricsToken != "" {
		t.Errorf("unexpected observability defaults: metrics=%v tracing=%v token=%q", cfg.MetricsEnabled, cfg.TracingEnabled, cfg.MetricsToken)
	}
	if cfg.Worker.HTTPAddr != ":8081" {
		t.Errorf("worker addr = %q, want :8081", cfg.Worker.HTTPAddr)
	}

	cfg, err = LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_METRICS_ENABLED=false",
		"RELAYFORGE_TRACING_ENABLED=true",
		"RELAYFORGE_METRICS_TOKEN=scrape-token",
		"RELAYFORGE_WORKER_HTTP_ADDR=127.0.0.1:9091",
	})
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if cfg.MetricsEnabled || !cfg.TracingEnabled || cfg.MetricsToken != "scrape-token" {
		t.Errorf("unexpected overrides: %+v", cfg)
	}
	if cfg.Worker.HTTPAddr != "127.0.0.1:9091" {
		t.Errorf("worker addr = %q", cfg.Worker.HTTPAddr)
	}
}

func TestObservabilityConfigValidation(t *testing.T) {
	tests := []struct {
		env  string
		want string
	}{
		{"RELAYFORGE_METRICS_ENABLED=maybe", "RELAYFORGE_METRICS_ENABLED"},
		{"RELAYFORGE_TRACING_ENABLED=not-bool", "RELAYFORGE_TRACING_ENABLED"},
		{"RELAYFORGE_WORKER_HTTP_ADDR=localhost", "RELAYFORGE_WORKER_HTTP_ADDR"},
	}
	for _, test := range tests {
		_, err := LoadFrom([]string{databaseURL(), test.env})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", test.env, err, test.want)
		}
	}

	_, err := LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_ENV=production",
		"RELAYFORGE_BOOTSTRAP_TOKEN=bootstrap",
	})
	if err == nil || !strings.Contains(err.Error(), "RELAYFORGE_METRICS_TOKEN") {
		t.Errorf("production without metrics token: error = %v", err)
	}
}
