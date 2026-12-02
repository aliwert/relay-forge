package signing

import (
	"errors"
	"testing"
	"time"
)

func TestSignAndVerify(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"amount":4200}`)
	header := Sign("test-secret", now, body)
	if len(header) <= len(signaturePrefix) {
		t.Fatalf("signature header = %q", header)
	}

	verify := func(ts, signature string, payload []byte) error {
		return Verify("test-secret", ts, signature, payload, time.Minute, now)
	}
	if err := verify("1700000000", header, body); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := verify("1700000000", header, []byte(`{"amount":4201}`)); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("tampered body error = %v", err)
	}
	if err := verify("1700000000", "v1=deadbeef", body); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("bad signature error = %v", err)
	}
	if err := verify("1700000000", header[3:], body); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("missing prefix error = %v", err)
	}
	if err := verify("not-a-time", header, body); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("bad timestamp error = %v", err)
	}
	if err := Verify("other-secret", "1700000000", header, body, time.Minute, now); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("wrong secret error = %v", err)
	}
	if err := verify("1699999300", header, body); !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("stale timestamp error = %v", err)
	}
}
