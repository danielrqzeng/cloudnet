package registry

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// TestMemoryWatchNodes 验证快照、后续写入和删除都通过同一事件流送达。
func TestMemoryWatchNodes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := NewMemory()
	if err := r.PutNode(ctx, model.NodeRegistration{ID: "a", Index: 1}); err != nil {
		t.Fatal(err)
	}
	ch, err := r.WatchNodes(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ev := <-ch; ev.Type != EventPut || ev.Node.ID != "a" {
		t.Fatalf("snapshot = %+v", ev)
	}
	if err := r.PutNode(ctx, model.NodeRegistration{ID: "b", Index: 2}); err != nil {
		t.Fatal(err)
	}
	if ev := <-ch; ev.Type != EventPut || ev.Node.ID != "b" {
		t.Fatalf("put = %+v", ev)
	}
	if err := r.DeleteNode(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if ev := <-ch; ev.Type != EventDelete || ev.Node.ID != "a" {
		t.Fatalf("delete = %+v", ev)
	}
	cancel()
	for range ch {
	}
}

// TestMemoryRegisterExpires 验证租约到期后节点被删除。
func TestMemoryRegisterExpires(t *testing.T) {
	r := NewMemory()
	reg, err := r.Register(context.Background(), model.NodeRegistration{ID: "ttl", Index: 1}, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-reg.Done():
	case <-time.After(time.Second):
		t.Fatal("registration did not expire")
	}
	if _, err := r.GetNode(context.Background(), "ttl"); err != ErrNotFound {
		t.Fatalf("get after expiry: %v", err)
	}
}

// TestMemoryRegisterClose 验证主动注销。
func TestMemoryRegisterClose(t *testing.T) {
	r := NewMemory()
	reg, err := r.Register(context.Background(), model.NodeRegistration{ID: "close", Index: 1}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetNode(context.Background(), "close"); err != ErrNotFound {
		t.Fatalf("get after close: %v", err)
	}
}
