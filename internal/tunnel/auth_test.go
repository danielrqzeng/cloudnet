package tunnel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestSessionAuthSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	embedPub := bytes.Repeat([]byte{1}, 32)
	endpointPub := bytes.Repeat([]byte{2}, 32)
	sig := SignSessionAuth(priv, 7, embedPub, endpointPub)
	if !VerifySessionAuth(pub, 7, embedPub, endpointPub, sig) {
		t.Fatal("signature rejected")
	}
	if VerifySessionAuth(pub, 8, embedPub, endpointPub, sig) {
		t.Fatal("session mismatch accepted")
	}
	bad := append([]byte(nil), sig...)
	bad[0] ^= 1
	if VerifySessionAuth(pub, 7, embedPub, endpointPub, bad) {
		t.Fatal("tamper accepted")
	}
}
