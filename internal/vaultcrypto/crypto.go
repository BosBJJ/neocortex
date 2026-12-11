// Package vaultcrypto holds the key-derivation and encryption primitives.
//
// Scheme:
//   - Each user has a random 256-bit data-encryption key (DEK) that encrypts
//     all of their notes, slide files and metadata with AES-256-GCM.
//   - At login, Argon2id turns the password + a per-user salt into 64 bytes:
//     the first 32 are a login verifier (compared in constant time), the last
//     32 are a key-encryption key (KEK) that unwraps the DEK.
//   - Changing the password only re-wraps the DEK; the data is not re-encrypted.
package vaultcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

const (
	KeySize  = 32
	SaltSize = 16
)

// Params are the Argon2id cost parameters, stored per user so they can be
// raised later without breaking existing accounts.
type Params struct {
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory_kib"`
	Threads uint8  `json:"threads"`
}

// DefaultParams follow the OWASP-recommended Argon2id range (64 MiB, t=3).
var DefaultParams = Params{Time: 3, Memory: 64 * 1024, Threads: 4}

var ErrDecrypt = errors.New("decryption failed")

// RandomBytes returns n cryptographically random bytes.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return b
}

// DeriveKeys runs Argon2id once and splits the output into a verifier and a KEK.
func DeriveKeys(password string, salt []byte, p Params) (verifier, kek []byte) {
	out := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, 2*KeySize)
	return out[:KeySize], out[KeySize:]
}

// VerifierMatches compares two verifiers in constant time.
func VerifierMatches(a, b []byte) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}

// Seal encrypts plaintext with AES-256-GCM. Output is nonce||ciphertext||tag.
// additionalData binds the ciphertext to its context (e.g. a file id) so that
// encrypted blobs cannot be swapped between slots unnoticed.
func Seal(key, plaintext, additionalData []byte) ([]byte, error) {
	gcm, err := NewGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := RandomBytes(gcm.NonceSize())
	return gcm.Seal(nonce, nonce, plaintext, additionalData), nil
}

// Open decrypts data produced by Seal.
func Open(key, data, additionalData []byte) ([]byte, error) {
	gcm, err := NewGCM(key)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(data) < ns+gcm.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := gcm.Open(nil, data[:ns], data[ns:], additionalData)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// Zero overwrites a key slice. Best effort: Go may have copied it elsewhere.
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// NewGCM returns AES-256-GCM for a 32-byte key.
func NewGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, errors.New("invalid key size")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
