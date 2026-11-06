package tunnel

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
)

// NewAEAD builds AES-GCM for an end-to-end session key.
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
func SealSession(aead cipher.AEAD, session uint64, dir byte, seq uint32, plaintext []byte) []byte {
	nonce := sessionNonce(dir, seq)
	return aead.Seal(nil, nonce[:], plaintext, sessionAAD(session, dir, seq))
}

// OpenSession decrypts a reliable-session DATA payload.
func OpenSession(aead cipher.AEAD, session uint64, dir byte, seq uint32, ciphertext []byte) ([]byte, error) {
	nonce := sessionNonce(dir, seq)
	return aead.Open(nil, nonce[:], ciphertext, sessionAAD(session, dir, seq))
}
