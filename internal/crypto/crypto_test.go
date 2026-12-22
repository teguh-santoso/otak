package crypto

import (
	"bytes"
	"testing"
)

func TestEncryptDecrypt(t *testing.T) {
	plain := []byte("rahasia otak multi-device backup")
	enc, err := Encrypt(plain, "pass-kuat-123")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !IsEncrypted(enc) {
		t.Fatal("expected IsEncrypted to be true")
	}
	got, err := Decrypt(enc, "pass-kuat-123")
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(plain, got) {
		t.Fatalf("mismatch: %q != %q", got, plain)
	}
	if _, err := Decrypt(enc, "salah"); err == nil {
		t.Fatal("expected wrong passphrase error")
	}
}
