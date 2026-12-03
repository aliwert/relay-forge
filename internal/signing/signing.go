package signing

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	TimestampHeader     = "X-RelayForge-Timestamp"
	SignatureHeader     = "X-RelayForge-Signature"
	EventIDHeader       = "X-RelayForge-Event-ID"
	DeliveryIDHeader    = "X-RelayForge-Delivery-ID"
	SecretVersionHeader = "X-RelayForge-Secret-Version"
	signaturePrefix     = "v1="
)

var ErrInvalidSignature = errors.New("invalid signature")

type Func func(secret string, timestamp time.Time, body []byte) string

func (f Func) Sign(secret string, timestamp time.Time, body []byte) string {
	return f(secret, timestamp, body)
}

func Sign(secret string, timestamp time.Time, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp.Unix(), 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

func Verify(secret, timestampHeader, signatureHeader string, body []byte, tolerance time.Duration, now time.Time) error {
	timestamp, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	delta := now.Sub(time.Unix(timestamp, 0))
	if delta < 0 {
		delta = -delta
	}
	if delta > tolerance {
		return ErrInvalidSignature
	}
	if !strings.HasPrefix(signatureHeader, signaturePrefix) {
		return ErrInvalidSignature
	}
	expected := Sign(secret, time.Unix(timestamp, 0), body)
	if subtle.ConstantTimeCompare([]byte(signatureHeader), []byte(expected)) != 1 {
		return ErrInvalidSignature
	}
	return nil
}
