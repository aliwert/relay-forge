package config

import (
	"strings"
	"testing"
)

func TestSecurityConfig(t *testing.T) {
	cfg, err := LoadFrom([]string{databaseURL()})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.AllowHTTPEndpoints {
		t.Error("HTTP endpoints must be disabled by default")
	}
	if cfg.Limits.EventsPerMinute != 60 || cfg.Limits.ReplaysPerMinute != 10 {
		t.Errorf("rate limits = %d/%d, want 60/10", cfg.Limits.EventsPerMinute, cfg.Limits.ReplaysPerMinute)
	}

	cfg, err = LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_ALLOW_HTTP_ENDPOINTS=true",
		"RELAYFORGE_EVENTS_PER_MINUTE=5",
		"RELAYFORGE_REPLAYS_PER_MINUTE=2",
	})
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if !cfg.AllowHTTPEndpoints || cfg.Limits.EventsPerMinute != 5 || cfg.Limits.ReplaysPerMinute != 2 {
		t.Errorf("unexpected overrides: %+v", cfg)
	}
}

func TestSecurityConfigValidation(t *testing.T) {
	tests := []struct {
		env  string
		want string
	}{
		{"RELAYFORGE_ALLOW_HTTP_ENDPOINTS=maybe", "RELAYFORGE_ALLOW_HTTP_ENDPOINTS"},
		{"RELAYFORGE_EVENTS_PER_MINUTE=0", "RELAYFORGE_EVENTS_PER_MINUTE"},
		{"RELAYFORGE_REPLAYS_PER_MINUTE=0", "RELAYFORGE_REPLAYS_PER_MINUTE"},
	}
	for _, test := range tests {
		_, err := LoadFrom([]string{databaseURL(), test.env})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", test.env, err, test.want)
		}
	}
}
