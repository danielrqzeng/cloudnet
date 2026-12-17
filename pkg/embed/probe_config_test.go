package embed

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func waitEmbedProbe(t *testing.T, n *Node, want time.Duration) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for n.ProbeInterval() != want {
		if time.Now().After(deadline) {
			t.Fatalf("ProbeInterval = %v, want %v", n.ProbeInterval(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEmbedProbeIntervalConfigWatch(t *testing.T) {
	kv := configstore.NewMemoryKV()
	n, err := New(Config{ProxyIngress: "127.0.0.1:1", KV: kv, Prefix: "/cloudnet", ProbeInterval: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if err := kv.Put(context.Background(), "/cloudnet/config/probe_interval_second", "9"); err != nil {
		t.Fatal(err)
	}
	waitEmbedProbe(t, n, 9*time.Second)
	if err := kv.Delete(context.Background(), "/cloudnet/config/probe_interval_second"); err != nil {
		t.Fatal(err)
	}
	waitEmbedProbe(t, n, 5*time.Second)
	if err := kv.Put(context.Background(), "/cloudnet/config/probe_interval_second", "bad"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := n.ProbeInterval(); got != 5*time.Second {
		t.Fatalf("invalid value changed interval to %v", got)
	}
}
