package config

import (
	"strings"
	"testing"
	"time"
)

func TestRetryDefaultsAndOverrides(t *testing.T) {
	cfg, err := LoadFrom([]string{databaseURL()})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Limits.RetryBaseDelay != time.Second || cfg.Limits.RetryMaxDelay != 60*time.Second {
		t.Errorf("retry delays = %s/%s, want 1s/60s", cfg.Limits.RetryBaseDelay, cfg.Limits.RetryMaxDelay)
	}

	cfg, err = LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_RETRY_BASE_DELAY=2s",
		"RELAYFORGE_RETRY_MAX_DELAY=30s",
		"RELAYFORGE_MAX_ATTEMPTS=3",
	})
	if err != nil {
		t.Fatalf("LoadFrom overrides: %v", err)
	}
	if cfg.Limits.RetryBaseDelay != 2*time.Second || cfg.Limits.RetryMaxDelay != 30*time.Second || cfg.Limits.MaxAttempts != 3 {
		t.Errorf("unexpected retry limits: %+v", cfg.Limits)
	}
}

func TestRetryValidation(t *testing.T) {
	tests := []struct {
		env  string
		want string
	}{
		{"RELAYFORGE_RETRY_BASE_DELAY=0s", "RELAYFORGE_RETRY_BASE_DELAY"},
		{"RELAYFORGE_RETRY_MAX_DELAY=500ms", "RELAYFORGE_RETRY_MAX_DELAY"},
	}
	for _, test := range tests {
		_, err := LoadFrom([]string{databaseURL(), test.env})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", test.env, err, test.want)
		}
	}
}
