package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCanonicalHashIgnoresKeyOrderAndWhitespace(t *testing.T) {
	first := json.RawMessage(`{"b":2, "a": {"y": 1, "x": 2}}`)
	second := json.RawMessage(`{ "a":{ "x":2, "y":1}, "b":2 }`)
	hashA, err := CanonicalHash("invoice.paid", first)
	if err != nil {
		t.Fatalf("first hash: %v", err)
	}
	hashB, err := CanonicalHash("invoice.paid", second)
	if err != nil {
		t.Fatalf("second hash: %v", err)
	}
	if !bytes.Equal(hashA, hashB) {
		t.Error("canonical hashes differ for equivalent JSON")
	}
}

func TestCanonicalHashPreservesNumericLiterals(t *testing.T) {
	precise, err := CanonicalHash("invoice.paid", json.RawMessage(`{"amount":123456789012345678901234567890}`))
	if err != nil {
		t.Fatalf("precise hash: %v", err)
	}
	scientific, err := CanonicalHash("invoice.paid", json.RawMessage(`{"amount":1.2345678901234568e+29}`))
	if err != nil {
		t.Fatalf("scientific hash: %v", err)
	}
	if bytes.Equal(precise, scientific) {
		t.Error("distinct numeric literals produced the same hash")
	}
}

func TestCanonicalHashRejectsInvalidInput(t *testing.T) {
	if _, err := CanonicalHash("invoice.paid", json.RawMessage(`[1,2]`)); !errors.Is(err, ErrInvalidPayload) {
		t.Errorf("array payload error = %v", err)
	}
	if _, err := CanonicalHash("invoice.paid", json.RawMessage(`{"a":`)); !errors.Is(err, ErrInvalidPayload) {
		t.Errorf("malformed payload error = %v", err)
	}
	if _, err := CanonicalHash("bad type", json.RawMessage(`{}`)); !errors.Is(err, ErrInvalidEventType) {
		t.Errorf("invalid type error = %v", err)
	}

	deep := "{}"
	for i := 0; i < maxJSONDepth+2; i++ {
		deep = `{"a":` + deep + `}`
	}
	if _, err := CanonicalHash("invoice.paid", json.RawMessage(deep)); !errors.Is(err, ErrInvalidPayload) {
		t.Errorf("deep payload error = %v", err)
	}
}

func TestValidateFields(t *testing.T) {
	if err := ValidateEventType("invoice.created"); err != nil {
		t.Errorf("valid event type rejected: %v", err)
	}
	if err := ValidateEventType("bad type"); !errors.Is(err, ErrInvalidEventType) {
		t.Errorf("invalid event type accepted: %v", err)
	}
	if err := ValidateIdempotencyKey("key-123:abc"); err != nil {
		t.Errorf("valid key rejected: %v", err)
	}
	if err := ValidateIdempotencyKey(strings.Repeat("x", maxIdempotencyKeyLength+1)); !errors.Is(err, ErrInvalidIdempotencyKey) {
		t.Errorf("long key accepted: %v", err)
	}
}
