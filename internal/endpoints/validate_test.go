package endpoints

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	valid := []string{
		"https://customer.example/webhooks",
		"https://customer.example:443/hook?a=b",
	}
	for _, raw := range valid {
		if _, err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q): %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"http://customer.example/hook",
		"https://user:pass@customer.example/hook",
		"https://customer.example/hook#fragment",
		"https://localhost/hook",
		"https://127.0.0.1/hook",
		"https://customer.example:8443/hook",
		strings.Repeat("a", maxURLLength+1),
	}
	for _, raw := range invalid {
		if _, err := ValidateURL(raw); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("ValidateURL(%q) error = %v, want ErrInvalidURL", raw, err)
		}
	}
}

func TestValidateEventTypes(t *testing.T) {
	got, err := ValidateEventTypes([]string{"invoice.paid", "invoice.created", "invoice.paid"})
	if err != nil {
		t.Fatalf("ValidateEventTypes: %v", err)
	}
	want := []string{"invoice.created", "invoice.paid"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("event types = %v, want %v", got, want)
	}

	invalid := [][]string{
		nil,
		{""},
		{"bad type"},
		{"bad/type"},
		{strings.Repeat("a", maxEventTypeLength+1)},
	}
	for _, values := range invalid {
		if _, err := ValidateEventTypes(values); !errors.Is(err, ErrInvalidEventTypes) {
			t.Errorf("ValidateEventTypes(%v) error = %v, want ErrInvalidEventTypes", values, err)
		}
	}
}

func TestValidateDescription(t *testing.T) {
	if got, err := ValidateDescription("  Production hooks  "); err != nil || got != "Production hooks" {
		t.Errorf("description = %q, %v", got, err)
	}
	if _, err := ValidateDescription(strings.Repeat("x", maxDescriptionLength+1)); !errors.Is(err, ErrInvalidDescription) {
		t.Errorf("error = %v, want ErrInvalidDescription", err)
	}
}

func TestValidStatus(t *testing.T) {
	if !ValidStatus(StatusActive) || !ValidStatus(StatusDisabled) || ValidStatus("deleted") {
		t.Error("unexpected status validation result")
	}
}
