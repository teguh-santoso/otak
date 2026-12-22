// Package crypto provides optional authenticated end-to-end encryption for
// otak backups and multi-device sync segments using Argon2id + XChaCha20-Poly1305.
package crypto

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	magic     = "OTAKE1"
	saltLen   = 16
	keyLen    = chacha20poly1305.KeySize
	nonceLen  = chacha20poly1305.NonceSizeX
	headerLen = len(magic) + saltLen + nonceLen
)

// Argon2id parameters tuned for interactive CLI/mobile ergonomics while remaining strong.
const (
	argonTime    = 2
	argonMemory  = 64 * 1024 // 64 MiB
	argonThreads = 2
)

// ErrWrongKey is returned when decryption fails authentication.
var ErrWrongKey = errors.New("crypto: kunci/passphrase salah atau data terkorupsi")

// IsEncrypted reports whether data begins with the OTAKE1 envelope magic.
func IsEncrypted(data []byte) bool {
	return len(data) >= len(magic) && string(data[:len(magic)]) == magic
}

// Encrypt seals plaintext using a passphrase-derived XChaCha20-Poly1305 key.
func Encrypt(plaintext []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("crypto: passphrase wajib diisi")
	}
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemory, argonThreads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, headerLen+len(plaintext)+aead.Overhead())
	out = append(out, magic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = aead.Seal(out, nonce, plaintext, []byte(magic))
	return out, nil
}

// Decrypt opens an OTAKE1 envelope produced by Encrypt.
func Decrypt(ciphertext []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("crypto: passphrase wajib diisi")
	}
	if len(ciphertext) < headerLen+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("crypto: payload terenkripsi terpotong")
	}
	if !bytes.Equal(ciphertext[:len(magic)], []byte(magic)) {
		return nil, fmt.Errorf("crypto: format envelope tidak dikenal")
	}
	salt := ciphertext[len(magic) : len(magic)+saltLen]
	nonce := ciphertext[len(magic)+saltLen : headerLen]
	body := ciphertext[headerLen:]
	key := argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemory, argonThreads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, body, []byte(magic))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plain, nil
}
