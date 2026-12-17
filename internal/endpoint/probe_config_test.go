package endpoint

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func waitEndpointProbe(t *testing.T, e *Endpoint, want time.Duration) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for e.ProbeInterval() != want {
		if time.Now().After(deadline) {
			t.Fatalf("ProbeInterval = %v, want %v", e.ProbeInterval(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEndpointProbeIntervalDefaults(t *testing.T) {
	e := New(Config{})
	if got := e.ProbeInterval(); got != 5*time.Second {
		t.Fatalf("default ProbeInterval = %v, want 5s", got)
	}
	if e.cfg.Prefix != "/cloudnet" {
		t.Fatalf("default Prefix = %q", e.cfg.Prefix)
	}
}

func TestEndpointProbeIntervalConfigWatch(t *testing.T) {
	kv := configstore.NewMemoryKV()
	e := New(Config{KV: kv, Prefix: "/cloudnet", ProbeInterval: 5 * time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	if err := kv.Put(ctx, "/cloudnet/config/probe_interval_second", "7"); err != nil {
		t.Fatal(err)
	}
	waitEndpointProbe(t, e, 7*time.Second)
	if err := kv.Delete(ctx, "/cloudnet/config/probe_interval_second"); err != nil {
		t.Fatal(err)
	}
	waitEndpointProbe(t, e, 5*time.Second)
	if err := kv.Put(ctx, "/cloudnet/config/probe_interval_second", "bad"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := e.ProbeInterval(); got != 5*time.Second {
		t.Fatalf("invalid value changed interval to %v", got)
	}
}
