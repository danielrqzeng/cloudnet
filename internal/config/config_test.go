package config

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
)

func TestStoreSeconds(t *testing.T) {
	kv := matrix.NewMemoryKV()
	s := New(kv, "/cloudnet")
	ctx := context.Background()

	if got := s.Seconds(ctx, "probe_interval_second", 10*time.Second); got != 10*time.Second {
		t.Fatalf("default: %v", got)
	}
	if err := s.Put(ctx, "probe_interval_second", "2"); err != nil {
		t.Fatal(err)
	}
	if got := s.Seconds(ctx, "probe_interval_second", 10*time.Second); got != 2*time.Second {
		t.Fatalf("configured: %v", got)
	}
	if err := s.Put(ctx, "probe_interval_second", "bad"); err != nil {
		t.Fatal(err)
	}
	if got := s.Seconds(ctx, "probe_interval_second", 10*time.Second); got != 10*time.Second {
		t.Fatalf("fallback: %v", got)
	}
}

func TestStoreInt(t *testing.T) {
	kv := matrix.NewMemoryKV()
	s := New(kv, "/cloudnet")
	ctx := context.Background()
	if err := s.Put(ctx, "max_hops", "8"); err != nil {
		t.Fatal(err)
	}
	if got := s.Int(ctx, "max_hops", 3); got != 8 {
		t.Fatalf("got %d", got)
	}
}
