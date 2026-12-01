package main

import (
	"strings"
	"testing"
)

func TestParseMode(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"api"}, "api"},
		{[]string{"migrate"}, "migrate"},
		{[]string{"worker"}, "worker"},
		{[]string{"version"}, "version"},
	}
	for _, test := range tests {
		got, err := parseMode(test.args)
		if err != nil {
			t.Errorf("parseMode(%v): %v", test.args, err)
			continue
		}
		if got != test.want {
			t.Errorf("parseMode(%v) = %q, want %q", test.args, got, test.want)
		}
	}
}

func TestParseModeRejectsInvalidArgs(t *testing.T) {
	tests := [][]string{
		nil,
		{"unknown"},
		{"api", "extra"},
	}
	for _, args := range tests {
		if _, err := parseMode(args); err == nil {
			t.Errorf("parseMode(%v) succeeded, want error", args)
		}
	}
}

func TestRunVersion(t *testing.T) {
	if err := run([]string{"version"}); err != nil {
		t.Fatalf("run(version): %v", err)
	}
}

func TestRunWorkerIsDeferred(t *testing.T) {
	err := run([]string{"worker"})
	if err == nil {
		t.Fatal("run(worker) succeeded, want not-implemented error")
	}
	if !strings.Contains(err.Error(), "reserved for M3") {
		t.Errorf("error = %q, want deferred-mode message", err)
	}
}
