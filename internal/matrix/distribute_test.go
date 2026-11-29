package matrix

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

func TestKVDistribution(t *testing.T) {
	kv := NewMemoryKV()
	local1 := New()
	local1.Seed(1, 3, topology.Metrics{RTTms: 12})
	local2 := New()
	local2.Seed(3, 2, topology.Metrics{RTTms: 28})
	global := New()
	paths := NewPathStore()
	gotPaths := NewPathStore()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	paths.Observe(1, 2, 42, 0)
	go NewReporter(kv, "/cn", 1, local1, 10*time.Millisecond, paths).Run(ctx)
	go NewReporter(kv, "/cn", 3, local2, 10*time.Millisecond).Run(ctx)
	go NewCollectorKV(kv, "/cn", 10*time.Millisecond, paths).Run(ctx)
	go NewWatcher(kv, "/cn", global, gotPaths).Run(ctx)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if global.Has(1, 3) && global.Has(3, 2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("matrix not distributed")
		}
		time.Sleep(10 * time.Millisecond)
	}

	p, cost, err := global.Graph().ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cost < 39.9 || cost > 40.1 {
		t.Fatalf("cost %v", cost)
	}
	if len(p) != 3 || p[1] != 3 {
		t.Fatalf("path %v", p)
	}
	pm, ok := gotPaths.Get(1, 2)
	if !ok || pm.RTTms != 42 {
		t.Fatalf("path metrics %+v ok=%v", pm, ok)
	}
}

func TestMemoryKVWatchLatest(t *testing.T) {
	kv := NewMemoryKV()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := kv.Put(ctx, "k", "v1"); err != nil {
		t.Fatal(err)
	}
	ch, err := kv.Watch(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got != "v1" {
		t.Fatalf("got %q", got)
	}
	_ = kv.Put(ctx, "k", "v2")
	if got := <-ch; got != "v2" {
		t.Fatalf("got %q", got)
	}
}
