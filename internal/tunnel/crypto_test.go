package tunnel

import (
	"bytes"
	"testing"
)

func TestSessionAEAD(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	aead, err := NewAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("hello cloudnet")
	ct := SealSession(aead, 99, 0, 1, plain)
	got, err := OpenSession(aead, 99, 0, 1, ct)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("open %q %v", got, err)
	}
	if _, err := OpenSession(aead, 99, 1, 1, ct); err == nil {
		t.Fatal("direction mismatch accepted")
	}
	if _, err := OpenSession(aead, 99, 0, 2, ct); err == nil {
		t.Fatal("seq mismatch accepted")
	}
	ct[0] ^= 1
	if _, err := OpenSession(aead, 99, 0, 1, ct); err == nil {
		t.Fatal("tamper accepted")
	}
}
