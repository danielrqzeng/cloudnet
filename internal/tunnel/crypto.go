package tunnel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// NewAEAD builds AES-GCM for an end-to-end session key.
// NewAEAD creates an AES-GCM AEAD from a 32-byte key.
func NewAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		return nil, fmt.Errorf("session key must be 16, 24 or 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sessionNonce(dir byte, seq uint32) [12]byte {
	var nonce [12]byte
	nonce[3] = dir
	binary.BigEndian.PutUint64(nonce[4:], uint64(seq))
	return nonce
}

func sessionAAD(session uint64, dir byte, seq uint32) []byte {
	aad := make([]byte, 13)
	binary.BigEndian.PutUint64(aad, session)
	aad[8] = dir
	binary.BigEndian.PutUint32(aad[9:], seq)
	return aad
}

// SealSession encrypts a reliable-session DATA payload.
// SealSession encrypts a session payload with direction and sequence as AAD.
func SealSession(aead cipher.AEAD, session uint64, dir byte, seq uint32, plaintext []byte) []byte {
	nonce := sessionNonce(dir, seq)
	return aead.Seal(nil, nonce[:], plaintext, sessionAAD(session, dir, seq))
}

// DeriveSessionKey expands an X25519 shared secret into a per-session key.
// DeriveSessionKey derives a per-session AES key with HKDF.
func DeriveSessionKey(shared []byte, session uint64) ([]byte, error) {
	var salt [8]byte
	binary.BigEndian.PutUint64(salt[:], session)
	r := hkdf.New(sha256.New, shared, salt[:], []byte("cloudnet-session-v1"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

// OpenSession decrypts a reliable-session DATA payload.
// OpenSession decrypts and authenticates a session payload.
func OpenSession(aead cipher.AEAD, session uint64, dir byte, seq uint32, ciphertext []byte) ([]byte, error) {
	nonce := sessionNonce(dir, seq)
	return aead.Open(nil, nonce[:], ciphertext, sessionAAD(session, dir, seq))
}
