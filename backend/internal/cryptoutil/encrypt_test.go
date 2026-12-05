package cryptoutil

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

var key = []byte("0123456789abcdef0123456789abcdef")

func TestRoundTrip(t *testing.T) {
	enc, err := EncryptString("secret-password", key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "secret-password") {
		t.Fatal("ciphertext contains the plaintext")
	}
	got, err := DecryptString(enc, key)
	if err != nil || got != "secret-password" {
		t.Fatalf("DecryptString = %q, %v", got, err)
	}
}

func TestNonceDiffersPerCall(t *testing.T) {
	a, _ := EncryptString("same", key)
	b, _ := EncryptString("same", key)
	if a == b {
		t.Error("two encryptions of the same text are equal")
	}
}

func TestWrongKeyAndTamperingFail(t *testing.T) {
	enc, _ := EncryptString("secret", key)
	if _, err := DecryptString(enc, bytes.Repeat([]byte("x"), 32)); err == nil {
		t.Error("decrypted with the wrong key")
	}
	raw, _ := base64.StdEncoding.DecodeString(enc)
	raw[len(raw)-1] ^= 1
	if _, err := DecryptString(base64.StdEncoding.EncodeToString(raw), key); err == nil {
		t.Error("decrypted a tampered ciphertext")
	}
	if _, err := DecryptString("AAAA", key); err == nil {
		t.Error("decrypted a too short ciphertext")
	}
	if _, err := DecryptString("not base64!", key); err == nil {
		t.Error("decrypted invalid base64")
	}
}

func TestNormalizeEncryptionKey(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(key)
	for _, tt := range []struct {
		raw string
		ok  bool
	}{
		{string(key), true},
		{" " + b64 + "\n", true},
		{"", false},
		{"short", false},
		{base64.StdEncoding.EncodeToString([]byte("sixteen-bytes-ok")), false},
	} {
		got, err := NormalizeEncryptionKey(tt.raw)
		if (err == nil) != tt.ok {
			t.Errorf("NormalizeEncryptionKey(%q) err = %v", tt.raw, err)
			continue
		}
		if tt.ok && !bytes.Equal(got, key) {
			t.Errorf("NormalizeEncryptionKey(%q) = %q", tt.raw, got)
		}
		if err != nil && tt.raw != "" && strings.Contains(err.Error(), tt.raw) {
			t.Errorf("error %q echoes the key", err)
		}
	}
}
