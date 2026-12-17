package config

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestConfigSchema(t *testing.T) {
	valid := []struct {
		key, raw string
		want     int
	}{
		{types.ConfigProbeIntervalSecond, "1", 1},
		{types.ConfigProbeIntervalSecond, "3600", 3600},
		{types.ConfigPathProbeIntervalSecond, "15", 15},
		{types.ConfigDrainDefaultSecond, "300", 300},
	}
	for _, tc := range valid {
		if got, err := Parse(tc.key, tc.raw); err != nil || got != tc.want {
			t.Fatalf("%s=%s: got %d, %v", tc.key, tc.raw, got, err)
		}
	}
	invalid := [][2]string{
		{"unknown", "1"},
		{types.ConfigProbeIntervalSecond, "0"},
		{types.ConfigProbeIntervalSecond, "3601"},
		{types.ConfigDrainDefaultSecond, "29"},
		{types.ConfigDrainDefaultSecond, "86401"},
		{types.ConfigDrainDefaultSecond, "1.5"},
	}
	for _, tc := range invalid {
		if _, err := Parse(tc[0], tc[1]); err == nil {
			t.Fatalf("accepted %s=%s", tc[0], tc[1])
		}
	}
}

func TestStoreDelete(t *testing.T) {
	ctx := context.Background()
	s := New(matrix.NewMemoryKV(), "/cloudnet")
	if err := s.Put(ctx, types.ConfigProbeIntervalSecond, "5"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, types.ConfigProbeIntervalSecond); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Get(ctx, types.ConfigProbeIntervalSecond); err != nil || ok {
		t.Fatalf("after delete: ok=%v err=%v", ok, err)
	}
	if err := s.Delete(ctx, "missing"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestStoreSecondsRejectsInvalidKnownValue(t *testing.T) {
	ctx := context.Background()
	s := New(matrix.NewMemoryKV(), "/cloudnet")
	if err := s.Put(ctx, types.ConfigProbeIntervalSecond, "0"); err != nil {
		t.Fatal(err)
	}
	if got := s.Seconds(ctx, types.ConfigProbeIntervalSecond, 10*time.Second); got != 10*time.Second {
		t.Fatalf("invalid known value: got %v", got)
	}
	if got := s.Seconds(ctx, types.ConfigProbeIntervalSecond, 10*time.Second); got != 10*time.Second {
		t.Fatalf("fallback: got %v", got)
	}
	if err := s.Put(ctx, "max_hops", "8"); err != nil {
		t.Fatal(err)
	}
	if got := s.Int(ctx, "max_hops", 3); got != 8 {
		t.Fatalf("unknown key legacy parse: got %d", got)
	}
}

func TestWatchSecondsAppliesDeleteAndInvalid(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	kv := matrix.NewMemoryKV()
	s := New(kv, "/cloudnet")
	if err := s.Put(ctx, types.ConfigProbeIntervalSecond, "2"); err != nil {
		t.Fatal(err)
	}
	values := make(chan time.Duration, 8)
	invalid := make(chan string, 4)
	go WatchSeconds(ctx, s, types.ConfigProbeIntervalSecond, 10*time.Second, func(d time.Duration) {
		values <- d
	}, func(raw string, _ error) {
		invalid <- raw
	})
	if got := <-values; got != 2*time.Second {
		t.Fatalf("initial: %v", got)
	}
	if err := s.Put(ctx, types.ConfigProbeIntervalSecond, "bad"); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-invalid:
		if raw != "bad" {
			t.Fatalf("invalid raw: %q", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no invalid callback")
	}
	if err := s.Delete(ctx, types.ConfigProbeIntervalSecond); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-values:
		if got != 10*time.Second {
			t.Fatalf("delete fallback: %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no delete callback")
	}
}

func TestWatchSecondsUnknownKeyDoesNotWatch(t *testing.T) {
	kv := &countingWatchKV{KV: matrix.NewMemoryKV()}
	s := New(kv, "/cloudnet")
	called := false
	WatchSeconds(context.Background(), s, "unknown", time.Second,
		func(time.Duration) { t.Fatal("unexpected change") },
		func(string, error) { called = true })
	if !called {
		t.Fatal("onInvalid not called")
	}
	if kv.watchCalls() != 0 {
		t.Fatalf("watch called %d times", kv.watchCalls())
	}
}

func TestWatchSecondsResubscribesAfterClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	kv := &rewatchKV{KV: matrix.NewMemoryKV(), second: make(chan string, 1)}
	s := New(kv, "/cloudnet")
	values := make(chan time.Duration, 8)
	go WatchSeconds(ctx, s, types.ConfigProbeIntervalSecond, 10*time.Second, func(d time.Duration) {
		values <- d
	}, nil)
	if got := <-values; got != 10*time.Second {
		t.Fatalf("initial fallback: %v", got)
	}
	select {
	case kv.second <- "7":
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not resubscribe")
	}
	select {
	case got := <-values:
		if got != 7*time.Second {
			t.Fatalf("resubscribed value: %v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no value after resubscribe")
	}
}

type countingWatchKV struct {
	configstore.KV
	mu    sync.Mutex
	calls int
}

type rewatchKV struct {
	configstore.KV
	mu     sync.Mutex
	calls  int
	second chan string
}

func (k *rewatchKV) Watch(ctx context.Context, key string) (<-chan string, error) {
	k.mu.Lock()
	k.calls++
	call := k.calls
	k.mu.Unlock()
	if call == 1 {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}
	return k.second, nil
}

func (k *countingWatchKV) Watch(ctx context.Context, key string) (<-chan string, error) {
	k.mu.Lock()
	k.calls++
	k.mu.Unlock()
	return k.KV.Watch(ctx, key)
}

func (k *countingWatchKV) watchCalls() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.calls
}
