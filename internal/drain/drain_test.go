package drain

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func TestPutGetLoadDelete(t *testing.T) {
	kv := configstore.NewMemoryKV()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	state := State{
		Version:      1,
		NodeID:       100,
		StartedAt:    now,
		GraceSeconds: 300,
		CloseAt:      now.Add(5 * time.Minute),
		ExitAt:       now.Add(10 * time.Minute),
		RequestID:    "dr-test",
	}
	if err := Put(ctx, kv, "/cloudnet", state); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Get(ctx, kv, "/cloudnet", 100)
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.RequestID != state.RequestID || got.NodeID != state.NodeID {
		t.Fatalf("got %+v", got)
	}
	all, err := Load(ctx, kv, "/cloudnet")
	if err != nil || len(all) != 1 {
		t.Fatalf("Load: %v %d", err, len(all))
	}
	if err := Delete(ctx, kv, "/cloudnet", 100); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := Get(ctx, kv, "/cloudnet", 100); ok {
		t.Fatal("drain still exists")
	}
}

func TestWatcherNotifiesOnChange(t *testing.T) {
	kv := configstore.NewMemoryKV()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now().UTC()
	state := State{Version: 1, NodeID: 200, StartedAt: now, GraceSeconds: 30,
		CloseAt: now.Add(30 * time.Second), ExitAt: now.Add(time.Minute), RequestID: "x"}
	var mu sync.Mutex
	var got map[uint32]State
	done := make(chan struct{}, 1)
	w := NewWatcher(kv, "/cloudnet", 10*time.Millisecond, func(states map[uint32]State) {
		mu.Lock()
		got = states
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	go w.Run(ctx)
	if err := Put(context.Background(), kv, "/cloudnet", state); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not notify")
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := got[200]; !ok {
		t.Fatalf("missing node: %+v", got)
	}
}

func TestRunnerCloseAndExit(t *testing.T) {
	now := time.Now()
	closed := make(chan struct{}, 1)
	exited := make(chan struct{}, 1)
	state := State{Version: 1, NodeID: 1, StartedAt: now,
		GraceSeconds: 1, CloseAt: now.Add(20 * time.Millisecond), ExitAt: now.Add(60 * time.Millisecond)}
	go NewRunner(state, func() { closed <- struct{}{} }, func() { exited <- struct{}{} }).Run(context.Background())
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close not called")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("exit not called")
	}
}

func TestStateValidate(t *testing.T) {
	now := time.Now()
	bad := State{NodeID: 1, StartedAt: now, GraceSeconds: 10, CloseAt: now.Add(10 * time.Second), ExitAt: now.Add(5 * time.Second)}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid exit_at")
	}
}
