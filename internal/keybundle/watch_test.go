package keybundle

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWatchKeyBundle(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprintf(w, "data: {\"keys\":[{\"public_key\":%q}]}\n\n", base64.StdEncoding.EncodeToString(pub))
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var got []Key
	_ = Watch(ctx, ts.URL, func(keys []Key) {
		got = keys
		cancel()
	})
	if len(got) != 1 || !got[0].Public.Equal(pub) {
		t.Fatalf("keys %+v", got)
	}
}
