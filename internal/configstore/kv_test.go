package configstore

import (
	"context"
	"testing"
	"time"
)

// TestMemoryKV 验证读写、列举、监听和删除语义。
func TestMemoryKV(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	kv := NewMemoryKV()
	if err := kv.Put(ctx, "/cloudnet/a", "1"); err != nil {
		t.Fatal(err)
	}
	ch, err := kv.Watch(ctx, "/cloudnet/a")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got != "1" {
		t.Fatalf("initial = %q", got)
	}
	if err := kv.Put(ctx, "/cloudnet/a", "2"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ch:
		if got != "2" {
			t.Fatalf("update = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no update")
	}
	all, err := kv.List(ctx, "/cloudnet/")
	if err != nil || all["/cloudnet/a"] != "2" {
		t.Fatalf("list = %v, %v", all, err)
	}
	if err := kv.Delete(ctx, "/cloudnet/a"); err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got != "" {
		t.Fatalf("delete = %q", got)
	}
	if _, ok, err := kv.Get(ctx, "/cloudnet/a"); err != nil || ok {
		t.Fatalf("get after delete = %v, %v", ok, err)
	}
}

func TestMemoryKVLeaseExpires(t *testing.T) {
	ctx := context.Background()
	kv := NewMemoryKV()
	lease, err := kv.Grant(ctx, 80*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Put(ctx, "/cloudnet/a", "1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := kv.Get(ctx, "/cloudnet/a"); !ok {
		t.Fatal("leased key missing")
	}
	time.Sleep(150 * time.Millisecond)
	if _, ok, _ := kv.Get(ctx, "/cloudnet/a"); ok {
		t.Fatal("expired lease did not delete key")
	}
}

func TestMemoryKVLeaseKeepAlive(t *testing.T) {
	ctx := context.Background()
	kv := NewMemoryKV()
	lease, err := kv.Grant(ctx, 60*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Put(ctx, "/cloudnet/a", "1"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		time.Sleep(30 * time.Millisecond)
		if err := lease.KeepAliveOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, _ := kv.Get(ctx, "/cloudnet/a"); !ok {
		t.Fatal("keepalive did not preserve key")
	}
	if err := lease.Revoke(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := kv.Get(ctx, "/cloudnet/a"); ok {
		t.Fatal("revoke did not delete key")
	}
}
