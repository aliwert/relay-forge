package events

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"regexp"
)

var (
	ErrInvalidEventType      = errors.New("invalid event type")
	ErrInvalidIdempotencyKey = errors.New("invalid idempotency key")
	ErrInvalidPayload        = errors.New("invalid event payload")
	ErrInvalidCursor         = errors.New("invalid cursor")
	ErrIdempotencyConflict   = errors.New("idempotency conflict")
	ErrNotFound              = errors.New("resource not found")
)

const (
	maxEventTypeLength      = 128
	maxIdempotencyKeyLength = 200
	maxJSONDepth            = 32
)

var eventTypePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,200}$`)

func ValidateEventType(value string) error {
	if len(value) == 0 || len(value) > maxEventTypeLength || !eventTypePattern.MatchString(value) {
		return ErrInvalidEventType
	}
	return nil
}

func ValidateIdempotencyKey(value string) error {
	if len(value) == 0 || len(value) > maxIdempotencyKeyLength || !idempotencyKeyPattern.MatchString(value) {
		return ErrInvalidIdempotencyKey
	}
	return nil
}

func CanonicalHash(eventType string, data json.RawMessage) ([]byte, error) {
	if err := ValidateEventType(eventType); err != nil {
		return nil, err
	}
	canonicalData, err := Canonicalize(data)
	if err != nil {
		return nil, err
	}
	return HashCanonical(eventType, canonicalData), nil
}

func HashCanonical(eventType string, canonicalData json.RawMessage) []byte {
	envelope := struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}{Type: eventType, Data: canonicalData}
	encoded, _ := json.Marshal(envelope)
	sum := sha256.Sum256(encoded)
	return sum[:]
}

func Canonicalize(data json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrInvalidPayload
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, ErrInvalidPayload
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, ErrInvalidPayload
	}
	if err := checkDepth(value, 0); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, ErrInvalidPayload
	}
	return encoded, nil
}

func checkDepth(value any, depth int) error {
	if depth > maxJSONDepth {
		return ErrInvalidPayload
	}
	switch typed := value.(type) {
	case map[string]any:
		for _, child := range typed {
			if err := checkDepth(child, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range typed {
			if err := checkDepth(child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
