package controlclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestNotifyWakesSyncLoop(t *testing.T) {
	var calls atomic.Int32
	received := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/node/sync" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		received <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"sync_after_seconds":3600}`)
	}))
	defer srv.Close()

	c := New(Config{
		BaseURL:      srv.URL,
		Token:        "test-token",
		Node:         model.NodeRegistration{ID: "embed-1", Index: 1},
		SyncInterval: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()

	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("initial sync did not happen")
	}
	start := time.Now()
	c.Notify()
	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("notify did not wake the sync loop")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("notify wake took %s", time.Since(start))
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("sync calls = %d, want 2", got)
	}
}
