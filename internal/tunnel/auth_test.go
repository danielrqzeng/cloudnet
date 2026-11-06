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

func TestSessionClientAuthSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	embedPub := bytes.Repeat([]byte{3}, 32)
	endpointPub := bytes.Repeat([]byte{4}, 32)
	sig := SignSessionClientAuth(priv, 11, embedPub, endpointPub)
	if !VerifySessionClientAuth(pub, 11, embedPub, endpointPub, sig) {
		t.Fatal("client signature rejected")
	}
	if VerifySessionClientAuth(pub, 12, embedPub, endpointPub, sig) {
		t.Fatal("session mismatch accepted")
	}
}

func TestSessionAuthAny(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	embedPub := bytes.Repeat([]byte{5}, 32)
	endpointPub := bytes.Repeat([]byte{6}, 32)
	sig := SignSessionAuth(priv, 3, embedPub, endpointPub)
	if !VerifySessionAuthAny([]ed25519.PublicKey{other, pub}, 3, embedPub, endpointPub, sig) {
		t.Fatal("multi-key verify failed")
	}
	csig := SignSessionClientAuth(priv, 3, embedPub, endpointPub)
	if !VerifySessionClientAuthAny([]ed25519.PublicKey{other, pub}, 3, embedPub, endpointPub, csig) {
		t.Fatal("multi-key client verify failed")
	}
}
