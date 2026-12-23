package trafficstats

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestBucket(t *testing.T) {
	tests := []struct {
		name string
		ts   time.Time
		want int64
	}{
		{name: "epoch", ts: time.Unix(0, 0), want: 0},
		{name: "first bucket last second", ts: time.Unix(299, 0), want: 0},
		{name: "second bucket first second", ts: time.Unix(300, 0), want: 300},
		{name: "second bucket middle", ts: time.Unix(599, 0), want: 300},
		{name: "before epoch", ts: time.Unix(-1, 0), want: -300},
		{name: "with nanoseconds", ts: time.Unix(900, 999), want: 900},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Bucket(tt.ts); got != tt.want {
				t.Fatalf("Bucket(%v) = %d, want %d", tt.ts, got, tt.want)
			}
		})
	}
}

func TestCollectorAccumulatesInOneBucket(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(7)
	now := time.Date(2026, 12, 13, 10, 4, 59, 0, time.UTC)

	collector.Add(DirIn, 100, 7, 3, 300)
	collector.Add(DirIn, 100, 7, 2, 200)
	collector.Add(DirOut, 7, 0, 1, 60)

	if got := collector.Pending(); got != 2 {
		t.Fatalf("Pending() = %d, want 2", got)
	}
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if got := collector.Pending(); got != 0 {
		t.Fatalf("Pending() after flush = %d, want 0", got)
	}

	values, err := kv.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	bucket := Bucket(now)
	inKey := fmt.Sprintf("%s/traffic/7/%d/in/100/7", types.DefaultPrefix, bucket)
	outKey := fmt.Sprintf("%s/traffic/7/%d/out/7/0", types.DefaultPrefix, bucket)
	if len(values) != 2 {
		t.Fatalf("got %d keys, want 2: %v", len(values), values)
	}
	if got := values[inKey]; got != `{"packets":5,"bytes":500}` {
		t.Fatalf("in value = %q, want %q", got, `{"packets":5,"bytes":500}`)
	}
	if got := values[outKey]; got != `{"packets":1,"bytes":60}` {
		t.Fatalf("out value = %q, want %q", got, `{"packets":1,"bytes":60}`)
	}
}

func TestCollectorSeparatesBuckets(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(7)
	first := time.Date(2026, 12, 13, 10, 4, 59, 0, time.UTC)
	second := first.Add(time.Second) // 10:05:00，跨过 5 分钟边界

	collector.Add(DirIn, 1, 2, 10, 100)
	if err := collector.Flush(ctx, kv, "", first); err != nil {
		t.Fatalf("first flush: %v", err)
	}
	collector.Add(DirIn, 1, 2, 20, 200)
	if err := collector.Flush(ctx, kv, "", second); err != nil {
		t.Fatalf("second flush: %v", err)
	}

	values, err := kv.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	firstKey := fmt.Sprintf("%s/traffic/7/%d/in/1/2", types.DefaultPrefix, Bucket(first))
	secondKey := fmt.Sprintf("%s/traffic/7/%d/in/1/2", types.DefaultPrefix, Bucket(second))
	if len(values) != 2 {
		t.Fatalf("got %d keys, want 2: %v", len(values), values)
	}
	if got := values[firstKey]; got != `{"packets":10,"bytes":100}` {
		t.Fatalf("first bucket value = %q", got)
	}
	if got := values[secondKey]; got != `{"packets":20,"bytes":200}` {
		t.Fatalf("second bucket value = %q", got)
	}
}

func TestCollectorEmptyPrefixFallsBackToDefault(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(12)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	collector.Add(DirIn, 1, 12, 1, 1)
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	want := fmt.Sprintf("%s/traffic/12/%d/in/1/12", types.DefaultPrefix, Bucket(now))
	values, err := kv.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, ok := values[want]; !ok || len(values) != 1 {
		t.Fatalf("keys = %v, want only %q", values, want)
	}
}

func TestCollectorCustomPrefixTrimsTrailingSlash(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(3)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	collector.Add(DirOut, 3, 9, 2, 20)
	if err := collector.Flush(ctx, kv, "/custom/", now); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	want := fmt.Sprintf("/custom/traffic/3/%d/out/3/9", Bucket(now))
	values, err := kv.List(ctx, "/custom/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, ok := values[want]; !ok || len(values) != 1 {
		t.Fatalf("keys = %v, want only %q", values, want)
	}
}

func TestCollectorFlushFailureRetainsData(t *testing.T) {
	ctx := context.Background()
	memory := configstore.NewMemoryKV()
	kv := &failingKV{MemoryKV: memory, failAt: 1}
	collector := NewCollector(5)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	collector.Add(DirIn, 1, 5, 7, 70)
	if err := collector.Flush(ctx, kv, "", now); err == nil {
		t.Fatal("Flush succeeded, want error")
	}
	if got := collector.Pending(); got != 1 {
		t.Fatalf("Pending() after failed flush = %d, want 1", got)
	}
	values, err := memory.List(ctx, "/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(values) != 0 {
		t.Fatalf("failed flush wrote %v", values)
	}

	kv.failAt = 0
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("retry flush: %v", err)
	}
	if got := collector.Pending(); got != 0 {
		t.Fatalf("Pending() after retry = %d, want 0", got)
	}
	wantKey := fmt.Sprintf("%s/traffic/5/%d/in/1/5", types.DefaultPrefix, Bucket(now))
	values, err = memory.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := values[wantKey]; got != `{"packets":7,"bytes":70}` {
		t.Fatalf("value after retry = %q", got)
	}
}

func TestCollectorPartialFailureKeepsOnlyUnwritten(t *testing.T) {
	ctx := context.Background()
	memory := configstore.NewMemoryKV()
	kv := &failingKV{MemoryKV: memory, failAt: 2}
	collector := NewCollector(9)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	collector.Add(DirOut, 9, 0, 1, 10)
	collector.Add(DirIn, 1, 9, 2, 20)
	if got := collector.Pending(); got != 2 {
		t.Fatalf("Pending() = %d, want 2", got)
	}
	if err := collector.Flush(ctx, kv, "", now); err == nil {
		t.Fatal("Flush succeeded, want error")
	}
	if got := collector.Pending(); got != 1 {
		t.Fatalf("Pending() after partial flush = %d, want 1", got)
	}

	values, err := memory.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	bucket := Bucket(now)
	inKey := fmt.Sprintf("%s/traffic/9/%d/in/1/9", types.DefaultPrefix, bucket)
	outKey := fmt.Sprintf("%s/traffic/9/%d/out/9/0", types.DefaultPrefix, bucket)
	if _, ok := values[inKey]; !ok {
		t.Fatalf("first entry not written: %v", values)
	}
	if _, ok := values[outKey]; ok {
		t.Fatalf("second entry written despite failure: %v", values)
	}

	kv.failAt = 0
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("retry flush: %v", err)
	}
	values, err = memory.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List after retry: %v", err)
	}
	if len(values) != 2 {
		t.Fatalf("keys after retry = %v, want 2", values)
	}
}

func TestCollectorFlushAddsToExistingBucketValue(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(4)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	collector.Add(DirIn, 1, 4, 1, 10)
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("first flush: %v", err)
	}
	collector.Add(DirIn, 1, 4, 2, 20)
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("second flush: %v", err)
	}

	key := fmt.Sprintf("%s/traffic/4/%d/in/1/4", types.DefaultPrefix, Bucket(now))
	values, err := kv.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := values[key]; got != `{"packets":3,"bytes":30}` {
		t.Fatalf("value = %q, want cumulative %q", got, `{"packets":3,"bytes":30}`)
	}
}

func TestCollectorConcurrentAdd(t *testing.T) {
	ctx := context.Background()
	kv := configstore.NewMemoryKV()
	collector := NewCollector(1)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	const goroutines = 8
	const perGoroutine = 100
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perGoroutine; j++ {
				collector.Add(DirIn, 1, 2, 1, 2)
			}
		}()
	}
	wg.Wait()

	if got := collector.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	if err := collector.Flush(ctx, kv, "", now); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	key := fmt.Sprintf("%s/traffic/1/%d/in/1/2", types.DefaultPrefix, Bucket(now))
	values, err := kv.List(ctx, types.DefaultPrefix+"/traffic/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := fmt.Sprintf(`{"packets":%d,"bytes":%d}`, goroutines*perGoroutine, goroutines*perGoroutine*2)
	if got := values[key]; got != want {
		t.Fatalf("value = %q, want %q", got, want)
	}
}

// failingKV 是一个可以按 Put 调用次数注入失败的 MemoryKV 包装。
// failAt 为 0 表示不失败；否则第 failAt 次 Put 失败。
type failingKV struct {
	*configstore.MemoryKV
	failAt int
	puts   int
}

func (f *failingKV) Put(ctx context.Context, key, value string) error {
	f.puts++
	if f.failAt > 0 && f.puts == f.failAt {
		return errors.New("injected put failure")
	}
	return f.MemoryKV.Put(ctx, key, value)
}
