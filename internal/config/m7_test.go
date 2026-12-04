package config

import (
	"strings"
	"testing"
)

func TestResourceLimitUpperBounds(t *testing.T) {
	tests := []string{
		"RELAYFORGE_MAX_EVENT_BODY_BYTES=16777217",
		"RELAYFORGE_MAX_RESPONSE_EXCERPT_BYTES=1048577",
		"RELAYFORGE_WORKER_CONCURRENCY=1025",
		"RELAYFORGE_MAX_ENDPOINTS_PER_TENANT=10001",
		"RELAYFORGE_DATABASE_MAX_CONNS=1025",
		"RELAYFORGE_MAX_ATTEMPTS=101",
		"RELAYFORGE_EVENTS_PER_MINUTE=1000001",
		"RELAYFORGE_REPLAYS_PER_MINUTE=100001",
		"RELAYFORGE_OUTBOUND_TIMEOUT=6m",
		"RELAYFORGE_WORKER_LEASE_DURATION=2h",
		"RELAYFORGE_WORKER_POLL_INTERVAL=1ms",
	}
	for _, env := range tests {
		_, err := LoadFrom([]string{databaseURL(), env})
		if err == nil {
			t.Errorf("%s was accepted", env)
		}
	}
}

func TestProductionRejectsHTTPEndpoints(t *testing.T) {
	_, err := LoadFrom([]string{
		databaseURL(),
		"RELAYFORGE_ENV=production",
		"RELAYFORGE_BOOTSTRAP_TOKEN=bootstrap",
		"RELAYFORGE_METRICS_TOKEN=metrics",
		"RELAYFORGE_ALLOW_HTTP_ENDPOINTS=true",
	})
	if err == nil || !strings.Contains(err.Error(), "RELAYFORGE_ALLOW_HTTP_ENDPOINTS") {
		t.Errorf("error = %v, want production HTTP rejection", err)
	}
}
