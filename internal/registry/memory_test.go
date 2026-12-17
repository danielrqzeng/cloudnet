package registry

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func testNode(id string, labels map[string]string) model.NodeRegistration {
	return model.NodeRegistration{
		ID:     id,
		Labels: labels,
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "1.2.3.4:4433",
		},
	}
}

func TestMemoryPutGetList(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if err := s.PutNode(ctx, testNode("a", map[string]string{"region": "hk"})); err != nil {
		t.Fatal(err)
	}
	if err := s.PutNode(ctx, testNode("b", map[string]string{"region": "deu"})); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetNode(ctx, "a")
	if err != nil || got.ID != "a" {
		t.Fatalf("get: %+v %v", got, err)
	}

	all, err := s.ListNodes(ctx, nil)
	if err != nil || len(all) != 2 || all[0].ID != "a" || all[1].ID != "b" {
		t.Fatalf("list all: %+v %v", all, err)
	}

	hk, err := s.ListNodes(ctx, map[string]string{"region": "hk"})
	if err != nil || len(hk) != 1 || hk[0].ID != "a" {
		t.Fatalf("list hk: %+v %v", hk, err)
	}
}

func TestMemoryNotFoundAndDelete(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if _, err := s.GetNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := s.DeleteNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := s.PutNode(ctx, testNode("a", nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNode(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestMemoryClaimTakeoverAndRelease(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	old, err := s.Claim(ctx, model.NodeRegistration{ID: "shared", Index: 200, Type: "embed"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.Claim(ctx, model.NodeRegistration{ID: "shared", Index: 200, Type: "embed", Region: "new"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetNode(ctx, "shared")
	if err != nil || got.Region != "new" {
		t.Fatalf("get after takeover: %+v %v", got, err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNode(ctx, "shared"); err != nil {
		t.Fatalf("old handle removed new node: %v", err)
	}
	if err := cur.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNode(ctx, "shared"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestMemoryClaimConflict(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "shared", Index: 200, Type: "embed"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "shared", Index: 201, Type: "embed"}, 0); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("index conflict: %v", err)
	}
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "shared", Index: 200, Type: "proxy"}, 0); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("type conflict: %v", err)
	}
}

func TestMemoryClaimTTLAndPutInvalidatesLease(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "ttl", Index: 200, Type: "embed"}, 15*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		if _, err := s.GetNode(ctx, "ttl"); errors.Is(err, ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("claim did not expire")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r, err := s.Claim(ctx, model.NodeRegistration{ID: "put", Index: 200, Type: "embed"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutNode(ctx, model.NodeRegistration{ID: "put", Index: 200, Type: "embed", Region: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetNode(ctx, "put"); err != nil || got.Region != "manual" {
		t.Fatalf("manual put was removed by old lease: %+v %v", got, err)
	}
}

func TestMemoryConcurrentClaimConflict(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, node := range []model.NodeRegistration{
		{ID: "race", Index: 200, Type: "embed"},
		{ID: "race", Index: 201, Type: "embed"},
	} {
		wg.Add(1)
		go func(n model.NodeRegistration) {
			defer wg.Done()
			<-start
			_, err := s.Claim(ctx, n, 0)
			errs <- err
		}(node)
	}
	close(start)
	wg.Wait()
	close(errs)
	var okN, conflictN int
	for err := range errs {
		switch {
		case err == nil:
			okN++
		case errors.Is(err, ErrNodeClaimed):
			conflictN++
		default:
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if okN != 1 || conflictN != 1 {
		t.Fatalf("ok=%d conflict=%d", okN, conflictN)
	}
}
