package events

import (
	"errors"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	want := Cursor{
		CreatedAt: time.Date(2026, 12, 1, 10, 11, 12, 123456789, time.UTC),
		ID:        "5e2f4c8a-1b2c-4d3e-8f40-9a1b2c3d4e5f",
	}
	decoded, err := DecodeCursor(EncodeCursor(want))
	if err != nil {
		t.Fatalf("DecodeCursor: %v", err)
	}
	if !decoded.CreatedAt.Equal(want.CreatedAt) || decoded.ID != want.ID {
		t.Errorf("decoded = %+v, want %+v", decoded, want)
	}
}

func TestCursorRejectsInvalidValues(t *testing.T) {
	tests := []string{
		"!!!not-base64!!!",
		"bm90LWEtY3Vyc29y",
	}
	for _, raw := range tests {
		if _, err := DecodeCursor(raw); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("DecodeCursor(%q) error = %v, want ErrInvalidCursor", raw, err)
		}
	}
}
