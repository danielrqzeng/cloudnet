package sessionstats

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func TestCollectorGroupsByCreationBucket(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	s.AddSelf(2, 100)
	s.AddExternal(1, 40)
	s.Close()
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/cloudnet/stat/300/1/session":  `{"created":1,"closed":1}`,
		"/cloudnet/stat/300/1/self":     `{"packets":2,"bytes":100}`,
		"/cloudnet/stat/300/1/external": `{"packets":1,"bytes":40}`,
	}
	for key, value := range want {
		got, ok, err := kv.Get(context.Background(), key)
		if err != nil || !ok || got != value {
			t.Fatalf("%s = %q (ok=%v err=%v), want %q", key, got, ok, err, value)
		}
	}
}

func TestCollectorOnlyFlushesFinishedBuckets(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	c.Start(300).AddSelf(1, 10)
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/cloudnet", time.Unix(599, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := kv.Get(context.Background(), "/cloudnet/stat/300/1/session"); ok {
		t.Fatal("bucket 300 flushed before 600 boundary")
	}
	if err := c.Flush(context.Background(), kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/cloudnet/stat/300/1/session"); got != `{"created":1,"closed":0}` {
		t.Fatalf("session = %q", got)
	}
}

func TestCollectorNormalizesMissingAndFutureCreatedAt(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	c.Start(0)
	c.Start(-10)
	c.Start(now.Unix() + 301)
	c.Start(now.Unix() + 60)
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/cloudnet", time.Unix(900, 0)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/cloudnet/stat/600/1/session"); got != `{"created":4,"closed":0}` {
		t.Fatalf("session = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/cloudnet/stat/660/1/session"); got != "" {
		t.Fatalf("future created_at should have been normalized, got %q", got)
	}
}

func TestCollectorSkipsEmptyTypes(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(9, func() time.Time { return now })
	c.Start(300).Close()
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/p", now); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := kv.Get(context.Background(), "/p/stat/300/9/self"); ok {
		t.Fatal("empty self key written")
	}
	if _, ok, _ := kv.Get(context.Background(), "/p/stat/300/9/external"); ok {
		t.Fatal("empty external key written")
	}
	if c.Pending() != 0 {
		t.Fatalf("pending = %d", c.Pending())
	}
}

type failingKV struct {
	configstore.KV
	failKey string
	failed  bool
}

func (k *failingKV) Put(ctx context.Context, key, value string) error {
	if !k.failed && key == k.failKey {
		k.failed = true
		return errors.New("injected write failure")
	}
	return k.KV.Put(ctx, key, value)
}

func TestCollectorKeepsFailedIncrementForRetry(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	s.AddSelf(3, 30)
	base := configstore.NewMemoryKV()
	kv := &failingKV{KV: base, failKey: "/cloudnet/stat/300/1/self"}
	if err := c.Flush(context.Background(), kv, "/cloudnet", now); err == nil {
		t.Fatal("expected injected failure")
	}
	if got, _, _ := base.Get(context.Background(), "/cloudnet/stat/300/1/session"); got != `{"created":1,"closed":0}` {
		t.Fatalf("session before retry = %q", got)
	}
	if c.Pending() == 0 {
		t.Fatal("failed increment was discarded")
	}
	if err := c.Flush(context.Background(), kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := base.Get(context.Background(), "/cloudnet/stat/300/1/self"); got != `{"packets":3,"bytes":30}` {
		t.Fatalf("self after retry = %q", got)
	}
	if got, _, _ := base.Get(context.Background(), "/cloudnet/stat/300/1/session"); got != `{"created":1,"closed":0}` {
		t.Fatalf("session was written twice: %q", got)
	}
}

func TestCollectorAccumulatesExistingValues(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	kv := configstore.NewMemoryKV()
	ctx := context.Background()
	if err := kv.Put(ctx, "/cloudnet/stat/300/1/session", `{"created":2,"closed":1}`); err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, "/cloudnet/stat/300/1/self", `{"packets":4,"bytes":40}`); err != nil {
		t.Fatal(err)
	}
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	s.AddSelf(2, 20)
	s.Close()
	if err := c.Flush(ctx, kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(ctx, "/cloudnet/stat/300/1/session"); got != `{"created":3,"closed":2}` {
		t.Fatalf("session = %q", got)
	}
	if got, _, _ := kv.Get(ctx, "/cloudnet/stat/300/1/self"); got != `{"packets":6,"bytes":60}` {
		t.Fatalf("self = %q", got)
	}
}

func TestCollectorLateCloseAndCloseIdempotent(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	kv := configstore.NewMemoryKV()
	ctx := context.Background()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	if err := c.Flush(ctx, kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s.Close()
	if err := c.Flush(ctx, kv, "/cloudnet", time.Unix(900, 0)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(ctx, "/cloudnet/stat/300/1/session"); got != `{"created":1,"closed":1}` {
		t.Fatalf("session = %q", got)
	}
	if _, ok, _ := kv.Get(ctx, "/cloudnet/stat/600/1/session"); ok {
		t.Fatal("late close was written to a new bucket")
	}
	s.AddSelf(1, 1)
	s.AddExternal(1, 1)
	if err := c.Flush(ctx, kv, "/cloudnet", time.Unix(900, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := kv.Get(ctx, "/cloudnet/stat/300/1/self"); ok {
		t.Fatal("add after close was counted")
	}
}

func TestCollectorConcurrentSessionOperations(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.AddSelf(1, 10)
			s.AddExternal(1, 5)
		}()
	}
	wg.Wait()
	s.Close()
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/cloudnet", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/cloudnet/stat/300/1/self"); got != `{"packets":20,"bytes":200}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/cloudnet/stat/300/1/external"); got != `{"packets":20,"bytes":100}` {
		t.Fatalf("external = %q", got)
	}
}
