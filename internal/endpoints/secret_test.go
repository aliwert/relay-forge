package endpoints

import (
	"errors"
	"testing"
)

func TestSecretBoxRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	box, err := NewSecretBox(key)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}

	ciphertext, err := box.Encrypt("shown-once")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if string(ciphertext) == "shown-once" {
		t.Fatal("plaintext secret stored directly")
	}
	plaintext, err := box.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if plaintext != "shown-once" {
		t.Errorf("plaintext = %q, want shown-once", plaintext)
	}

	ciphertext[0] ^= 1
	if _, err := box.Decrypt(ciphertext); err == nil {
		t.Error("tampered ciphertext was accepted")
	}
}

func TestSecretBoxRejectsWrongKeyLength(t *testing.T) {
	if _, err := NewSecretBox([]byte("short")); !errors.Is(err, ErrInvalidEncryptionKey) {
		t.Errorf("error = %v, want ErrInvalidEncryptionKey", err)
	}
}
