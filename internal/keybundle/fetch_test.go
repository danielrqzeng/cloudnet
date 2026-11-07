package keybundle

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchKeyBundle(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	revoked, _, _ := ed25519.GenerateKey(rand.Reader)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"keys":[{"public_key":"` +
			base64.StdEncoding.EncodeToString(pub) + `"},{"public_key":"` +
			base64.StdEncoding.EncodeToString(revoked) + `","revoked":true}]}`))
	}))
	defer ts.Close()
	keys, err := Fetch(context.Background(), ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || !keys[0].Equal(pub) {
		t.Fatalf("keys %+v", keys)
	}
}
