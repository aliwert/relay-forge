package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

func encryptionKeyEnv() string {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return "RELAYFORGE_SECRET_ENCRYPTION_KEY=" + base64.StdEncoding.EncodeToString(key)
}

func TestLoadEncryptionKey(t *testing.T) {
	cfg, err := LoadFrom([]string{databaseURL(), encryptionKeyEnv()})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if len(cfg.Secrets.EncryptionKey) != 32 {
		t.Errorf("encryption key length = %d, want 32", len(cfg.Secrets.EncryptionKey))
	}
}

func TestLoadEncryptionKeyInvalid(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want string
	}{
		{"invalid base64", "RELAYFORGE_SECRET_ENCRYPTION_KEY=not-base64!", "invalid base64"},
		{"wrong length", "RELAYFORGE_SECRET_ENCRYPTION_KEY=" + base64.StdEncoding.EncodeToString([]byte("short")), "32 bytes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := LoadFrom([]string{databaseURL(), test.env})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestLoadBootstrapTokenInProduction(t *testing.T) {
	_, err := LoadFrom([]string{databaseURL(), "RELAYFORGE_ENV=production"})
	if err == nil || !strings.Contains(err.Error(), "RELAYFORGE_BOOTSTRAP_TOKEN") {
		t.Errorf("error = %v, want missing bootstrap token error", err)
	}

	cfg, err := LoadFrom([]string{databaseURL(), "RELAYFORGE_ENV=production", "RELAYFORGE_BOOTSTRAP_TOKEN=local-test-token", "RELAYFORGE_METRICS_TOKEN=local-metrics-token"})
	if err != nil {
		t.Fatalf("LoadFrom with token: %v", err)
	}
	if cfg.BootstrapToken != "local-test-token" {
		t.Errorf("bootstrap token = %q, want local-test-token", cfg.BootstrapToken)
	}
}
