package registry

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// MasterKeySize is the AES-256 key size for GOGA_SECRET_KEY.
const MasterKeySize = 32

// ErrBadMasterKey means the secret-encryption key is missing or the wrong size.
var ErrBadMasterKey = errors.New("registry: master key must be 32 bytes")

// aead is the connection-secret cipher: AES-256-GCM with a random 12-byte
// nonce prefixed to the ciphertext. Escape hatch documented in
// building-blocks.md: the mechanism lives in registry until a second secret
// column or KMS rotation appears.
type aead struct {
	gcm cipher.AEAD
}

func newAEAD(key []byte) (*aead, error) {
	if len(key) != MasterKeySize {
		return nil, fmt.Errorf("%w (got %d)", ErrBadMasterKey, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("registry: aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("registry: gcm: %w", err)
	}
	return &aead{gcm: gcm}, nil
}

// randRead is a seam for tests: nonce generation failures must be handled.
var randRead = rand.Read

// seal returns nonce || ciphertext||tag. aad binds the ciphertext to its row.
func (a *aead) seal(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, a.gcm.NonceSize())
	if _, err := randRead(nonce); err != nil {
		return nil, fmt.Errorf("registry: nonce: %w", err)
	}
	return a.gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func (a *aead) open(sealed, aad []byte) ([]byte, error) {
	ns := a.gcm.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("registry: ciphertext too short")
	}
	plain, err := a.gcm.Open(nil, sealed[:ns], sealed[ns:], aad)
	if err != nil {
		return nil, fmt.Errorf("registry: decrypt: %w", err)
	}
	return plain, nil
}

// fingerprint is sha-256 hex of the plaintext: used for dedup, not secrecy.
func fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
